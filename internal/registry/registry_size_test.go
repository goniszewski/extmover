package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shrinkRegistryCap replaces maxRegistryBytes for the duration of the
// test, mirroring how mover tests shrink maxStoredManifestBytes.
func shrinkRegistryCap(t *testing.T, n int64) {
	t.Helper()
	old := maxRegistryBytes
	maxRegistryBytes = n
	t.Cleanup(func() { maxRegistryBytes = old })
}

// paddedRegistry returns a valid registry JSON document padded with
// trailing spaces to exactly size bytes (JSON allows trailing
// whitespace), so boundary sizes can be constructed precisely.
func paddedRegistry(t *testing.T, size int) []byte {
	t.Helper()
	data, err := marshalRegistry(&Registry{Version: currentVersion, Entries: []*Entry{
		{ID: "01K5ZQ00000000000000000001", Source: "/a", ExternalPath: "/Volumes/D/a"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > size {
		t.Fatalf("registry JSON is %d bytes, cannot pad down to %d", len(data), size)
	}
	return append(data, strings.Repeat(" ", size-len(data))...)
}

// TestLoadFromPathSizeCap pins the registry read ceiling: a file at
// exactly the cap loads, one byte over is refused loudly with
// ErrRegistryTooLarge before its contents are read.
func TestLoadFromPathSizeCap(t *testing.T) {
	const cap = 4096
	shrinkRegistryCap(t, cap)
	dir := t.TempDir()

	t.Run("boundary value passes", func(t *testing.T) {
		path := filepath.Join(dir, "boundary.json")
		if err := os.WriteFile(path, paddedRegistry(t, cap), 0o600); err != nil {
			t.Fatal(err)
		}
		r, err := loadFromPath(path)
		if err != nil {
			t.Fatalf("registry at exactly the cap must load: %v", err)
		}
		if len(r.Entries) != 1 || r.Entries[0].Source != "/a" {
			t.Fatalf("loaded registry = %+v, want the seeded entry", r)
		}
	})

	t.Run("one byte over refuses loudly", func(t *testing.T) {
		path := filepath.Join(dir, "over.json")
		if err := os.WriteFile(path, paddedRegistry(t, cap+1), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadFromPath(path)
		if !errors.Is(err, ErrRegistryTooLarge) {
			t.Fatalf("error = %v, want ErrRegistryTooLarge", err)
		}
		if !strings.Contains(err.Error(), "limit is") {
			t.Fatalf("refusal must state the limit loudly: %v", err)
		}
	})
}

// TestLoadRefusesOversizedRegistryFile pins the ceiling at the default
// value through the public Load path, using a sparse file so the refusal
// is proven to happen at the pre-read Stat rather than after reading
// tens of megabytes into memory.
func TestLoadRefusesOversizedRegistryFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(Path())
	if err != nil {
		t.Fatal(err)
	}
	// Sparse: the file occupies no blocks, but Stat reports the size.
	if err := f.Truncate(maxRegistryBytesDefault + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(); !errors.Is(err, ErrRegistryTooLarge) {
		t.Fatalf("Load error = %v, want ErrRegistryTooLarge", err)
	}
	if _, err := LoadReadOnly(); !errors.Is(err, ErrRegistryTooLarge) {
		t.Fatalf("LoadReadOnly error = %v, want ErrRegistryTooLarge", err)
	}
	// A mutation against an oversized registry fails closed at the
	// reload, before fn runs or anything is written.
	ran := false
	_, err = Mutate(func(*Registry) error { ran = true; return nil })
	if !errors.Is(err, ErrRegistryTooLarge) {
		t.Fatalf("Mutate error = %v, want ErrRegistryTooLarge", err)
	}
	if ran {
		t.Fatal("Mutate ran fn against an oversized registry")
	}
}

// TestSaveAtomicRefusesOversizedWrite pins the write-side ceiling
// (fresh-review finding: the caps were read-side only, so extmover could
// persist a registry it then refused to read, wedging every command with
// no recovery path). A mutation that would grow the file past the cap is
// refused at the single persist chokepoint, the previous file stays
// byte-identical, and after() does not run.
func TestSaveAtomicRefusesOversizedWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const cap = 4096
	shrinkRegistryCap(t, cap)

	// Seed a small registry that saves fine.
	seed := &Entry{ID: "01K5ZQ00000000000000000001", Source: "/a", ExternalPath: "/Volumes/D/a"}
	if _, err := Mutate(func(r *Registry) error { r.Add(seed); return nil }); err != nil {
		t.Fatalf("seeding mutation: %v", err)
	}
	before, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}

	// A mutation whose result would exceed the cap is refused.
	afterRan := false
	_, err = MutateAfterSave(func(r *Registry) error {
		r.Add(&Entry{ID: "01K5ZQ00000000000000000002", Source: "/" + strings.Repeat("x", cap), ExternalPath: "/Volumes/D/b"})
		return nil
	}, func() { afterRan = true })
	if !errors.Is(err, ErrRegistryTooLarge) {
		t.Fatalf("Mutate error = %v, want ErrRegistryTooLarge", err)
	}
	if afterRan {
		t.Error("after() ran despite the refused save")
	}
	after, readErr := os.ReadFile(Path())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(after) != string(before) {
		t.Error("refused save changed the registry file; want byte-identical")
	}
	// The registry remains readable and holds only the seeded entry.
	reg, err := LoadReadOnly()
	if err != nil {
		t.Fatalf("registry unreadable after refused save: %v", err)
	}
	if len(reg.Entries) != 1 || reg.Entries[0].Source != "/a" {
		t.Fatalf("registry after refused save = %+v, want only the seeded entry", reg.Entries)
	}
}

// TestCheckRegisterSize pins the pre-publish projection the mover uses to
// refuse a move that cannot be registered while the source is still
// untouched: it errors when adding the entry would cross the cap, passes
// when it would not, passes through (nil) when the registry is unreadable
// — that refusal belongs to the lapse recheck and the write-side ceiling —
// and never mutates the caller's entry.
func TestCheckRegisterSize(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const cap = 4096
	shrinkRegistryCap(t, cap)

	small := &Entry{ID: "01K5ZQ00000000000000000001", Source: "/a", ExternalPath: "/Volumes/D/a"}
	if err := CheckRegisterSize(small); err != nil {
		t.Fatalf("small entry against an empty registry: %v, want nil", err)
	}
	if small.MovedAt.IsZero() == false {
		t.Error("CheckRegisterSize mutated the caller's entry (MovedAt stamped)")
	}

	huge := &Entry{ID: "01K5ZQ00000000000000000002", Source: "/" + strings.Repeat("x", cap), ExternalPath: "/Volumes/D/b"}
	if err := CheckRegisterSize(huge); !errors.Is(err, ErrRegistryTooLarge) {
		t.Fatalf("huge entry: error = %v, want ErrRegistryTooLarge", err)
	}

	// Unreadable registry passes through: the authoritative refusals
	// live elsewhere and this projection must not duplicate them.
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckRegisterSize(small); err != nil {
		t.Fatalf("unreadable registry: error = %v, want nil (pass-through)", err)
	}
}
