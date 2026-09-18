package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"
)

const currentVersion = 1

// tempPrefix is the naming scheme for the unique temp files used by the
// atomic replacement. Stale files matching it are never read back and are
// safe to ignore after a crash.
const tempPrefix = "registry.json.tmp-"

type Entry struct {
	ID           string    `json:"id"`
	Source       string    `json:"source"`
	ExternalPath string    `json:"external_path"`
	DiskUUID     string    `json:"disk_uuid"`
	DiskName     string    `json:"disk_name"`
	SizeBytes    int64     `json:"size_bytes"`
	MovedAt      time.Time `json:"moved_at"`
	Imported     bool      `json:"imported"`
	Notes        string    `json:"notes,omitempty"`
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
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return nil, fmt.Errorf("create registry dir: %w", err)
	}
	data, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return &Registry{Version: currentVersion, Entries: []*Entry{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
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
	dir := filepath.Dir(regPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create registry dir: %w", err)
	}
	release, err := seamLock(regPath + ".lock")
	if err != nil {
		return nil, err
	}
	defer release()

	reg, err := loadFromPath(regPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("reload registry: %w", err)
		}
		reg = &Registry{Version: currentVersion, Entries: []*Entry{}}
	}
	if err := fn(reg); err != nil {
		return nil, err
	}
	// Low-space settings are validated at the single persist chokepoint, so
	// no mutation path can write an invalid configuration.
	if err := reg.LowSpace.validate(); err != nil {
		return nil, err
	}
	if err := saveAtomic(regPath, reg); err != nil {
		return nil, err
	}
	return reg, nil
}

// saveAtomic durably replaces the registry file: serialize, write a unique
// temp file in the same directory, fsync it, rename over the target, then
// fsync the directory so the rename itself survives a crash. On any failure
// the temp file is removed and the previous file is untouched.
func saveAtomic(regPath string, r *Registry) error {
	data, err := marshalRegistry(r)
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	dir := filepath.Dir(regPath)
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
	if err := f.Chmod(0o644); err != nil {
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
	if err := seamRename(tmpPath, regPath); err != nil {
		return fmt.Errorf("replace registry: %w", err)
	}
	committed = true
	return seamSyncDir(dir)
}

// lockRegistryFlock takes an exclusive advisory lock on lockPath and returns
// a release func. The lock lives on a dedicated sidecar file so it is never
// swapped by the registry replacement itself, and the OS drops it if the
// holder crashes. flock serializes separate processes and separate open file
// descriptions, so in-process goroutines are covered by the same regime.
func lockRegistryFlock(lockPath string) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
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

// loadFromPath reads and parses a registry JSON file (used by mutatePath and
// tests). A missing file is reported as a not-exist error; callers decide
// whether that means a fresh registry.
func loadFromPath(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Registry
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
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
