package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

func TestLowSpaceMoveWarning(t *testing.T) {
	vol := disks.Volume{UUID: "V-1", Name: "TestDisk", MountPoint: "/Volumes/TestDisk", FreeBytes: 400 << 20, TotalBytes: 8 << 30}
	plan := mover.Plan{LogicalBytes: 300 << 20}

	reg := &registry.Registry{Version: 1, Entries: []*registry.Entry{}}

	// Default threshold (1 GiB): the projection dips below it → warn.
	if line, warn := lowSpaceMoveWarning(reg, &vol, plan); !warn || !strings.Contains(line, "TestDisk") || !strings.Contains(line, "after this move") {
		t.Fatalf("lowSpaceMoveWarning() = (%q, %v), want a warning naming the disk and projection", line, warn)
	}

	// A move that leaves the volume above the threshold does not warn.
	healthy := vol
	healthy.FreeBytes = 4 << 30 // 4 GiB free stays above the 1 GiB default
	if _, warn := lowSpaceMoveWarning(reg, &healthy, mover.Plan{LogicalBytes: 0}); warn {
		t.Fatal("healthy projection must not warn")
	}

	// Disabled volumes never warn, even at zero free.
	reg.LowSpace = &registry.LowSpaceConfig{
		Volumes: map[string]*registry.LowSpaceThreshold{"V-1": {Bytes: 1 << 30, Disabled: true}},
	}
	empty := vol
	empty.FreeBytes = 0
	if _, warn := lowSpaceMoveWarning(reg, &empty, plan); warn {
		t.Fatal("disabled volume must not warn")
	}

	// A nil volume is a caller bug; the warning stays silent rather than
	// panicking the move.
	if _, warn := lowSpaceMoveWarning(reg, nil, plan); warn {
		t.Fatal("nil volume must not warn")
	}
}

// TestRunMoveEmitsLowSpaceWarning proves the actual CLI move prints the
// low-space warning on stderr before the copy, and that the move itself
// still completes and records normally — the warning never blocks.
func TestRunMoveEmitsLowSpaceWarning(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount, FreeBytes: 400 << 20, TotalBytes: 8 << 30}})

	// Threshold above the projected free space (~400 MiB): the move warns.
	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.LowSpace = &registry.LowSpaceConfig{Default: &registry.LowSpaceThreshold{Bytes: 1 << 30}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	stderr := captureStderr(t, func() {
		var buf bytes.Buffer
		if code := runMove(&buf, []string{src, "--to", "TestDisk"}); code != 0 {
			t.Errorf("move exit = %d; output:\n%s", code, buf.String())
		}
	})
	if !strings.Contains(stderr, "warning: low space on TestDisk") ||
		!strings.Contains(stderr, "warning threshold") {
		t.Fatalf("move stderr missing low-space warning; got:\n%s", stderr)
	}

	// The move completed exactly as it would without the warning.
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 {
		t.Fatalf("registry after move = %+v", reg.Entries)
	}
}

// TestRunMoveJSONKeepsStdoutClean pins the JSON contract against the
// warning: with --json the low-space warning goes to stderr only, so the
// stdout envelope stays a single parseable document.
func TestRunMoveJSONKeepsStdoutClean(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount, FreeBytes: 400 << 20, TotalBytes: 8 << 30}})

	if _, err := registry.Mutate(func(r *registry.Registry) error {
		r.LowSpace = &registry.LowSpaceConfig{Default: &registry.LowSpaceThreshold{Bytes: 1 << 30}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	var stderr strings.Builder
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&stderr, r)
		close(done)
	}()
	code := runMove(&stdout, []string{src, "--to", "TestDisk", "--json"})
	w.Close()
	os.Stderr = orig
	<-done
	if code != 0 {
		t.Fatalf("move exit = %d; stdout:\n%s", code, stdout.String())
	}
	if !strings.Contains(stderr.String(), "low space on TestDisk") {
		t.Fatalf("json mode stderr missing warning; got:\n%s", stderr.String())
	}
	if strings.Contains(stdout.String(), "warning") {
		t.Fatalf("json stdout must not carry the warning; got:\n%s", stdout.String())
	}
	if !json.Valid(stdout.Bytes()) {
		t.Fatalf("json stdout is not a single valid document:\n%s", stdout.String())
	}
}

// captureStderr runs fn with os.Stderr swapped for a pipe and returns
// everything written. runMove is synchronous, so the read cannot race.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	fn()
	w.Close()
	os.Stderr = orig
	return <-done
}
