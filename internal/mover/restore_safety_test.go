package mover

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"extmover/internal/registry"
)

func restoreSafetyFixture(t *testing.T, root string) *registry.Entry {
	t.Helper()
	e := &registry.Entry{ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		Source: filepath.Join(root, "source"), ExternalPath: filepath.Join(root, "external"), DiskUUID: "expected"}
	writeFile(t, e.ExternalPath, testPayload)
	mustSymlink(t, e.ExternalPath, e.Source)
	return e
}

func TestRestorePreservesExistingStage(t *testing.T) {
	e := restoreSafetyFixture(t, t.TempDir())
	residue := filepath.Join(e.Source+RestoreTmpSuffix, "copy")
	writeFile(t, residue, "earlier restore data")
	if err := Restore(RestoreOptions{Entry: e}); err == nil || !strings.Contains(err.Error(), "existing data never replaced") {
		t.Fatalf("restore did not refuse existing staging: %v", err)
	}
	assertFileContent(t, residue, "earlier restore data")
	assertFileContent(t, e.ExternalPath, testPayload)
	if linkTarget(t, e.Source) != e.ExternalPath {
		t.Fatal("link changed")
	}
}

func TestRestoreConcurrentCallsDoNotShareStaging(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	e := restoreSafetyFixture(t, t.TempDir())
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	prior := copyPath
	copyPath = func(s, d string, _ bool, _ func(string)) error {
		close(entered)
		<-release
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		return os.WriteFile(d, b, 0o644)
	}
	defer func() { copyPath = prior }()
	go func() { done <- Restore(RestoreOptions{Entry: e, KeepCopy: true}) }()
	select {
	case err := <-done:
		t.Fatalf("first restore never staged: %v", err)
	case <-entered:
	}
	err := Restore(RestoreOptions{Entry: e, KeepCopy: true})
	close(release)
	if first := <-done; first != nil {
		t.Fatalf("first restore failed: %v", first)
	}
	if err == nil || !strings.Contains(err.Error(), "existing data never replaced") {
		t.Fatalf("second restore did not stop at staging guard: %v", err)
	}
	assertFileContent(t, e.Source, testPayload)
	assertFileContent(t, e.ExternalPath, testPayload)
}

func TestRestoreRefusesWrongVolumeAndRetainsExternalAfterChange(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_copy", true: "after_publication"}[late], func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			e := restoreSafetyFixture(t, t.TempDir())
			prior := restoreVolumeCheck
			restoreVolumeCheck = func(path, uuid string) error {
				if path != e.ExternalPath || uuid != "expected" {
					t.Fatalf("checked wrong destination: %q, %q", path, uuid)
				}
				fi, err := os.Lstat(e.Source)
				if !late || err == nil && fi.Mode().IsRegular() {
					return errors.New("expected external UUID not mounted; different volume at old path")
				}
				return nil
			}
			defer func() { restoreVolumeCheck = prior }()
			if err := Restore(RestoreOptions{Entry: e}); err == nil || !strings.Contains(err.Error(), "different volume") {
				t.Fatalf("restore did not stop: %v", err)
			}
			assertFileContent(t, e.ExternalPath, testPayload)
			if late {
				assertFileContent(t, e.Source, testPayload)
				if linkTarget(t, filepath.Join(e.Source+RestoreTmpSuffix, "link")) != e.ExternalPath {
					t.Fatal("recovery link lost")
				}
			} else if linkTarget(t, e.Source) != e.ExternalPath {
				t.Fatal("source altered")
			}
		})
	}
}

func TestRestoreKillHelper(t *testing.T) {
	phase := os.Getenv("EXTMOVER_RESTORE_TEST_CUT")
	if phase == "" {
		t.Skip("subprocess only")
	}
	home, _ := os.UserHomeDir()
	if filepath.Base(home) != "isolated-restore-home" {
		t.Fatal("requires isolated test HOME")
	}
	e := restoreSafetyFixture(t, filepath.Dir(home))
	kill := func() {
		if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	switch phase {
	case "during_copy":
		copyPath = func(_, d string, _ bool, _ func(string)) error {
			if err := os.WriteFile(d, []byte("partial"), 0o644); err != nil {
				return err
			}
			kill()
			return nil
		}
	case "before_publish":
		restorePublish = func(_, _ string) error { kill(); return nil }
	case "after_publish":
		restoreVolumeCheck = func(string, string) error {
			if fi, err := os.Lstat(e.Source); err == nil && fi.Mode().IsRegular() {
				kill()
			}
			return nil
		}
	default:
		t.Fatal("unknown phase")
	}
	t.Fatalf("restore returned: %v", Restore(RestoreOptions{Entry: e}))
}

func TestInterruptedRestoreLeavesRecoverableData(t *testing.T) {
	for _, phase := range []string{"during_copy", "before_publish", "after_publish"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "isolated-restore-home")
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "-test.run=^TestRestoreKillHelper$")
			cmd.Env = append(os.Environ(), "HOME="+home, "EXTMOVER_RESTORE_TEST_CUT="+phase)
			output, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("expected SIGKILL: %v, %s", err, output)
			}
			src, ext := filepath.Join(root, "source"), filepath.Join(root, "external")
			stage := src + RestoreTmpSuffix
			assertFileContent(t, ext, testPayload)
			switch phase {
			case "during_copy":
				assertFileContent(t, filepath.Join(stage, "copy"), "partial")
				if linkTarget(t, src) != ext {
					t.Fatal("source link changed")
				}
			case "before_publish":
				if _, err := os.Lstat(src); !os.IsNotExist(err) {
					t.Fatalf("unexpected source: %v", err)
				}
				assertFileContent(t, filepath.Join(stage, "copy"), testPayload)
				if linkTarget(t, filepath.Join(stage, "link")) != ext {
					t.Fatal("staged link lost")
				}
			case "after_publish":
				assertFileContent(t, src, testPayload)
				if linkTarget(t, filepath.Join(stage, "link")) != ext {
					t.Fatal("staged link lost")
				}
			}
		})
	}
}

func TestRepairDoesNotRelinkDuringInterruptedRestore(t *testing.T) {
	e := restoreSafetyFixture(t, t.TempDir())
	marker := e.Source + RestoreTmpSuffix
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(e.Source, filepath.Join(marker, "link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(marker, "copy"), testPayload)
	if err := Repair(e, ""); err == nil || !strings.Contains(err.Error(), "pending restore") {
		t.Fatalf("repair relinked during interrupted restore: %v", err)
	}
	if _, err := os.Lstat(e.Source); !os.IsNotExist(err) {
		t.Fatalf("source changed: %v", err)
	}
	assertFileContent(t, filepath.Join(marker, "copy"), testPayload)
	assertFileContent(t, e.ExternalPath, testPayload)
}
