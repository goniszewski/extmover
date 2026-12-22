package registry

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	envHelperProcess = "EXTMOVER_REGISTRY_HELPER_PROCESS"
	envHelperReg     = "EXTMOVER_REGISTRY_HELPER_REG"
	envHelperIdx     = "EXTMOVER_REGISTRY_HELPER_IDX"
	envHelperStart   = "EXTMOVER_REGISTRY_HELPER_START"
	envHelperReady   = "EXTMOVER_REGISTRY_HELPER_READY"

	envNegativeControl = "EXTMOVER_NEGATIVE_CONTROL"
)

var errInjected = errors.New("injected failure")

// ---- helpers ----

func tempRegPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "registry.json")
}

func writeRegFile(t *testing.T, path string, r *Registry) {
	t.Helper()
	data, err := marshalRegistry(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func freshReg(entries ...*Entry) *Registry {
	r := &Registry{Version: currentVersion, Entries: []*Entry{}}
	for _, e := range entries {
		r.Add(e)
	}
	return r
}

func seedEntry(source string) *Entry {
	return &Entry{
		Source:       source,
		ExternalPath: "/Volumes/ext" + source,
		DiskUUID:     "UUID-" + source,
		DiskName:     "ext",
	}
}

func addN(t *testing.T, regPath string, n int, name func(i int) string) []error {
	t.Helper()
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, n)
	var mu sync.Mutex
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := mutatePath(regPath, func(r *Registry) error {
				r.AddIfNew(seedEntry(name(i)))
				return nil
			})
			mu.Lock()
			errs[i] = err
			mu.Unlock()
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

func readReg(t *testing.T, path string) *Registry {
	t.Helper()
	r, err := loadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func swapSeam[T any](t *testing.T, slot *T, replacement T) {
	t.Helper()
	orig := *slot
	*slot = replacement
	t.Cleanup(func() { *slot = orig })
}

func leftoverTemps(t *testing.T, regPath string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Dir(regPath) + "/" + tempPrefix + "*")
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// ---- basic transaction semantics ----

func TestMutateAddsAndPersists(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	reg, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 2 {
		t.Fatalf("returned registry has %d entries, want 2", len(reg.Entries))
	}
	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != 2 {
		t.Fatalf("persisted registry has %d entries, want 2", len(onDisk.Entries))
	}
	if onDisk.Version != currentVersion {
		t.Errorf("version = %d, want %d", onDisk.Version, currentVersion)
	}
	if onDisk.Entries[0].ID != reg.Entries[0].ID {
		t.Errorf("persisted entry ID %s does not match returned %s", onDisk.Entries[0].ID, reg.Entries[0].ID)
	}
}

func TestMutatePreservesExistingFields(t *testing.T) {
	regPath := tempRegPath(t)
	base := freshReg(seedEntry("/a"))
	base.DefaultDiskUUID = "DEFAULT-DISK"
	writeRegFile(t, regPath, base)

	if _, err := mutatePath(regPath, func(r *Registry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	onDisk := readReg(t, regPath)
	if onDisk.DefaultDiskUUID != "DEFAULT-DISK" {
		t.Errorf("default disk lost: %q", onDisk.DefaultDiskUUID)
	}
	if len(onDisk.Entries) != 1 || onDisk.Entries[0].Source != "/a" {
		t.Errorf("entries changed: %+v", onDisk.Entries)
	}
}

func TestMutateOnMissingFileCreatesVersion1(t *testing.T) {
	regPath := tempRegPath(t)

	reg, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/a"))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reg.Version != currentVersion {
		t.Errorf("version = %d, want %d", reg.Version, currentVersion)
	}
	onDisk := readReg(t, regPath)
	if onDisk.Version != currentVersion || len(onDisk.Entries) != 1 {
		t.Errorf("unexpected persisted state: version=%d entries=%d", onDisk.Version, len(onDisk.Entries))
	}
}

func TestMutateMutationErrorLeavesFileUntouched(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	before, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	_, err = mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return errInjected
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want injected failure", err)
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("registry file changed despite mutation error")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d temp files left behind", n)
	}
}

func TestMutateCorruptFileIsNotClobbered(t *testing.T) {
	regPath := tempRegPath(t)
	garbage := []byte("{not json at all")
	if err := os.WriteFile(regPath, garbage, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := mutatePath(regPath, func(r *Registry) error { return nil })
	if err == nil {
		t.Fatal("expected error mutating an unparseable registry")
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(garbage) {
		t.Error("corrupt registry was overwritten")
	}
}

// ---- failure injection ----

func TestMutateWriteFailureInjection(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	before, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	swapSeam(t, &seamWriteFile, func(f *os.File, data []byte) error { return errInjected })

	_, err = mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want injected failure", err)
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("old registry not intact after write failure")
	}
	if _, err := loadFromPath(regPath); err != nil {
		t.Errorf("old registry no longer parseable: %v", err)
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d temp files left behind after write failure", n)
	}
}

func TestMutateSyncFileFailureInjection(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	before, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	swapSeam(t, &seamSyncFile, func(f *os.File) error { return errInjected })

	_, err = mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want injected failure", err)
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("old registry not intact after fsync failure")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d temp files left behind after fsync failure", n)
	}
}

func TestMutateRenameFailureInjection(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))
	before, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}

	swapSeam(t, &seamRename, func(oldname, newname string) error { return errInjected })

	_, err = mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want injected failure", err)
	}
	after, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("old registry not intact after rename failure")
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d temp files left behind after rename failure", n)
	}
}

