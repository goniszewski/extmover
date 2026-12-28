package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/profiles"
	"extmover/internal/registry"
)

func resolvedEntries(srcs ...string) []profiles.ResolvedEntry {
	entries := make([]profiles.ResolvedEntry, len(srcs))
	for i, s := range srcs {
		entries[i] = profiles.ResolvedEntry{
			ExpandedSource: s,
			ResolvedDest:   "/Volumes/Ext/" + s[strings.LastIndex(s, "/")+1:],
			VolumeUUID:     "V-1",
			VolumeName:     "Ext",
		}
	}
	return entries
}

// TestApplyResolvedSequentialPreservesInputOrder verifies that with
// --parallel 1 (the default), non-nested profiles execute exactly in
// input order, as the previous sequential implementation did.
func TestApplyResolvedSequentialPreservesInputOrder(t *testing.T) {
	resolved := resolvedEntries("/Users/x/a", "/Users/x/b", "/Users/x/c")
	var order []string
	results, failures := applyResolved(resolved, 1, func(r profiles.ResolvedEntry) error {
		order = append(order, r.ExpandedSource)
		return nil
	})
	if failures != 0 {
		t.Fatalf("failures = %d, want 0", failures)
	}
	want := []string{"/Users/x/a", "/Users/x/b", "/Users/x/c"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i, r := range results {
		if !r.OK || r.Source != want[i] {
			t.Errorf("results[%d] = %+v, want OK for %s", i, r, want[i])
		}
	}
}

// TestApplyResolvedNestedMovesDescendantsFirst verifies the dependency
// ordering: even when the profile lists the parent first, the child must
// complete before the parent starts.
func TestApplyResolvedNestedMovesDescendantsFirst(t *testing.T) {
	resolved := resolvedEntries("/Users/x/a", "/Users/x/a/b", "/Users/x/indep")
	var mu sync.Mutex
	var events []string
	move := func(r profiles.ResolvedEntry) error {
		mu.Lock()
		events = append(events, "start "+r.ExpandedSource)
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		events = append(events, "end "+r.ExpandedSource)
		mu.Unlock()
		return nil
	}
	results, failures := applyResolved(resolved, 3, move)
	if failures != 0 {
		t.Fatalf("failures = %d, want 0: %+v", failures, results)
	}
	index := func(e string) int {
		for i, ev := range events {
			if ev == e {
				return i
			}
		}
		return -1
	}
	if index("end /Users/x/a/b") > index("start /Users/x/a") {
		t.Fatalf("parent started before child finished: %v", events)
	}
	if index("start /Users/x/a/b") < 0 || index("start /Users/x/indep") < 0 {
		t.Fatalf("missing move events: %v", events)
	}
	// Results are reported in input order regardless of execution order.
	for i, r := range results {
		if r.Source != resolved[i].ExpandedSource {
			t.Errorf("results[%d].Source = %q, want input order %q", i, r.Source, resolved[i].ExpandedSource)
		}
	}
}

// TestApplyResolvedRunsIndependentEntriesConcurrently proves that
// entries in the same level actually overlap when parallel > 1: two
// moves must both be in flight before either is released.
func TestApplyResolvedRunsIndependentEntriesConcurrently(t *testing.T) {
	resolved := resolvedEntries("/Users/x/a", "/Users/x/b", "/Users/x/c", "/Users/x/d")
	started := make(chan string, len(resolved))
	release := make(chan struct{})
	move := func(r profiles.ResolvedEntry) error {
		started <- r.ExpandedSource
		<-release
		return nil
	}
	done := make(chan struct{})
	go func() {
		applyResolved(resolved, 2, move)
		close(done)
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("second concurrent move did not start; entries are not running in parallel")
		}
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("apply did not finish after release")
	}
}

