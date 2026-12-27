package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"
	"golang.org/x/sys/unix"
)

const currentVersion = 1

// maxRegistryBytesDefault caps how large registry.json may be. Only
// extmover writes this file, and entries are small (~250 bytes of JSON
// each), so the ceiling admits roughly a quarter-million entries — far
// above any real registry. Anything larger is not a registry this tool
// wrote, and reading it into memory first would let a swapped-in file
// dictate the process's allocation. Mirrors the stored-manifest ceiling
// (mover.maxStoredManifestBytes): pre-read Stat, then a limited read.
const maxRegistryBytesDefault = 64 << 20

// maxRegistryBytes is the ceiling in force. A variable seeded from the
// constant only so tests can shrink it; production code must treat it as
// the constant's value.
var maxRegistryBytes = int64(maxRegistryBytesDefault)

// ErrRegistryTooLarge reports that registry.json is over the byte
// ceiling, so it was refused before its contents were read.
var ErrRegistryTooLarge = errors.New("registry exceeds size limit")

// tempPrefix is the naming scheme for the unique temp files used by the
// atomic replacement. Stale files matching it are never read back and are
// safe to ignore after a crash.
const tempPrefix = "registry.json.tmp-"

// ErrPathSubstituted is wrapped by every refusal raised when the registry
// path or its parent directory is (or has become) a symlink, or otherwise
// changed identity between validation and replacement. Test refusals with
// errors.Is(err, ErrPathSubstituted).
var ErrPathSubstituted = errors.New("registry path substituted")

// PathSubstitutionError marks a refused registry transaction: the
// destination or its parent no longer matches the identity validated when
// the transaction started, so persisting would follow a substituted path.
// Nothing is written; the previous registry file and any planted symlink
// are left exactly as found.
type PathSubstitutionError struct {
	Path   string
	Detail string
}

func (e *PathSubstitutionError) Error() string {
	return fmt.Sprintf("%s: %s: %s", ErrPathSubstituted, e.Path, e.Detail)
}

func (e *PathSubstitutionError) Is(target error) bool { return target == ErrPathSubstituted }

type Entry struct {
	// ReclaimWarning describes a committed move that retained its original.
	// Pending original locations are also discoverable via the backup marker.
	ReclaimWarning string    `json:"-"`
	ID             string    `json:"id"`
	Source         string    `json:"source"`
	ExternalPath   string    `json:"external_path"`
	DiskUUID       string    `json:"disk_uuid"`
	DiskName       string    `json:"disk_name"`
	SizeBytes      int64     `json:"size_bytes"`
	MovedAt        time.Time `json:"moved_at"`
	Imported       bool      `json:"imported"`
	Notes          string    `json:"notes,omitempty"`
}

type Registry struct {
	Version         int      `json:"version"`
	DefaultDiskUUID string   `json:"default_disk_uuid,omitempty"`
	Entries         []*Entry `json:"entries"`
	// LowSpace configures the destination low-space warning (see
	// low_space.go). Additive and omittable: older registries load unchanged.
	LowSpace *LowSpaceConfig `json:"low_space,omitempty"`
}

func Dir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "extmover")
}

func Path() string {
	return filepath.Join(Dir(), "registry.json")
}

