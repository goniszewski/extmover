package registry

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	// override Dir to use temp dir
	origPath := Path()
	_ = origPath

	// patch: use a subdir as the registry path for this test
	testPath := filepath.Join(dir, "registry.json")

	r := &Registry{Version: currentVersion, Entries: []*Entry{}}
	r.Add(&Entry{
		Source:       "/tmp/foo",
		ExternalPath: "/Volumes/ext/foo",
		DiskUUID:     "TEST-UUID",
		DiskName:     "ext",
		SizeBytes:    1024,
		MovedAt:      time.Now().UTC().Truncate(time.Second),
	})

	data, err := marshalRegistry(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testPath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	r2, err := loadFromPath(testPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(r2.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(r2.Entries))
	}
	if r2.Entries[0].Source != "/tmp/foo" {
		t.Errorf("source mismatch: %s", r2.Entries[0].Source)
	}
}

func TestRemove(t *testing.T) {
	r := &Registry{Version: currentVersion, Entries: []*Entry{}}
	r.Add(&Entry{Source: "/a", ExternalPath: "/ext/a"})
	r.Add(&Entry{Source: "/b", ExternalPath: "/ext/b"})
	id := r.Entries[0].ID
	if !r.Remove(id) {
		t.Fatal("Remove returned false")
	}
	if len(r.Entries) != 1 {
		t.Fatalf("expected 1 after remove, got %d", len(r.Entries))
	}
	if r.Entries[0].Source != "/b" {
		t.Errorf("wrong entry remains: %s", r.Entries[0].Source)
	}
}

func TestFindBySource(t *testing.T) {
	r := &Registry{Version: currentVersion, Entries: []*Entry{}}
	r.Add(&Entry{Source: "/foo", ExternalPath: "/ext/foo"})
	e := r.FindBySource("/foo")
	if e == nil {
		t.Fatal("expected entry, got nil")
	}
	if r.FindBySource("/bar") != nil {
		t.Fatal("expected nil for missing source")
	}
}
