package mover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// injectVolumeRoots swaps the volumeRoot seam to recognize synthetic mount
// points, so the remount repair path — which realVolumeRoot can only
// classify under /Volumes — becomes testable with temp directories.
func injectVolumeRoots(t *testing.T, roots ...string) {
	t.Helper()
	orig := volumeRoot
	volumeRoot = func(path string) string {
		for _, r := range roots {
			if path == r || strings.HasPrefix(path, r+"/") {
				return r
			}
		}
		return ""
	}
	t.Cleanup(func() { volumeRoot = orig })
}

// remountFixture builds a moved entry, then simulates a remount by renaming
// the volume directory: same content, new mount point, recorded path gone.
func remountFixture(t *testing.T) (fx fidelityFixture, entry *registry.Entry, oldDst, newMount, newDst string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	oldMount := filepath.Join(root, "oldVol")
	newMount = filepath.Join(root, "newVol")

	fx = makeFidelityFixture(t, filepath.Join(root, "src", "item"))
	oldDst = filepath.Join(oldMount, "extmover", "item")
	entry, err := Move(MoveOptions{Source: fx.root, Destination: oldDst, DiskUUID: "V-1", DiskName: "Vol"})
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	// Inject the synthetic volume roots only after the move: while active,
	// the seam also engages Move's destination-volume check, which wants a
	// real mounted disk.
	injectVolumeRoots(t, oldMount, newMount)
	if err := os.Rename(oldMount, newMount); err != nil {
		t.Fatalf("simulate remount: %v", err)
	}
	newDst = filepath.Join(newMount, "extmover", "item")
	return fx, entry, oldDst, newMount, newDst
}

// TestRepairReanchorsManifestAfterRemount pins the remount repair flow end
// to end: the link is re-pointed, the entry updated, the stored manifest
// re-anchored to the new path, and — the payoff — verify no longer refuses
// with a manifest identity mismatch. Before this fix, any remount+repair
// invalidated the stored-manifest identity and verify/restore/undo refused
// until a manual re-baseline.
func TestRepairReanchorsManifestAfterRemount(t *testing.T) {
	fx, entry, _, newMount, newDst := remountFixture(t)

	if err := Repair(entry, newMount); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if got := linkTarget(t, fx.root); got != newDst {
		t.Errorf("link target = %q, want %q", got, newDst)
	}
	if entry.ExternalPath != newDst {
		t.Errorf("entry.ExternalPath = %q, want %q", entry.ExternalPath, newDst)
	}
	stored, err := loadStoredManifest(entry.ID)
	if err != nil {
		t.Fatalf("loadStoredManifest: %v", err)
	}
	if stored.ExternalPath != newDst {
		t.Errorf("stored manifest not re-anchored: external_path = %q, want %q", stored.ExternalPath, newDst)
	}
	if _, err := VerifyEntry(entry); err != nil {
		t.Errorf("VerifyEntry refuses after remount repair: %v", err)
	}
}

// TestRepairRefusesRemountWithMismatchedContent pins the fail-closed side:
// content at the remounted path that does not match the stored manifest
// refuses the repair before anything is written — the link, the entry, and
// the manifest all stay as they were.
func TestRepairRefusesRemountWithMismatchedContent(t *testing.T) {
	fx, entry, oldDst, newMount, newDst := remountFixture(t)

	// Corrupt one byte at the remounted path.
	p := filepath.Join(newDst, "doc.txt")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xFF
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	manifestBefore, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}

	err = Repair(entry, newMount)
	if err == nil {
		t.Fatal("Repair succeeded despite mismatched remount content")
	}
	if !strings.Contains(err.Error(), "does not match the stored manifest") {
		t.Fatalf("refusal %q does not name the content mismatch", err)
	}
	if got := linkTarget(t, fx.root); got != oldDst {
		t.Errorf("link changed by the refused repair: %q", got)
	}
	if entry.ExternalPath != oldDst {
		t.Errorf("entry mutated by the refused repair: %q", entry.ExternalPath)
	}
	manifestAfter, err := os.ReadFile(ManifestPath(entry.ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(manifestBefore) != string(manifestAfter) {
		t.Error("manifest rewritten by the refused repair")
	}
}

// TestRepairRemountWithoutStoredManifestProceeds pins that pre-manifest
// entries keep today's behavior: no baseline exists, so there is nothing to
// verify or re-anchor, and the repair proceeds.
func TestRepairRemountWithoutStoredManifestProceeds(t *testing.T) {
	fx, entry, _, newMount, newDst := remountFixture(t)
	if err := os.Remove(ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}

	if err := Repair(entry, newMount); err != nil {
		t.Fatalf("Repair without stored manifest: %v", err)
	}
	if got := linkTarget(t, fx.root); got != newDst {
		t.Errorf("link target = %q, want %q", got, newDst)
	}
}

// TestRepairAlreadyLinkedReanchorsManifest pins the crash-recovery path: a
// previous repair swapped the link but crashed before persisting registry
// and manifest. Re-running repair completes both registry-side and
// manifest-side.
func TestRepairAlreadyLinkedReanchorsManifest(t *testing.T) {
	fx, entry, oldDst, newMount, newDst := remountFixture(t)

	// Simulate the crashed repair: link already re-pointed, entry and
	// manifest still recording the old path.
	if err := os.Remove(fx.root); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, newDst, fx.root)

	if err := Repair(entry, newMount); err != nil {
		t.Fatalf("Repair (already linked): %v", err)
	}
	if entry.ExternalPath != newDst {
		t.Errorf("entry.ExternalPath = %q, want %q", entry.ExternalPath, newDst)
	}
	stored, err := loadStoredManifest(entry.ID)
	if err != nil {
		t.Fatalf("loadStoredManifest: %v", err)
	}
	if stored.ExternalPath != newDst {
		t.Errorf("manifest not re-anchored on the already-linked path: %q", stored.ExternalPath)
	}
	if _, err := VerifyEntry(entry); err != nil {
		t.Errorf("VerifyEntry refuses after already-linked repair: %v", err)
	}
	_ = oldDst
}

