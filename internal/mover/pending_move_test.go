package mover

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

const pendingCrashPhase = "EXTMOVER_PENDING_CRASH_PHASE"
const apfsFixtureUUID = "EXTMOVER_TEST_APFS_VOLUME_UUID"

// Tests use only uniquely generated directories under a specifically named
// opt-in volume. Never point this at a volume containing user data.
func nativeFixture(t *testing.T, uuid string) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Fatal("the APFS fixture must be run on macOS")
	}
	v, err := disks.FindByUUID(uuid)
	if err != nil {
		t.Fatalf("cannot find APFS fixture: %v", err)
	}
	if !strings.HasPrefix(v.Name, "ExtMover-APFS-") || volumeRoot(v.MountPoint) != v.MountPoint {
		t.Fatal("refusing a volume without a dedicated ExtMover-APFS- name and /Volumes mount")
	}
	dir, err := os.MkdirTemp(v.MountPoint, "extmover-test-")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// If the drive was replaced or remounted, leave evidence. Do not
		// remove a directory on an unverified mount.
		if sameDestinationVolume(dir, uuid) == nil && stillSame(dir, info) == nil {
			if err := os.RemoveAll(dir); err != nil {
				t.Errorf("cleanup disposable test directory: %v", err)
			}
		}
	})
	return filepath.Join(dir, "copy")
}

func TestMoveKillHelper(t *testing.T) {
	phase := os.Getenv(pendingCrashPhase)
	if phase == "" {
		t.Skip("only called by the subprocess regression")
	}
	home, err := os.UserHomeDir()
	if err != nil || filepath.Base(home) != "isolated-home" {
		t.Fatal("only run with a disposable HOME")
	}
	root := filepath.Dir(home)
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "external", "copy")
	uuid := "test-volume"
	if nativeUUID := os.Getenv(apfsFixtureUUID); nativeUUID != "" {
		uuid = nativeUUID
		dst = os.Getenv("EXTMOVER_PENDING_TEST_DESTINATION")
		if runtime.GOOS != "darwin" || filepath.Base(dst) != "copy" ||
			!strings.HasPrefix(filepath.Base(filepath.Dir(dst)), "extmover-test-") ||
			!strings.HasPrefix(filepath.Base(volumeRoot(dst)), "ExtMover-APFS-") ||
			sameDestinationVolume(dst, uuid) != nil {
			t.Fatal("refusing a destination outside the authorized disposable APFS fixture")
		}
	} else {
		copyPath = func(_ context.Context, s, d string, _ bool, _ func(string)) error {
			b, err := os.ReadFile(s)
			if err != nil {
				return err
			}
			return os.WriteFile(d, b, 0o600)
		}
	}
	die := func() {
		if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		select {}
	}
	switch phase {
	case "before_link":
		installMoveLink = func(string, string) error { die(); return nil }
	case "before_registry":
		moveRegister = func(func(*registry.Registry) error, func()) (*registry.Registry, error) {
			die()
			return nil, nil
		}
	case "after_registry":
		moveRegister = func(fn func(*registry.Registry) error, _ func()) (*registry.Registry, error) {
			return registry.MutateAfterSave(fn, die)
		}
	default:
		t.Fatal("unrecognized cutoff")
	}
	_, err = Move(MoveOptions{Source: src, Destination: dst, DiskUUID: uuid})
	t.Fatalf("move returned instead of being interrupted: %v", err)
}

func TestInterruptedMoveIsDiscoverableWithoutRegistry(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires SIGKILL and a supported exclusive rename")
	}
	for _, phase := range []string{"before_link", "before_registry", "after_registry"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "isolated-home")
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			src := filepath.Join(root, "source")
			want := []byte("the original data")
			if err := os.WriteFile(src, want, 0o600); err != nil {
				t.Fatal(err)
			}
			dst, uuid := filepath.Join(root, "external", "copy"), "test-volume"
			var vols []disks.Volume
			volumeState, destinationState := "not_observed", "not_checked"
			if nativeUUID := os.Getenv(apfsFixtureUUID); nativeUUID != "" {
				uuid, dst = nativeUUID, nativeFixture(t, nativeUUID)
				v, err := disks.FindByUUID(uuid)
				if err != nil {
					t.Fatal(err)
				}
				vols = []disks.Volume{*v}
				volumeState, destinationState = "mounted_at_expected_path", "present_unverified"
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestMoveKillHelper$")
			cmd.Env = append(os.Environ(), pendingCrashPhase+"="+phase, "EXTMOVER_PENDING_TEST_DESTINATION="+dst)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("expected SIGKILL, got %v: %s", err, out)
			}
			reg, err := registry.LoadReadOnly()
			if err != nil || (reg.FindBySource(src) != nil) != (phase == "after_registry") {
				t.Fatalf("unexpected registry state: %+v %v", reg, err)
			}
			for i := 0; i < 2; i++ {
				m, w := InspectPendingMoves(vols)
				if len(m) != 1 || len(w) != 0 || m[0].Source != src ||
					m[0].DiskUUID != uuid || m[0].VolumeState != volumeState ||
					m[0].DestinationState != destinationState || m[0].OriginalState != "present_unverified" {
					t.Fatalf("restart cannot find a valid intent: %+v %v", m, w)
				}
				p := m[0]
				if p.Original != filepath.Join(src+MoveBackupSuffix, "original") ||
					p.ExternalPath != dst {
					t.Fatalf("wrong recovery paths: %+v", p)
				}
				for _, path := range []string{p.Original, p.ExternalPath} {
					b, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(b, want) {
						t.Fatalf("copy not preserved at %q: %v", path, err)
					}
				}
			}
		})
	}
}

func TestPendingRecordFailureLeavesSourceUnchanged(t *testing.T) {
	src, dst := reclaimFixture(t)
	if err := os.MkdirAll(registry.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pendingMovesDir(), []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Move(MoveOptions{Source: src, Destination: dst})
	if err == nil || !strings.Contains(err.Error(), "save pending-move record") {
		t.Fatalf("move did not fail before publishing: %v", err)
	}
	requireNotExist(t, dst, "destination")
	requireNotExist(t, src+MoveBackupSuffix, "empty marker")
	if b, err := os.ReadFile(src); err != nil || string(b) != "verified original" {
		t.Fatalf("original changed: %q, %v", b, err)
	}
}

func TestPendingInspectionReportsBadRecordsAndRemount(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := PendingMove{Version: pendingMoveVersion, ID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		Source: "/home/synthetic", Original: "/home/synthetic.pre-symlink-backup/original",
		ExternalPath: "/Volumes/fixture/copy", StagedPath: "/Volumes/fixture/.extmover-copy-temp/copy", DiskUUID: "fixture-uuid"}
	if err := persistPendingMove(p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(pendingMovesDir(), p.ID+".json")
	for name, payload := range map[string][]byte{"broken.json": []byte("{"), "oversize.json": bytes.Repeat([]byte(" "), maxPendingMoveBytes+1)} {
		if err := os.WriteFile(filepath.Join(pendingMovesDir(), name), payload, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path, filepath.Join(pendingMovesDir(), "alias.json")); err != nil {
		t.Fatal(err)
	}
	m, warnings := InspectPendingMoves([]disks.Volume{{UUID: p.DiskUUID, MountPoint: "/Volumes/another-fixture"}})
	if len(m) != 1 || len(warnings) != 3 || m[0].VolumeState != "mounted_elsewhere" ||
		m[0].DestinationState != "not_checked" || m[0].CurrentMount != "/Volumes/another-fixture" {
		t.Fatalf("unexpected result %+v %v", m, warnings)
	}
}