// TestApplyResolvedDependencyFailureSkipsAncestor verifies that a failed
// child blocks its ancestor (moving the parent would carry the child's
// unmoved data along) while independent entries still complete.
func TestApplyResolvedDependencyFailureSkipsAncestor(t *testing.T) {
	resolved := resolvedEntries("/Users/x/a", "/Users/x/a/b", "/Users/x/indep")
	move := func(r profiles.ResolvedEntry) error {
		if r.ExpandedSource == "/Users/x/a/b" {
			return errors.New("synthetic child failure")
		}
		return nil
	}
	results, failures := applyResolved(resolved, 2, move)
	if failures != 2 {
		t.Fatalf("failures = %d, want 2 (child + skipped parent): %+v", failures, results)
	}
	if results[1].OK || !strings.Contains(results[1].Error, "synthetic child failure") {
		t.Errorf("child result = %+v, want the failure", results[1])
	}
	if results[0].OK || !strings.Contains(results[0].Error, "dependency /Users/x/a/b did not complete") {
		t.Errorf("parent result = %+v, want a dependency skip", results[0])
	}
	if !results[2].OK {
		t.Errorf("independent entry = %+v, want OK", results[2])
	}
}

// TestRunProfileApplyParallelEndToEnd drives the real command with real
// mover.Move calls on tiny synthetic trees: two independent entries apply
// concurrently, both sources end up as symlinks on the target volume, and
// the registry records both entries — exercising the flock-serialized
// registry mutations under concurrency.
func TestRunProfileApplyParallelEndToEnd(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})

	var srcs []string
	for _, name := range []string{"alpha", "beta"} {
		src := filepath.Join(root, name)
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, src)
	}

	profile := map[string]any{
		"version": 1,
		"name":    "parallel-e2e",
		"volume":  map[string]any{"uuid": "V-1"},
		"entries": []map[string]any{
			{"source": srcs[0]},
			{"source": srcs[1]},
		},
	}
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(root, "profile.json")
	if err := os.WriteFile(profilePath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runProfileApply(&buf, []string{"--parallel", "2", "--json", profilePath}); code != 0 {
		t.Fatalf("runProfileApply exit = %d; output:\n%s", code, buf.String())
	}
	for _, src := range srcs {
		target, err := os.Readlink(src)
		if err != nil {
			t.Fatalf("source %s is not a symlink after apply: %v", src, err)
		}
		want := filepath.Join(volMount, "extmover", filepath.Base(src))
		if filepath.Clean(target) != filepath.Clean(want) {
			t.Errorf("link target = %q, want %q", target, want)
		}
		if b, err := os.ReadFile(filepath.Join(want, "file.txt")); err != nil || string(b) == "" {
			t.Errorf("moved data at %s unreadable: %q, %v", want, b, err)
		}
	}
	reg, err := registry.LoadReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 2 {
		t.Fatalf("registry has %d entries, want 2", len(reg.Entries))
	}
}

// TestRunProfileApplyJournalsCompletedMoves pins that profile apply
// journals each completed move — previously the entry point journaled
// nothing at all, violating the one-record-per-completed-operation
// contract the other entry points honor.
func TestRunProfileApplyJournalsCompletedMoves(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "Vol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "Vol", MountPoint: volMount}})

	var srcs []string
	for _, name := range []string{"alpha", "beta"} {
		src := filepath.Join(root, name)
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, src)
	}
	profilePath := writeTestProfile(t, root, srcs...)

	var buf bytes.Buffer
	if code := runProfileApply(&buf, []string{profilePath}); code != 0 {
		t.Fatalf("runProfileApply exit = %d; output:\n%s", code, buf.String())
	}
	recs := loadJournal(t)
	if len(recs) != 2 {
		t.Fatalf("journal has %d records, want 2 (one per completed move): %+v", len(recs), recs)
	}
	seen := map[string]bool{}
	for _, r := range recs {
		if r.Event != journal.Move {
			t.Errorf("record event = %q, want move", r.Event)
		}
		seen[r.Source] = true
	}
	for _, src := range srcs {
		if !seen[src] {
			t.Errorf("no journal record for moved source %s", src)
		}
	}
}
