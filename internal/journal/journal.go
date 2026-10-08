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
	"fmt"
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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create journal dir: %w", err)
	}
	release, err := lockJournalFlock(path + ".lock")
	if err != nil {
		return err
	}
	defer release()

	// O_APPEND + one Write under the lock: a record is never inserted
	// between or into existing lines, and the file's prior bytes are never
	// touched.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open journal: %w", err)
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
	return nil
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
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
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

	var recs []Record
	sc := bufio.NewScanner(f)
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