// Load reads the registry without taking the mutation lock. It is safe to
// call concurrently with mutations: saves replace the file atomically, so a
// reader observes either the complete previous or the complete next state.
func Load() (*Registry, error) {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return nil, fmt.Errorf("create registry dir: %w", err)
	}
	r, err := loadFromPath(Path())
	if errors.Is(err, os.ErrNotExist) {
		return &Registry{Version: currentVersion, Entries: []*Entry{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}
	return r, nil
}

// LoadReadOnly loads the registry without creating its parent directory.
func LoadReadOnly() (*Registry, error) {
	r, err := loadFromPath(Path())
	if errors.Is(err, os.ErrNotExist) {
		return &Registry{Version: currentVersion, Entries: []*Entry{}}, nil
	}
	return r, err
}

// Mutate runs fn against a freshly reloaded registry while holding an
// exclusive advisory lock, then persists the result atomically. Mutators in
// concurrent processes (CLI, TUI, Finder service) serialize on the lock and
// each reloads before mutating, so no writer can clobber another's entries.
// If fn or any write step fails, the previous registry file is left
// untouched. The persisted registry is returned so callers can refresh
// in-memory state.
func Mutate(fn func(*Registry) error) (*Registry, error) {
	return mutatePath(Path(), fn)
}

// MutateAfterSave runs after only when the replacement registry was synced,
// while cooperating registry writers are still excluded. after is for
// post-commit work and cannot turn a committed registry update into a rollback.
func MutateAfterSave(fn func(*Registry) error, after func()) (*Registry, error) {
	return mutateWithAfter(Path(), fn, after)
}

// MutatePath is Mutate against an explicit registry path instead of the
// user's registry, with the same lock/reload/persist guarantees. Production
// commands use Mutate; tests and tools that must not touch the real
// registry use MutatePath.
func MutatePath(regPath string, fn func(*Registry) error) (*Registry, error) {
	return mutatePath(regPath, fn)
}

// mutatePath is Mutate against an explicit registry path; tests use it to
// exercise transactions on temporary files.
func mutatePath(regPath string, fn func(*Registry) error) (*Registry, error) {
	return mutateWithAfter(regPath, fn, nil)
}

func mutateWithAfter(regPath string, fn func(*Registry) error, after func()) (*Registry, error) {
	dir := filepath.Dir(regPath)
	// Refuse substitutions before anything is created or read: a symlinked
	// parent or entry would otherwise redirect the lock, the reload, and the
	// staging file before the rename-time check could see them.
	if err := checkNotSymlink(dir, "registry parent"); err != nil {
		return nil, err
	}
	if err := checkNotSymlink(regPath, "registry"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create registry dir: %w", err)
	}
	release, err := seamLock(regPath + ".lock")
	if err != nil {
		return nil, err
	}
	defer release()

	reg, err := loadFromPath(regPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("reload registry: %w", err)
		}
		reg = &Registry{Version: currentVersion, Entries: []*Entry{}}
	}
	// The destination's identity at validation time is the baseline the
	// pre-rename check compares against.
	validated, err := destinationID(regPath)
	if err != nil {
		return nil, err
	}
	if err := fn(reg); err != nil {
		return nil, err
	}
	// Low-space settings are validated at the single persist chokepoint, so
	// no mutation path can write an invalid configuration.
	if err := reg.LowSpace.validate(); err != nil {
		return nil, err
	}
	if err := saveAtomic(regPath, reg, validated); err != nil {
		return nil, err
	}
	if after != nil {
		after()
	}
	return reg, nil
}

// saveAtomic durably replaces the registry file: serialize, write a unique
// temp file in the same directory, fsync it, rename over the target, then
// fsync the directory so the rename itself survives a crash. The parent is
// opened without following a final symlink, and the destination identity
// validated at the start of the transaction is re-checked immediately before
// the rename, so a path substituted in between is refused and nothing is
// written. On any failure the temp file is removed and the previous file is
// untouched.
func saveAtomic(regPath string, r *Registry, validated destID) error {
	data, err := marshalRegistry(r)
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	// Write-side ceiling, mirroring the read-side one in loadFromPath:
	// never persist a registry this version would refuse to read back.
	// Without this, a mutation that grew the file past the cap wedged
	// every command (Load, status, repair, move, monitor) with no
	// recovery path, because Mutate itself failed at the reload.
	if int64(len(data)) > maxRegistryBytes {
		return fmt.Errorf("%w: refusing to write a %d-byte registry that this version cannot read back (limit %d); remove stale entries or move the file aside to recover", ErrRegistryTooLarge, len(data), maxRegistryBytes)
	}
	dir := filepath.Dir(regPath)
	pinned, err := pinRegistryDir(dir)
	if err != nil {
		return err
	}
	defer pinned.f.Close()

	f, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		if !committed {
			f.Close()
			os.Remove(tmpPath)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod temp: %w", err)
	}
	if err := seamWriteFile(f, data); err != nil {
		return fmt.Errorf("write temp: %w", err)
	}
	if err := seamSyncFile(f); err != nil {
		return fmt.Errorf("sync temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if err := verifyDestination(pinned, regPath, validated); err != nil {
		// The parent may itself have been renamed away, in which case the
		// deferred path-based remove cannot reach the staging file; unlink
		// it through the pinned directory instead.
		_ = unix.Unlinkat(int(pinned.f.Fd()), filepath.Base(tmpPath), 0)
		return err
	}
	if err := seamRename(tmpPath, regPath); err != nil {
		return fmt.Errorf("replace registry: %w", err)
	}
	committed = true
	return seamSyncDir(dir)
}

// fileID is the kernel identity of a directory entry: device and inode
// numbers. Comparing them across the transaction is how a substituted path
// is detected regardless of what it was substituted with.
type fileID struct {
	dev uint64
	ino uint64
}

func statFileID(info os.FileInfo) fileID {
	st := info.Sys().(*syscall.Stat_t)
	return fileID{dev: uint64(st.Dev), ino: st.Ino}
}

// destID records whether the registry path existed at validation time and,
// if so, the identity of the file that was read.
type destID struct {
	exists bool
	id     fileID
}

// checkNotSymlink refuses when the final component of path is a symlink.
// Intermediate symlinks (a symlinked home directory, /tmp → /private/tmp)
// are ordinary and untouched; only the entry the registry would be read
// from or replaced at must be a real directory entry.
func checkNotSymlink(path, what string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("resolve %s: %w", what, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return &PathSubstitutionError{Path: path, Detail: what + " is a symlink"}
	}
	return nil
}

// destinationID inspects the registry path without following a final
// symlink. A symlink is refused outright; a missing file is the valid
// pre-create state.
func destinationID(path string) (destID, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return destID{}, nil
	}
	if err != nil {
		return destID{}, fmt.Errorf("stat registry: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return destID{}, &PathSubstitutionError{Path: path, Detail: "registry path is a symlink"}
	}
	if !info.Mode().IsRegular() {
		return destID{}, &PathSubstitutionError{Path: path, Detail: fmt.Sprintf("registry path is %s, not a regular file", info.Mode())}
	}
	return destID{exists: true, id: statFileID(info)}, nil
}

// pinnedDir is the registry's parent directory held open without following
// a final symlink. The fd pins the directory's identity across the staging
// window: the pre-rename check stats the path again and refuses when it no
// longer matches, so a parent swapped for a symlink (or for any other
// directory) cannot redirect the replacement.
type pinnedDir struct {
	path string
	f    *os.File
	id   fileID
}

func pinRegistryDir(dir string) (*pinnedDir, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, &PathSubstitutionError{Path: dir, Detail: "parent directory is a symlink"}
		}
		return nil, fmt.Errorf("open registry dir: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("stat registry dir: %w", err)
	}
	return &pinnedDir{path: dir, f: f, id: statFileID(info)}, nil
}

