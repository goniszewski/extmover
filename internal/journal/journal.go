// Package journal records extmover's lifecycle events — move, undo,
// restore, repair, import — in an append-only JSONL file beside the
// registry. It is a historical record only: nothing reads the journal back
// into the registry, and no command ever rewrites or removes an existing
// line, so a path's history survives even after restore deletes its
// registry entry.
package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"extmover/internal/registry"
)

// Event kinds. One record is appended per completed lifecycle operation;
// dry runs and refused operations record nothing.
const (
	Move    = "move"
	Undo    = "undo"
	Restore = "restore"
	Repair  = "repair"
	Import  = "import"
)

// Record is one journal line. Append stamps At when the caller leaves it
// zero.
type Record struct {
	At           time.Time `json:"at"`
	Event        string    `json:"event"`
	EntryID      string    `json:"entry_id"`
	Source       string    `json:"source"`
	ExternalPath string    `json:"external_path"`
}

// Path is the journal file, resolved like the registry: under the user's
// extmover application-support directory.
func Path() string {
	return filepath.Join(registry.Dir(), "journal.jsonl")
}

// maxJournalBytesDefault caps the journal file, mirroring the registry's
// ceiling (registry.maxRegistryBytesDefault): the journal is the uncapped
// sibling of the capped registry, and an unbounded append-only file would
// otherwise grow until reads allocate without limit (fresh-review finding
// F21). ~64 MiB admits hundreds of thousands of records — far beyond any
// realistic lifetime of use.
const maxJournalBytesDefault = 64 << 20

// maxJournalBytes is the ceiling in force; a variable so tests can shrink
// it, mirroring registry.maxRegistryBytes.
var maxJournalBytes = int64(maxJournalBytesDefault)

// ErrJournalTooLarge reports that the journal file is over the byte cap.
var ErrJournalTooLarge = errors.New("journal exceeds size limit")

// Append adds one record as a single line at the end of the journal and
// returns any write error. Production callers never fail the operation they
// describe; they report the error and move on.
func Append(rec Record) error {
	return appendRec(Path(), rec)
}

// appendEvent is the seam Event writes through; tests override it to inject
// a write failure. It defaults to Append.
var appendEvent = Append

// Event records a completed lifecycle operation after the operation it
// describes has already succeeded. It is the single enforcement point of
// the journal failure contract shared by every entry point (CLI, TUI,
// Finder Quick Action): a journal write failure is never the operation's
// failure. The operation still reports success (the CLI exits with its
// normal code, the TUI shows its normal success status), and the loss of
// the record is reported on stderr as a warning and nothing else changes.
func Event(rec Record) {
	if err := appendEvent(rec); err != nil {
		fmt.Fprintf(os.Stderr, "warning: journal write failed (%s already completed; this event is not recorded): %v\n", rec.Event, err)
	}
}

// SetAppendForTest replaces the append seam Event writes through and returns
// a restore func. It exists so tests in other packages (the CLI and TUI
// entry points) can drive the shared journal-failure contract by injecting a
// write failure without reaching into unexported state.
func SetAppendForTest(fn func(Record) error) (restore func()) {
	prev := appendEvent
	appendEvent = fn
	return func() { appendEvent = prev }
}

// appendRec is Append against an explicit path; tests use it to exercise
// appends on temporary files.
var appendRec = func(path string, rec Record) error {
	if rec.At.IsZero() {
		rec.At = time.Now()
	}
	line, err := marshalRecord(rec)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// Refuse substitutions before anything is created or locked: a
	// symlinked parent or journal path would redirect the lock, the
	// append, and the directory sync. These are the same refusals the
	// registry write path applies (registry.checkNotSymlink and
	// pinRegistryDir), reusing its PathSubstitutionError so callers test
	// them with errors.Is(err, registry.ErrPathSubstituted).
	if err := checkNotSymlink(dir, "journal parent"); err != nil {
		return err
	}
	if err := checkNotSymlink(path, "journal"); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create journal dir: %w", err)
	}
	// Pin the parent directory without following a final symlink, so the
	// post-create sync below cannot be redirected by a parent swapped in
	// after the check.
	pinned, err := pinJournalDir(dir)
	if err != nil {
		return err
	}
	defer pinned.Close()
	release, err := lockJournalFlock(path + ".lock")
	if err != nil {
		return err
	}
	defer release()

	// Whether this append creates the file decides the parent-directory
	// sync below; under the lock no cooperating writer can race the check.
	_, statErr := os.Lstat(path)
	created := errors.Is(statErr, os.ErrNotExist)

	// O_APPEND + one Write under the lock: a record is never inserted
	// between or into existing lines, and the file's prior bytes are never
	// touched. O_NOFOLLOW on the final component: an append must never
	// follow a symlinked journal path, even one swapped in after the check
	// above. O_RDWR (not O_WRONLY) so the crash-tail check below can read
	// the last byte; O_APPEND still forces every write to the end.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return &registry.PathSubstitutionError{Path: path, Detail: "journal path is a symlink"}
		}
		return fmt.Errorf("open journal: %w", err)
	}
	// Size ceiling on the write side, mirroring the read side in
	// loadPath: never grow a journal this version would refuse to read
	// back. Callers treat an Append error as a warning and never fail the
	// operation they describe, so hitting the cap stops history growth
	// loudly instead of wedging every command (fresh-review finding F21).
	if info, err := f.Stat(); err == nil && info.Size()+int64(len(line)) > maxJournalBytes {
		f.Close()
		return fmt.Errorf("%w: journal is %d bytes, limit is %d; truncate or remove %s to resume recording (existing history is preserved by truncating whole lines)", ErrJournalTooLarge, info.Size(), maxJournalBytes, path)
	}
	// A crash mid-append can leave a partial final line without its
	// newline. Appending onto it would glue the new record onto the
	// corrupt tail, and Load skips unparseable lines — destroying the new
	// record too (fresh-review finding F21). Terminate the partial line
	// first so the new record starts on its own line; Load skips the
	// corrupt tail as it always has.
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		last := []byte{0}
		if _, rerr := f.ReadAt(last, info.Size()-1); rerr == nil && last[0] != '\n' {
			if _, werr := f.Write([]byte("\n")); werr != nil {
				f.Close()
				return fmt.Errorf("terminate partial journal line: %w", werr)
			}
		}
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return fmt.Errorf("write journal: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync journal: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close journal: %w", err)
	}
	if created {
		// The directory entry of a freshly created journal must be durable
		// before the append is reported as recorded; sync through the
		// pinned parent so a substituted path cannot redirect it.
		if err := pinned.Sync(); err != nil {
			return fmt.Errorf("sync journal dir: %w", err)
		}
	}
	return nil
}