func TestMutateSyncDirFailureInjection(t *testing.T) {
	regPath := tempRegPath(t)
	writeRegFile(t, regPath, freshReg(seedEntry("/a")))

	swapSeam(t, &seamSyncDir, func(dir string) error { return errInjected })

	_, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/b"))
		return nil
	})
	// The rename already happened, so the new registry is authoritative; the
	// error reports that durability of the replacement is not guaranteed.
	if !errors.Is(err, errInjected) {
		t.Fatalf("err = %v, want injected failure", err)
	}
	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != 2 {
		t.Errorf("entries = %d, want 2 (replacement should be complete)", len(onDisk.Entries))
	}
}

// ---- artifact hygiene ----

func TestMutateSuccessLeavesNoTempsAndKeepsLock(t *testing.T) {
	regPath := tempRegPath(t)
	if _, err := mutatePath(regPath, func(r *Registry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if n := len(leftoverTemps(t, regPath)); n != 0 {
		t.Errorf("%d temp files left behind on success", n)
	}
	if _, err := os.Stat(regPath + ".lock"); err != nil {
		t.Errorf("lock sidecar missing: %v", err)
	}
	// a second transaction must not deadlock or fail
	if _, err := mutatePath(regPath, func(r *Registry) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestStaleTempFilesAreIgnored(t *testing.T) {
	regPath := tempRegPath(t)
	stale := filepath.Join(filepath.Dir(regPath), tempPrefix+"stale-crash")
	if err := os.WriteFile(stale, []byte("garbage from a crashed writer"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(seedEntry("/a"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != 1 {
		t.Errorf("entries = %d, want 1", len(onDisk.Entries))
	}
}

// ---- in-process concurrency ----

func TestConcurrentMutatorsRetainAllEntries(t *testing.T) {
	regPath := tempRegPath(t)
	const writers = 16

	errs := addN(t, regPath, writers, func(i int) string { return fmt.Sprintf("/src-%d", i) })
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != writers {
		t.Fatalf("lost updates: %d/%d entries persisted", len(onDisk.Entries), writers)
	}
	seen := map[string]bool{}
	for _, e := range onDisk.Entries {
		if seen[e.Source] {
			t.Errorf("duplicate source %s", e.Source)
		}
		seen[e.Source] = true
	}
}

func TestConcurrentDuplicateSourceIsDeterministic(t *testing.T) {
	regPath := tempRegPath(t)

	// Two synchronized writers register the same source; exactly one entry
	// may survive, regardless of who wins the lock.
	errs := addN(t, regPath, 2, func(int) string { return "/same-source" })
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != 1 {
		t.Fatalf("duplicate-source outcome not deterministic: %d entries with the same source", len(onDisk.Entries))
	}
	if onDisk.Entries[0].Source != "/same-source" {
		t.Errorf("unexpected source %s", onDisk.Entries[0].Source)
	}
}

func TestConcurrentRemoveAndAddRetainNonConflicting(t *testing.T) {
	regPath := tempRegPath(t)
	base := freshReg(seedEntry("/a"), seedEntry("/b"))
	writeRegFile(t, regPath, base)

	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, err := mutatePath(regPath, func(r *Registry) error {
			e := r.FindBySource("/a")
			if e == nil {
				return errors.New("entry /a missing")
			}
			r.Remove(e.ID)
			return nil
		})
		mu.Lock()
		errs[0] = err
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		<-start
		_, err := mutatePath(regPath, func(r *Registry) error {
			r.AddIfNew(seedEntry("/c"))
			return nil
		})
		mu.Lock()
		errs[1] = err
		mu.Unlock()
	}()
	close(start)
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	onDisk := readReg(t, regPath)
	sources := map[string]bool{}
	for _, e := range onDisk.Entries {
		sources[e.Source] = true
	}
	if sources["/a"] {
		t.Error("/a should have been removed")
	}
	if !sources["/b"] {
		t.Error("non-conflicting entry /b was lost")
	}
	if !sources["/c"] {
		t.Error("concurrent add /c was lost")
	}
}

// ---- cross-process concurrency ----

// TestCrossProcessConcurrentAdds runs synchronized writer subprocesses
// against one registry file and asserts no entry is lost. In helper mode
// (env set) the same test acts as the child: it signals ready, waits for the
// start barrier, then performs one transactional add.
func TestCrossProcessConcurrentAdds(t *testing.T) {
	if os.Getenv(envHelperProcess) == "1" {
		helperProcessMutate(t)
		return
	}

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	writeRegFile(t, regPath, freshReg(seedEntry("/seed")))

	const writers = 4
	ready := func(i int) string { return filepath.Join(dir, fmt.Sprintf("ready-%d", i)) }
	startFile := filepath.Join(dir, "start")

	cmds := make([]*exec.Cmd, writers)
	outputs := make([]*bytes.Buffer, writers)
	for i := 0; i < writers; i++ {
		outputs[i] = &bytes.Buffer{}
		cmd := exec.Command(testBinaryPath(t), "-test.run=^"+t.Name()+"$", "-test.timeout=120s")
		cmd.Env = append(os.Environ(),
			envHelperProcess+"=1",
			envHelperReg+"="+regPath,
			envHelperIdx+"="+strconv.Itoa(i),
			envHelperStart+"="+startFile,
			envHelperReady+"="+ready(i),
		)
		cmd.Stdout = outputs[i]
		cmd.Stderr = outputs[i]
		cmds[i] = cmd
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(30 * time.Second)
	for i := 0; i < writers; i++ {
		for {
			if _, err := os.Stat(ready(i)); err == nil {
				break
			}
			if time.Now().After(deadline) {
				for _, cmd := range cmds {
					cmd.Process.Kill()
				}
				t.Fatal("writer subprocesses did not become ready")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	if err := os.WriteFile(startFile, []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("writer %d failed: %v\n%s", i, err, outputs[i].String())
		}
	}

	onDisk := readReg(t, regPath)
	if len(onDisk.Entries) != writers+1 {
		t.Fatalf("cross-process lost updates: %d/%d entries persisted", len(onDisk.Entries), writers+1)
	}
	seen := map[string]bool{}
	for _, e := range onDisk.Entries {
		seen[e.Source] = true
	}
	if !seen["/seed"] {
		t.Error("seed entry was lost")
	}
	if len(seen) != writers+1 {
		t.Errorf("expected %d distinct sources, got %d", writers+1, len(seen))
	}
}

func helperProcessMutate(t *testing.T) {
	regPath := os.Getenv(envHelperReg)
	ready := os.Getenv(envHelperReady)
	start := os.Getenv(envHelperStart)
	idx := os.Getenv(envHelperIdx)
	if regPath == "" || ready == "" || start == "" {
		fmt.Fprintln(os.Stderr, "helper env not set")
		os.Exit(1)
	}
	if err := os.WriteFile(ready, []byte("ready"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(start); err == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "timed out waiting for start barrier")
			os.Exit(1)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := mutatePath(regPath, func(r *Registry) error {
		r.AddIfNew(&Entry{
			Source:       "/fake/src-" + idx,
			ExternalPath: "/Volumes/ext/src-" + idx,
			DiskUUID:     "UUID-" + idx,
			DiskName:     "ext",
		})
		return nil
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func testBinaryPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// ---- negative control ----

// TestNegativeControlLockBypassLosesUpdates demonstrates that the concurrent
// tests above actually detect lost updates: with the lock seam disabled,
// synchronized writers overwrite each other. Skipped by default because its
// outcome is inherently racy; run explicitly with
// EXTMOVER_NEGATIVE_CONTROL=1 as evidence for the guard.
func TestNegativeControlLockBypassLosesUpdates(t *testing.T) {
	if os.Getenv(envNegativeControl) != "1" {
		t.Skip("set EXTMOVER_NEGATIVE_CONTROL=1 to demonstrate lost updates without the lock")
	}
	regPath := tempRegPath(t)
	swapSeam(t, &seamLock, func(string) (func(), error) { return func() {}, nil })

	const writers = 16
	errs := addN(t, regPath, writers, func(i int) string { return fmt.Sprintf("/src-%d", i) })
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		}
	}
	onDisk, err := loadFromPath(regPath)
	if err != nil {
		t.Fatalf("registry unparseable after unlocked concurrent writes: %v", err)
	}
	t.Logf("negative control: %d/%d writers succeeded, %d/%d entries survived without the lock",
		succeeded, writers, len(onDisk.Entries), writers)
	if len(onDisk.Entries) == writers {
		t.Log("no lost update observed this run (racy by nature); the locked test is the authoritative guard")
	}
}
