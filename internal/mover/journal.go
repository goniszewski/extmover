package mover

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/oklog/ulid/v2"

	"extmover/internal/registry"
	"extmover/internal/state"
)

const journalVersion = 1

type Transaction struct {
	Version  int             `json:"version"`
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Phase    string          `json:"phase"`
	Entry    *registry.Entry `json:"entry"`
	Staged   string          `json:"staged,omitempty"`
	Original identity        `json:"original,omitempty"`
	Copy     identity        `json:"copy,omitempty"`
	Updated  time.Time       `json:"updated"`
}

type identity struct {
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

func idOf(fi fs.FileInfo) identity {
	st := fi.Sys().(*syscall.Stat_t)
	return identity{Device: uint64(st.Dev), Inode: uint64(st.Ino)}
}

func matches(path string, id identity) bool {
	fi, err := os.Lstat(path)
	return err == nil && id.Inode != 0 && idOf(fi) == id
}

func journalDir() string { return filepath.Join(registry.Dir(), "transactions") }

func (t *Transaction) persist(phase string) error {
	t.Phase, t.Updated = phase, time.Now().UTC()
	if err := state.WriteJSON(filepath.Join(journalDir(), t.ID+".json"), t); err != nil {
		return fmt.Errorf("write transaction %s: %w", t.ID, err)
	}
	if err := state.SyncDir(registry.Dir()); err != nil {
		return fmt.Errorf("sync transaction directory: %w", err)
	}
	return nil
}

func (t *Transaction) checkpoint(phase string, e *registry.Entry, staged string, original fs.FileInfo) error {
	entry := *e
	if t.Kind == "move" {
		entry.ID = t.ID
		if t.Entry != nil && !t.Entry.MovedAt.IsZero() {
			entry.MovedAt = t.Entry.MovedAt
		} else {
			entry.MovedAt = time.Now().UTC()
		}
	}
	t.Entry, t.Staged, t.Original = &entry, staged, idOf(original)
	if phase == "committing" {
		fi, err := os.Lstat(staged)
		if err != nil {
			return err
		}
		t.Copy = idOf(fi)
	}
	return t.persist(phase)
}

func Transactions() ([]Transaction, error) {
	out := []Transaction{}
	files, err := os.ReadDir(journalDir())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if filepath.Ext(f.Name()) != ".json" {
			continue
		}
		path := filepath.Join(journalDir(), f.Name())
		if !f.Type().IsRegular() {
			return nil, fmt.Errorf("transaction %q is not a regular file; inspect it manually", f.Name())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var t Transaction
		err = json.Unmarshal(data, &t)
		_, idErr := ulid.ParseStrict(t.ID)
		if err != nil || idErr != nil || f.Name() != t.ID+".json" || t.Version != journalVersion ||
			(t.Kind != "move" && t.Kind != "restore") || !t.validPhase() || t.Entry == nil ||
			!filepath.IsAbs(t.Entry.Source) || !filepath.IsAbs(t.Entry.ExternalPath) ||
			!filepath.IsAbs(t.Staged) || t.Entry.ID == "" ||
			(t.Kind == "move" && t.Entry.ID != t.ID) {
			return nil, fmt.Errorf("invalid transaction %q; preserve its contents and inspect before continuing", path)
		}
		out = append(out, t)
	}
	return out, nil
}

func (t *Transaction) validPhase() bool {
	switch t.Phase {
	case "copying", "verifying", "committing", "completed", "rolled-back":
		return true
	}
	return false
}

func (t *Transaction) pending() bool { return t.Phase != "completed" && t.Phase != "rolled-back" }

func noPending() error {
	txs, err := Transactions()
	if err != nil {
		return err
	}
	for _, t := range txs {
		if t.pending() {
			return fmt.Errorf("transaction %s is %s; run extmover recover before a new operation", t.ID, t.Phase)
		}
	}
	return nil
}

// MoveManaged and RestoreManaged own both filesystem and registry changes.
// UI callers must reload the registry, not save a cached snapshot.
func MoveManaged(o MoveOptions) (*registry.Entry, error) {
	unlock, err := state.Lock(registry.Dir())
	if err != nil {
		return nil, err
	}
	defer unlock()
	reg, err := prepare()
	if err != nil {
		return nil, err
	}
	src, err := canonicalPath(o.Source)
	if err != nil {
		return nil, err
	}
	dst, err := canonicalPath(o.Destination)
	if err != nil {
		return nil, err
	}
	stateDir, err := canonicalPath(registry.Dir())
	if err != nil {
		return nil, err
	}
	if err := validatePaths(src, stateDir); err != nil {
		return nil, fmt.Errorf("source overlaps the ExtMover state directory or a protected path: %w", err)
	}
	if err := validatePaths(dst, stateDir); err != nil {
		return nil, fmt.Errorf("destination overlaps the ExtMover state directory or a protected path: %w", err)
	}
	for _, e := range reg.Entries {
		for _, path := range []string{e.Source, e.ExternalPath, e.RecoveryPath} {
			if path != "" && (within(path, src) || within(src, path) || within(path, dst) || within(dst, path)) {
				return nil, fmt.Errorf("operation overlaps managed data at %q", path)
			}
		}
	}
	t := &Transaction{Version: journalVersion, ID: ulid.Make().String(), Kind: "move"}
	o.checkpoint = t.checkpoint
	_, err = Move(o)
	if err != nil {
		return nil, operationError(t, err)
	}
	if err := t.finish(reg); err != nil {
		return nil, operationError(t, err)
	}
	return t.Entry, nil
}

func RestoreManaged(o RestoreOptions) error {
	unlock, err := state.Lock(registry.Dir())
	if err != nil {
		return err
	}
	defer unlock()
	reg, err := prepare()
	if err != nil {
		return err
	}
	if o.Entry == nil {
		return errors.New("no registry entry selected")
	}
	e := reg.FindByID(o.Entry.ID)
	if e == nil || e.Source != o.Entry.Source || e.ExternalPath != o.Entry.ExternalPath {
		return errors.New("managed entry changed; reload the registry and retry")
	}
	o.Entry = e
	t := &Transaction{Version: journalVersion, ID: ulid.Make().String(), Kind: "restore"}
	o.checkpoint = t.checkpoint
	if err := Restore(o); err != nil {
		return operationError(t, err)
	}
	return operationError(t, t.finish(reg))
}

func operationError(t *Transaction, err error) error {
	if err != nil && t.Phase != "" {
		return fmt.Errorf("%w; transaction %s: inspect with extmover recover", err, t.ID)
	}
	return err
}

func prepare() (*registry.Registry, error) {
	if err := noPending(); err != nil {
		return nil, err
	}
	return registry.Load()
}

func (t *Transaction) finish(reg *registry.Registry) error {
	e := t.Entry
	if err := verifyVolume(e.DiskUUID, e.ExternalPath); err != nil {
		return err
	}
	dirs := []string{filepath.Dir(e.Source), filepath.Dir(e.ExternalPath)}
	if t.Kind == "move" {
		if _, err := expectedLink(e.Source, e.ExternalPath); err != nil ||
			!matches(e.ExternalPath, t.Copy) || !matches(e.RecoveryPath, t.Original) {
			return errors.New("move paths do not match the journal; keep both copies and inspect manually")
		}
		dirs = append(dirs, filepath.Dir(e.RecoveryPath))
		current := reg.FindBySource(e.Source)
		if current == nil {
			reg.Add(e)
		} else if current.ID != e.ID || current.ExternalPath != e.ExternalPath {
			return errors.New("registry contains a conflicting move; inspect manually")
		}
	} else {
		if _, err := expectedLinkAt(t.Staged, e.Source, e.ExternalPath); err != nil ||
			!matches(e.Source, t.Copy) || !matches(t.Staged, t.Original) {
			return errors.New("restore paths do not match the journal; keep both copies and inspect manually")
		}
		dirs = append(dirs, filepath.Dir(t.Staged))
		if current := reg.FindByID(e.ID); current != nil {
			if current.Source != e.Source || current.ExternalPath != e.ExternalPath {
				return errors.New("registry contains a conflicting restore; inspect manually")
			}
			reg.Remove(e.ID)
		} else if reg.FindBySource(e.Source) != nil {
			return errors.New("registry has a different entry at restored path; inspect manually")
		}
	}
	for _, dir := range dirs {
		if err := state.SyncDir(dir); err != nil {
			return fmt.Errorf("sync %q: %w", dir, err)
		}
	}
	if err := registry.Save(reg); err != nil {
		return err
	}
	return t.persist("completed")
}

// Recover reconciles an unambiguous commit or records an untouched source.
// It never deletes or overwrites a copy. Unknown identity leaves a pending entry.
func Recover(id string) (string, error) {
	unlock, err := state.Lock(registry.Dir())
	if err != nil {
		return "", err
	}
	defer unlock()
	txs, err := Transactions()
	if err != nil {
		return "", err
	}
	for i := range txs {
		t := &txs[i]
		if t.ID != id {
			continue
		}
		if !t.pending() {
			return t.Phase, nil
		}
		r, err := registry.Load()
		if err != nil {
			return "", err
		}
		e := t.Entry
		if err := verifyVolume(e.DiskUUID, e.ExternalPath); err != nil {
			return "", err
		}
		if matches(e.Source, t.Original) {
			if t.Kind == "restore" {
				entry := r.FindByID(e.ID)
				if _, err := expectedLink(e.Source, e.ExternalPath); err != nil ||
					entry == nil || entry.ExternalPath != e.ExternalPath {
					return "", errors.New("original registry or link no longer matches; inspect manually")
				}
			} else if r.FindBySource(e.Source) != nil {
				return "", errors.New("registry already contains original path; inspect manually")
			}
			if err := t.persist("rolled-back"); err != nil {
				return "", err
			}
			return t.Phase, nil
		}
		if t.Phase != "committing" {
			return "", errors.New("source changed while copying; no automatic recovery is safe")
		}
		if err := t.finish(r); err != nil {
			return "", err
		}
		return t.Phase, nil
	}
	return "", fmt.Errorf("transaction %q not found; run extmover recover to list IDs", id)
}

func RepairManaged(entry *registry.Entry, mount string) error {
	if entry == nil {
		return errors.New("no registry entry selected")
	}
	_, err := registry.Update(func(r *registry.Registry) error {
		if err := noPending(); err != nil {
			return err
		}
		e := r.FindByID(entry.ID)
		if e == nil || e.Source != entry.Source || e.ExternalPath != entry.ExternalPath {
			return errors.New("managed entry changed; reload the registry and retry")
		}
		return Repair(e, mount)
	})
	return err
}

// FindManaged accepts both the spelling originally stored and a path with
// aliased ancestors (for example macOS /var versus /private/var).
func FindManaged(r *registry.Registry, path string) *registry.Entry {
	if e := r.FindBySource(path); e != nil {
		return e
	}
	if c, err := canonicalPath(path); err == nil {
		return r.FindBySource(c)
	}
	return nil
}
