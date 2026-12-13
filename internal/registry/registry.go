package registry

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/oklog/ulid/v2"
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

func Save(r *Registry) error {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return fmt.Errorf("create registry dir: %w", err)
	}
	data, err := marshalRegistry(r)
	if err != nil {
		return fmt.Errorf("marshal registry: %w", err)
	}
	tmp := Path() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write temp: %w", err)
	}
	if err := os.Rename(tmp, Path()); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replace registry: %w", err)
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