// verifyDestination re-checks, immediately before the rename, that the
// parent directory still is the one the staging file was created in and
// that the registry path still has the identity validated at the start of
// the transaction. Any drift — a symlinked parent, a symlinked registry
// path, or a replacement by another regular file — is a path substitution
// between validation and replacement and is refused.
func verifyDestination(pinned *pinnedDir, regPath string, validated destID) error {
	info, err := os.Stat(pinned.path)
	if err != nil {
		return &PathSubstitutionError{Path: pinned.path, Detail: fmt.Sprintf("parent directory no longer resolvable: %v", err)}
	}
	if statFileID(info) != pinned.id {
		return &PathSubstitutionError{Path: pinned.path, Detail: "parent directory was replaced during the transaction"}
	}
	if li, err := os.Lstat(pinned.path); err == nil && li.Mode()&os.ModeSymlink != 0 {
		return &PathSubstitutionError{Path: pinned.path, Detail: "parent directory became a symlink"}
	}
	now, err := destinationID(regPath)
	if err != nil {
		return err
	}
	if now.exists != validated.exists || (now.exists && now.id != validated.id) {
		return &PathSubstitutionError{Path: regPath, Detail: "registry file changed between validation and replacement"}
	}
	return nil
}

// lockRegistryFlock takes an exclusive advisory lock on lockPath and returns
// a release func. The lock lives on a dedicated sidecar file so it is never
// swapped by the registry replacement itself, and the OS drops it if the
// holder crashes. flock serializes separate processes and separate open file
// descriptions, so in-process goroutines are covered by the same regime.
func lockRegistryFlock(lockPath string) (func(), error) {
	// Refuse a substituted lock path before anything is created or
	// locked: a symlinked sidecar would redirect the flock onto an
	// arbitrary file and break mutual exclusion between mutating
	// processes — the same refusal regime the journal sidecar received.
	if err := checkNotSymlink(lockPath, "registry lock"); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, &PathSubstitutionError{Path: lockPath, Detail: "registry lock is a symlink"}
		}
		return nil, fmt.Errorf("open registry lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock registry: %w", err)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// syncDirPath fsyncs a directory so a just-renamed file entry is durable.
func syncDirPath(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open registry dir: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync registry dir: %w", err)
	}
	return nil
}

// Failure-injection seams. Production uses these defaults; tests in this
// package replace them to force write/sync/rename failures or to drop the
// lock for the no-lock negative control.
var (
	seamLock      = lockRegistryFlock
	seamWriteFile = func(f *os.File, data []byte) error {
		_, err := f.Write(data)
		return err
	}
	seamSyncFile = func(f *os.File) error { return f.Sync() }
	seamRename   = func(oldname, newname string) error { return os.Rename(oldname, newname) }
	seamSyncDir  = syncDirPath
)