// checkNotSymlink refuses when the final component of path is a symlink,
// mirroring registry.checkNotSymlink. Intermediate symlinks (a symlinked
// home directory, /tmp → /private/tmp) are ordinary and untouched; only
// the entry the journal would be appended at must be a real directory
// entry. A missing path is the valid pre-create state.
func checkNotSymlink(path, what string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("resolve %s: %w", what, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return &registry.PathSubstitutionError{Path: path, Detail: what + " is a symlink"}
	}
	return nil
}

// pinJournalDir opens dir without following a final symlink and returns
// the pinned file, mirroring registry.pinRegistryDir: the fd pins the
// directory's identity across the append so a parent swapped for a
// symlink cannot redirect the post-create sync.
func pinJournalDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, &registry.PathSubstitutionError{Path: dir, Detail: "parent directory is a symlink"}
		}
		return nil, fmt.Errorf("open journal dir: %w", err)
	}
	return f, nil
}

// marshalRecord renders one line without HTML escaping so path-like strings
// appear verbatim, mirroring the contract's rules. Encode's trailing newline
// is the line terminator.
func marshalRecord(rec Record) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rec); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// lockJournalFlock takes an exclusive advisory lock on lockPath and returns
// a release func, the same regime as the registry's mutation lock: separate
// processes serialize, and the OS drops the lock if a holder crashes.
func lockJournalFlock(lockPath string) (func(), error) {
	// Refuse a substituted lock path before anything is created or
	// locked: a symlinked sidecar would redirect the flock onto an
	// arbitrary file — the same refusal regime the journal append itself
	// applies (checkNotSymlink + O_NOFOLLOW).
	if err := checkNotSymlink(lockPath, "journal lock"); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, &registry.PathSubstitutionError{Path: lockPath, Detail: "journal lock is a symlink"}
		}
		return nil, fmt.Errorf("open journal lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock journal: %w", err)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// Load reads every well-formed record, oldest first. A missing journal is
// empty history, not an error. Lines that do not parse — for example a
// final line truncated by a crash mid-append — are skipped rather than
// fatal: one damaged line must not hide the rest of the history. So is a
// line that parses as JSON but is not a record: any JSON value decodes
// into a zero Record without error, so a record is recognized by its
// non-empty Event, which every Append-written line carries.
func Load() ([]Record, error) {
	return loadPath(Path())
}

// loadPath is Load against an explicit path; tests use it to exercise reads
// on temporary files.
var loadPath = func(path string) ([]Record, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	defer f.Close()

	// Read-side ceiling, mirroring the registry: refuse an oversized
	// journal before reading it, with a recovery hint, so a runaway file
	// cannot dictate the process's allocation (fresh-review finding F21).
	if info, err := f.Stat(); err == nil && info.Size() > maxJournalBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, limit is %d; truncate whole lines or remove the file to recover (history before the truncation point is lost)", ErrJournalTooLarge, path, info.Size(), maxJournalBytes)
	}

	var recs []Record
	sc := bufio.NewScanner(io.LimitReader(f, maxJournalBytes+1))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		// Any JSON value unmarshals into a zero Record without error, so
		// a record is a line that carries an event kind — every Append
		// writes one.
		if rec.Event == "" {
			continue
		}
		recs = append(recs, rec)
	}
	if err := sc.Err(); err != nil {
		return recs, fmt.Errorf("read journal: %w", err)
	}
	return recs, nil
}
