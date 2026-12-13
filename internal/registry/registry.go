package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/oklog/ulid/v2"

	"extmover/internal/state"
)

const currentVersion = 1

type Entry struct {
	RecoveryPath string    `json:"recovery_path,omitempty"`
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
}

func Dir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "extmover")
}

func Path() string {
	return filepath.Join(Dir(), "registry.json")
}

func Load() (*Registry, error) {
	r, err := loadFromPath(Path())
	if errors.Is(err, os.ErrNotExist) {
		return &Registry{Version: currentVersion, Entries: []*Entry{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read registry %q: %w", Path(), err)
	}
	return r, nil
}

// Save writes a fresh snapshot; the caller must hold the state writer lock.
func Save(r *Registry) error {
	if err := validate(r); err != nil {
		return err
	}
	if err := state.WriteJSON(Path(), r); err != nil {
		return fmt.Errorf("persist registry: %w", err)
	}
	return nil
}

// Update serializes read-modify-write updates from non-transfer commands.
func Update(change func(*Registry) error) (*Registry, error) {
	unlock, err := state.Lock(Dir())
	if err != nil {
		return nil, err
	}
	defer unlock()
	r, err := Load()
	if err != nil {
		return nil, err
	}
	if err := change(r); err != nil {
		return nil, err
	}
	return r, Save(r)
}

func validate(r *Registry) error {
	if r.Version != currentVersion {
		return fmt.Errorf("unsupported registry version %d; preserve the file and inspect it before proceeding", r.Version)
	}
	ids, paths := map[string]bool{}, map[string]bool{}
	for _, e := range r.Entries {
		if e == nil || e.ID == "" || !filepath.IsAbs(e.Source) || !filepath.IsAbs(e.ExternalPath) ||
			ids[e.ID] || paths[filepath.Clean(e.Source)] {
			return errors.New("invalid or duplicate registry entry; preserve the file and inspect it before proceeding")
		}
		ids[e.ID], paths[filepath.Clean(e.Source)] = true, true
	}
	return nil
}

func (r *Registry) Add(e *Entry) {
	if e.ID == "" {
		e.ID = ulid.Make().String()
	}
	if e.MovedAt.IsZero() {
		e.MovedAt = time.Now()
	}
	r.Entries = append(r.Entries, e)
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

// marshalRegistry serializes to indented JSON (used by tests and Save).
func marshalRegistry(r *Registry) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// loadFromPath reads and parses a registry JSON file (used by tests and Load).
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
	if err := validate(&r); err != nil {
		return nil, err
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