func (r *Registry) Add(e *Entry) {
	if e.ID == "" {
		e.ID = ulid.Make().String()
	}
	if e.MovedAt.IsZero() {
		e.MovedAt = time.Now()
	}
	r.Entries = append(r.Entries, e)
}

// AddIfNew appends e unless an entry with the same Source is already
// present, giving concurrent writers a deterministic duplicate-source
// outcome: the first registered entry wins, the duplicate is skipped. It
// reports whether the entry was added.
func (r *Registry) AddIfNew(e *Entry) bool {
	if r.FindBySource(e.Source) != nil {
		return false
	}
	r.Add(e)
	return true
}

// CheckRegisterSize projects whether registering e would grow the
// registry past maxRegistryBytes — the size loadFromPath refuses to read
// back — and returns a loud ErrRegistryTooLarge error when it would. The
// mover calls this before its publish renames so a move that cannot be
// registered is refused while the source is still untouched, instead of
// failing at register time after the source has been parked (which is
// fail-safe — both copies retained — but strands the operation for
// manual recovery).
//
// This is an early warning, not an authority: the authoritative checks
// are the move's lapse recheck (which fails closed on an unreadable
// registry) and saveAtomic's write-side ceiling (which refuses the write
// under the mutation lock). An unreadable registry or a marshal failure
// therefore passes through here as nil rather than duplicating those
// refusals.
func CheckRegisterSize(e *Entry) error {
	reg, err := LoadReadOnly()
	if err != nil {
		return nil
	}
	// Probe on a copy: Add stamps ID and MovedAt on the entry it is
	// given, and this check must not mutate the caller's entry.
	probe := *e
	reg.AddIfNew(&probe)
	data, err := marshalRegistry(reg)
	if err != nil {
		return nil
	}
	if int64(len(data)) > maxRegistryBytes {
		return fmt.Errorf("%w: registering this entry would grow the registry to %d bytes, past the %d-byte read limit; remove stale entries before registering more", ErrRegistryTooLarge, len(data), maxRegistryBytes)
	}
	return nil
}

func (r *Registry) Remove(id string) bool {
	for i, e := range r.Entries {
		if e.ID == id {
			r.Entries = append(r.Entries[:i], r.Entries[i+1:]...)
			return true
		}
	}
	return false
}

func (r *Registry) FindBySource(source string) *Entry {
	for _, e := range r.Entries {
		if e.Source == source {
			return e
		}
	}
	return nil
}

// marshalRegistry serializes to indented JSON (used by saveAtomic and tests).
func marshalRegistry(r *Registry) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// loadFromPath reads and parses a registry JSON file (used by Load,
// LoadReadOnly, mutatePath and tests). A missing file is reported as a
// not-exist error; callers decide whether that means a fresh registry.
// Files over maxRegistryBytes are refused before their contents are read:
// the size is checked with a pre-read Stat and the read itself is
// limited, so a swapped-in oversized file cannot dictate the process's
// allocation.
func loadFromPath(path string) (*Registry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat registry: %w", err)
	}
	if fi.Size() > maxRegistryBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, limit is %d; to recover, move the file aside (extmover starts a fresh registry) or edit out entries to bring it under the limit", ErrRegistryTooLarge, path, fi.Size(), maxRegistryBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRegistryBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}
	if int64(len(data)) > maxRegistryBytes {
		return nil, fmt.Errorf("%w: %s is over %d bytes; to recover, move the file aside (extmover starts a fresh registry) or edit out entries to bring it under the limit", ErrRegistryTooLarge, path, maxRegistryBytes)
	}
	var r Registry
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parse registry: %w", err)
	}
	if r.Entries == nil {
		r.Entries = []*Entry{}
	}
	return &r, nil
}

func (r *Registry) FindByID(id string) *Entry {
	for _, e := range r.Entries {
		if e.ID == id {
			return e
		}
	}
	return nil
}

// Latest returns the most recently moved entry: the greatest MovedAt, with
// ties broken by the lexicographically greatest ID (ULIDs encode their
// creation time, so the greater ID is the later-issued entry). It returns
// nil for an empty registry. Undo operates on exactly this entry.
func (r *Registry) Latest() *Entry {
	var latest *Entry
	for _, e := range r.Entries {
		if latest == nil ||
			e.MovedAt.After(latest.MovedAt) ||
			(e.MovedAt.Equal(latest.MovedAt) && e.ID > latest.ID) {
			latest = e
		}
	}
	return latest
}