// TestRepairRemountHashesTreeOnce pins the single-hash property of the
// remount repair: checkRemountContent verifies the content at the new
// mount point and reanchorStoredManifest re-persists that verified
// manifest with the new path identity WITHOUT hashing the tree again.
// Previously both functions built a full manifest, so a remount repair
// hashed the tree twice while holding the exclusive registry lock.
// (Move in the fixture is allowed to hash as much as it likes — the
// counter starts after it.)
func TestRepairRemountHashesTreeOnce(t *testing.T) {
	fx, entry, _, newMount, _ := remountFixture(t)

	orig := buildManifest
	calls := 0
	buildManifest = func(root string) (map[string]manifestEntry, error) {
		calls++
		return orig(root)
	}
	t.Cleanup(func() { buildManifest = orig })

	if err := Repair(entry, newMount); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if calls != 1 {
		t.Fatalf("remount repair hashed the tree %d times, want exactly 1 (check + re-anchor must share one verification)", calls)
	}
	// The re-anchor still happened: the stored manifest carries the new path.
	stored, err := loadStoredManifest(entry.ID)
	if err != nil {
		t.Fatalf("loadStoredManifest: %v", err)
	}
	if stored.ExternalPath != entry.ExternalPath {
		t.Errorf("stored manifest not re-anchored: external_path = %q, want %q", stored.ExternalPath, entry.ExternalPath)
	}
	if got := linkTarget(t, fx.root); got != entry.ExternalPath {
		t.Errorf("link target = %q, want %q", got, entry.ExternalPath)
	}
}

// TestRepairRemountWithoutManifestWarns pins the loud warning for a
// remount relink with no stored manifest — previously the relink to
// unverified bytes happened silently, contradicting Repair's own doc
// comment (restore/undo warn via storedManifestGate for the same
// condition).
func TestRepairRemountWithoutManifestWarns(t *testing.T) {
	fx, entry, _, newMount, _ := remountFixture(t)
	if err := os.Remove(ManifestPath(entry.ID)); err != nil {
		t.Fatal(err)
	}
	stderr := captureStderr(t, func() {
		if err := Repair(entry, newMount); err != nil {
			t.Fatalf("Repair: %v", err)
		}
	})
	if !strings.Contains(stderr, "no stored manifest") {
		t.Fatalf("stderr %q does not warn about the missing baseline", stderr)
	}
	if got := linkTarget(t, fx.root); got != entry.ExternalPath {
		t.Errorf("link target = %q, want %q", got, entry.ExternalPath)
	}
}

// TestRepairMissingSourceRemovesStaleRepairTmp pins that a repair onto a
// missing source drops a stale .repair-tmp first, matching the
// hadSymlink branch — previously only that branch removed it, so an
// interrupted previous repair could block this one (and the residue note
// claimed otherwise).
func TestRepairMissingSourceRemovesStaleRepairTmp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ext := filepath.Join(root, "vol", "item")
	writeFile(t, filepath.Join(ext, "doc.txt"), testPayload)

	src := filepath.Join(root, "home", "item") // missing: never created
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	// A stale repair marker from an interrupted previous repair.
	mustSymlink(t, ext, src+RepairTmpSuffix)

	e := &registry.Entry{Source: src, ExternalPath: ext}
	if err := Repair(e, ""); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if got := linkTarget(t, src); got != ext {
		t.Errorf("link target = %q, want %q", got, ext)
	}
	requireNotExist(t, src+RepairTmpSuffix, "stale repair marker")
}

// TestRepairRefusesSourceSubstitutedDuringRemountHash pins the pre-rename
// re-validation: the remount content hash can take minutes on a large
// tree, and os.Rename atomically replaces whatever sits at the source —
// including a foreign regular file swapped in meanwhile. The repair must
// refuse and leave the foreign node untouched. The substitution is
// injected through the buildManifest seam (which the remount hash uses).
func TestRepairRefusesSourceSubstitutedDuringRemountHash(t *testing.T) {
	fx, entry, _, newMount, _ := remountFixture(t)

	orig := buildManifest
	buildManifest = func(root string) (map[string]manifestEntry, error) {
		m, err := orig(root)
		// After the first hash (the remount content check), replace the
		// managed symlink with a foreign regular file.
		if root == entry.ExternalPath || strings.HasPrefix(root, newMount) {
			if err := os.Remove(fx.root); err == nil {
				_ = os.WriteFile(fx.root, []byte("foreign"), 0o600)
			}
		}
		return m, err
	}
	t.Cleanup(func() { buildManifest = orig })

	err := Repair(entry, newMount)
	if err == nil {
		t.Fatal("Repair succeeded despite the source being substituted mid-hash")
	}
	if !strings.Contains(err.Error(), "changed during the repair") {
		t.Fatalf("error %q does not name the pre-rename re-validation", err)
	}
	// The foreign file is untouched and no repair marker is left behind.
	assertFileContent(t, fx.root, "foreign")
	requireNotExist(t, fx.root+RepairTmpSuffix, "repair tmp")
}
