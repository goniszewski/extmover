package planner

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// inTempHome pins HOME so the home-relative denylist entries resolve into
// the fixture tree instead of the real user home.
func inTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sparseFile creates a genuine sparse file: one written byte at offset
// size-1, so the allocated blocks stay far below the logical size.
func sparseFile(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte{0xFF}, size-1); err != nil {
		t.Fatal(err)
	}
}

func blocksOf(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no Stat_t for %s", path)
	}
	return int64(st.Blocks) * 512
}

func findCandidate(t *testing.T, res Result, path string) Candidate {
	t.Helper()
	for _, c := range res.Candidates {
		if c.Path == path {
			return c
		}
	}
	t.Fatalf("no candidate %s in result %+v", path, res)
	return Candidate{}
}

func TestScanCandidateTotals(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	outside := t.TempDir()

	// A directory candidate with nested content, a sparse file and an
	// outbound symlink inside it.
	writeFile(t, filepath.Join(root, "dir-a", "file1.txt"), "1000-bytes...")
	writeFile(t, filepath.Join(root, "dir-a", "file2.txt"), "2000-bytes...")
	sparseFile(t, filepath.Join(root, "dir-a", "sparse.bin"), 1<<20)
	writeFile(t, filepath.Join(root, "dir-a", "subdir", "nested.txt"), "500-bytes")
	if err := os.Symlink(filepath.Join(outside, "target.bin"), filepath.Join(root, "dir-a", "link-out")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(outside, "target.bin"), "this must never be counted")

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !res.Complete {
		t.Fatalf("scan incomplete: %+v", res)
	}
	if len(res.Roots) != 1 || res.Roots[0] != root {
		t.Fatalf("roots = %v, want [%s]", res.Roots, root)
	}

	c := findCandidate(t, res, filepath.Join(root, "dir-a"))
	if c.Kind != "directory" {
		t.Fatalf("kind = %q, want directory", c.Kind)
	}
	// logical: 1000+2000+500 byte files plus the 1 MiB sparse logical size;
	// the outbound symlink adds no content bytes.
	if want := int64(len("1000-bytes...") + len("2000-bytes...") + len("500-bytes") + 1<<20); c.LogicalBytes != want {
		t.Fatalf("logical = %d, want %d", c.LogicalBytes, want)
	}
	// counts: file1, file2, sparse, nested; dir-a itself plus subdir; one
	// symlink never followed.
	if c.FileCount != 4 || c.DirCount != 2 || c.SymlinkCount != 1 {
		t.Fatalf("counts = %d/%d/%d, want 4/2/1", c.FileCount, c.DirCount, c.SymlinkCount)
	}
	if c.PhysicalBytes <= 0 {
		t.Fatalf("physical = %d, want > 0", c.PhysicalBytes)
	}
	if c.ReclaimedBytes != c.PhysicalBytes {
		t.Fatalf("reclaimed = %d, want physical %d", c.ReclaimedBytes, c.PhysicalBytes)
	}
	if c.Plan != nil {
		t.Fatalf("plan = %+v, want nil without a destination", c.Plan)
	}
}

func TestScanSparseFileReportsPhysicalBelowLogical(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	sparseFile(t, filepath.Join(root, "sparse.img"), 4<<20)

	// This host's APFS materializes far-offset writes into full blocks, so
	// the seam stands in for a filesystem that reports the hole — the case
	// the physical accounting must handle honestly (physical < logical).
	orig := seamStatOf
	seamStatOf = func(info fs.FileInfo) (blocks, ino int64, ok bool) {
		if info.Name() == "sparse.img" {
			return 1, 42, true
		}
		return orig(info)
	}
	t.Cleanup(func() { seamStatOf = orig })

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	c := findCandidate(t, res, filepath.Join(root, "sparse.img"))
	if c.Kind != "file" {
		t.Fatalf("kind = %q, want file", c.Kind)
	}
	if c.LogicalBytes != 4<<20 {
		t.Fatalf("logical = %d, want %d", c.LogicalBytes, 4<<20)
	}
	if c.PhysicalBytes != 512 {
		t.Fatalf("physical = %d, want 512 (the reported allocated blocks, below logical)", c.PhysicalBytes)
	}
}

func TestScanHardlinkCountedOncePhysically(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	h1 := filepath.Join(root, "hards", "h1")
	h2 := filepath.Join(root, "hards", "h2")
	writeFile(t, h1, "one shared inode")
	if err := os.Link(h1, h2); err != nil {
		t.Fatal(err)
	}

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	c := findCandidate(t, res, filepath.Join(root, "hards"))
	if c.FileCount != 2 {
		t.Fatalf("file count = %d, want 2", c.FileCount)
	}
	if c.LogicalBytes != 2*int64(len("one shared inode")) {
		t.Fatalf("logical = %d, want both sizes counted", c.LogicalBytes)
	}
	oneInode := blocksOf(t, h1)
	if c.PhysicalBytes != oneInode {
		t.Fatalf("physical = %d, want %d (one inode counted once)", c.PhysicalBytes, oneInode)
	}
}

func TestScanSymlinkRootAndMissingRootRefusedPerRoot(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	linkRoot := filepath.Join(root, "linked-root")
	if err := os.Symlink(root, linkRoot); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(root, "good")
	writeFile(t, filepath.Join(good, "data.txt"), "scanned")
	missing := filepath.Join(root, "does-not-exist")

	res, err := Scan(context.Background(), []string{linkRoot, missing, good}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Refused) != 2 {
		t.Fatalf("refused = %+v, want two entries", res.Refused)
	}
	if res.Refused[0].Path != linkRoot || res.Refused[0].Reason != RefuseSymlink {
		t.Fatalf("refused[0] = %+v, want symlink refusal for %s", res.Refused[0], linkRoot)
	}
	if res.Refused[1].Path != missing || res.Refused[1].Reason != RefuseMissing {
		t.Fatalf("refused[1] = %+v, want missing refusal for %s", res.Refused[1], missing)
	}
	if res.Refused[1].Detail == "" {
		t.Fatal("missing refusal must carry the lstat error as detail")
	}
	// The other root is still scanned.
	if len(res.Roots) != 1 || res.Roots[0] != good {
		t.Fatalf("roots = %v, want [%s]", res.Roots, good)
	}
	if c := findCandidate(t, res, filepath.Join(good, "data.txt")); c.LogicalBytes != int64(len("scanned")) {
		t.Fatalf("good root not scanned: %+v", c)
	}
}

func TestScanOtherDeviceExcludedNotCrossed(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "mine", "keep.txt"), " counted")
	writeFile(t, filepath.Join(root, "mine", "otherdisk", " secret.bin"), "never counted")
	writeFile(t, filepath.Join(root, "mount-child", " secret.bin"), "never counted")

	orig := seamDeviceOf
	fakeDev := map[string]uint64{
		filepath.Join(root, "mine", "otherdisk"):                999,
		filepath.Join(root, "mine", "otherdisk", " secret.bin"): 999,
		filepath.Join(root, "mount-child"):                      999,
		filepath.Join(root, "mount-child", " secret.bin"):       999,
	}
	seamDeviceOf = func(path string, info fs.FileInfo) uint64 {
		if dev, ok := fakeDev[path]; ok {
			return dev
		}
		return orig(path, info)
	}
	t.Cleanup(func() { seamDeviceOf = orig })

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !res.Complete {
		t.Fatalf("scan incomplete: %+v", res)
	}

	// The nested other-device directory is itemized and never descended.
	nested := filepath.Join(root, "mine", "otherdisk")
	var nestedExcluded bool
	for _, x := range res.Excluded {
		if x.Path == nested && x.Reason == ReasonOtherVolume {
			nestedExcluded = true
		}
	}
	if !nestedExcluded {
		t.Fatalf("nested other-device subtree not itemized: %+v", res.Excluded)
	}

	// An immediate child on another device is excluded the same way and
	// never becomes a candidate.
	mountChild := filepath.Join(root, "mount-child")
	var childExcluded bool
	for _, x := range res.Excluded {
		if x.Path == mountChild && x.Reason == ReasonOtherVolume {
			childExcluded = true
		}
	}
	if !childExcluded {
		t.Fatalf("other-device child not itemized: %+v", res.Excluded)
	}

	c := findCandidate(t, res, filepath.Join(root, "mine"))
	if c.LogicalBytes != int64(len(" counted")) {
		t.Fatalf("logical = %d, want only the same-device file counted", c.LogicalBytes)
	}
	for _, cand := range res.Candidates {
		if cand.Path == mountChild {
			t.Fatalf("other-device child offered as candidate: %+v", cand)
		}
	}
}

func TestScanRegistryManagedAndExternalLinkExcluded(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(t.TempDir(), "ExtVol")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	vols := []disks.Volume{{UUID: "V-1", Name: "ExtVol", MountPoint: volMount}}

	writeFile(t, filepath.Join(volMount, "data.bin"), "external copy")
	writeFile(t, filepath.Join(root, "plain.txt"), " candidate")
	if err := os.Symlink(filepath.Join(volMount, "data.bin"), filepath.Join(root, "tracked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(volMount, "data.bin"), filepath.Join(root, "stray")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "plain.txt"), filepath.Join(root, "internal-link")); err != nil {
		t.Fatal(err)
	}
	reg := &registry.Registry{Entries: []*registry.Entry{
		{ID: "01", Source: filepath.Join(root, "tracked"), ExternalPath: filepath.Join(volMount, "data.bin"), DiskUUID: "V-1"},
	}}

	res, err := Scan(context.Background(), []string{root}, Options{Registry: reg, Volumes: vols})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	var managedExcluded, linkExcluded bool
	for _, x := range res.Excluded {
		if x.Path == filepath.Join(root, "tracked") && x.Reason == ReasonRegistryManaged {
			managedExcluded = true
		}
		if x.Path == filepath.Join(root, "tracked") && x.Reason == ReasonExternalLink {
			t.Fatalf("registry-managed entry must win over external-link: %+v", x)
		}
		if x.Path == filepath.Join(root, "stray") && x.Reason == ReasonExternalLink {
			linkExcluded = true
		}
	}
	if !managedExcluded {
		t.Fatalf("registry-managed source not itemized: %+v", res.Excluded)
	}
	if !linkExcluded {
		t.Fatalf("external-volume link not itemized: %+v", res.Excluded)
	}
	// The internal symlink is a legitimate candidate; only its link node counts.
	c := findCandidate(t, res, filepath.Join(root, "internal-link"))
	if c.Kind != "symlink" || c.SymlinkCount != 1 || c.LogicalBytes != 0 {
		t.Fatalf("internal symlink candidate = %+v, want an unfollowed symlink", c)
	}
}

func TestDenyReasonMatchesR1List(t *testing.T) {
	t.Setenv("HOME", "/tmp/planner-deny-home")
	home := "/tmp/planner-deny-home"
	tests := []struct {
		path string
		want string
	}{
		{"/System", "/System"},
		{"/System/Library", "/System"},
		{"/usr", "/usr"},
		{"/usr/local/bin", "/usr"},
		{"/bin", "/bin"},
		{"/sbin", "/sbin"},
		{"/private/var/db", "/private"},
		{"/Library", "/Library"},
		{"/opt", "/opt"},
		{"/opt/homebrew/bin", "/opt"},
		{"/Volumes", "/Volumes"},
		{"/Volumes/Disk/stuff", "/Volumes"},
		{home + "/Library", home + "/Library"},
		{home + "/Library/Containers", home + "/Library/Containers"},
		{home + "/Library/Containers/com.apple.Safari", home + "/Library/Containers"},
		{home + "/Library/Group Containers/x", home + "/Library/Group Containers"},
		{home + "/Library/Mobile Documents/x", home + "/Library/Mobile Documents"},
		// The rest of ~/Library is candidate material, and near-misses
		// outside the listed namespaces are not denied either.
		{home + "/Library/Desktop", ""},
		{home + "/Libraries", ""},
		{"/usrshare", ""},
		{"/VolumesAlt", ""},
	}
	for _, tt := range tests {
		if got := DenyReason(tt.path); got != tt.want {
			t.Errorf("DenyReason(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestScanDenylistRootsAndChildrenNeverCandidates(t *testing.T) {
	home := inTempHome(t)
	writeFile(t, filepath.Join(home, "Music", "song.mp3"), " candidate")
	writeFile(t, filepath.Join(home, "Library", "caches.db"), "never counted")
	writeFile(t, filepath.Join(home, "Library", "Containers", "bundle", "data"), "never counted")

	// A denylist child of a scanned root is itemized, never offered.
	res, err := Scan(context.Background(), []string{home}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var denied bool
	for _, x := range res.Excluded {
		if x.Path == filepath.Join(home, "Library") && x.Reason == ReasonDenylist {
			denied = true
		}
	}
	if !denied {
		t.Fatalf("~/Library child not itemized as denylist: %+v", res.Excluded)
	}
	findCandidate(t, res, filepath.Join(home, "Music"))
	for _, cand := range res.Candidates {
		if cand.Path == filepath.Join(home, "Library") {
			t.Fatalf("denylist path offered as candidate: %+v", cand)
		}
	}
	// Its content was never walked.
	if res.Totals.LogicalBytes != int64(len(" candidate")) {
		t.Fatalf("logical total = %d, want only Music counted", res.Totals.LogicalBytes)
	}

	// A denylist path given as a root is itemized, not scanned — both the
	// container plumbing and ~/Library itself.
	for _, root := range []string{
		filepath.Join(home, "Library", "Containers"),
		filepath.Join(home, "Library"),
	} {
		res, err = Scan(context.Background(), []string{root}, Options{})
		if err != nil {
			t.Fatalf("Scan(%s): %v", root, err)
		}
		if len(res.Roots) != 0 || len(res.Candidates) != 0 {
			t.Fatalf("denylist root %s was scanned: roots=%v candidates=%+v", root, res.Roots, res.Candidates)
		}
		if len(res.Excluded) != 1 || res.Excluded[0].Reason != ReasonDenylist {
			t.Fatalf("excluded = %+v, want one denylist exclusion for %s", res.Excluded, root)
		}
	}
}

func TestScanUnreadableDirItemizedIncompleteScanContinues(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("unreadable directories do not exist for root")
	}
	inTempHome(t)
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	writeFile(t, filepath.Join(locked, "hidden.txt"), "unreadable")
	writeFile(t, filepath.Join(root, "after", "ok.txt"), " counted")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v (unreadable paths must not fail the scan)", err)
	}
	if res.Complete {
		t.Fatal("complete = true, want false with unreadable paths")
	}
	var found bool
	for _, u := range res.Unreadable {
		if u.Path == locked && u.Error != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("unreadable itemization missing: %+v", res.Unreadable)
	}
	// The scan continued past the locked directory.
	c := findCandidate(t, res, filepath.Join(root, "after"))
	if c.LogicalBytes != int64(len(" counted")) {
		t.Fatalf("after candidate = %+v", c)
	}
}

func TestScanContextCancelMidWalkReturnsPromptlyPartial(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a", "one.txt"), " counted")
	writeFile(t, filepath.Join(root, "a", "two.txt"), "never counted")
	writeFile(t, filepath.Join(root, "b", "three.txt"), "never counted")

	ctx, cancel := context.WithCancel(context.Background())
	orig := seamDeviceOf
	seamDeviceOf = func(path string, info fs.FileInfo) uint64 {
		if path == filepath.Join(root, "a", "one.txt") {
			cancel()
		}
		return orig(path, info)
	}
	t.Cleanup(func() { seamDeviceOf = orig })

	res, err := Scan(ctx, []string{root}, Options{})
	if err != context.Canceled {
		t.Fatalf("Scan error = %v, want context.Canceled", err)
	}
	if res.Complete {
		t.Fatal("complete = true, want false for an interrupted scan")
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("candidates = %+v, want only the partial first candidate", res.Candidates)
	}
	partial := res.Candidates[0]
	if !partial.Incomplete {
		t.Fatalf("partial candidate not marked incomplete: %+v", partial)
	}
	// The walk stopped at the cancellation point: the first file was
	// counted, everything after it was not.
	if partial.FileCount != 1 || partial.LogicalBytes != int64(len(" counted")) {
		t.Fatalf("partial candidate = %+v, want only one.txt counted", partial)
	}
	// Totals cover the partial set, not the missing candidates.
	if res.Totals.SelectedCount != 1 {
		t.Fatalf("totals = %+v, want one selected candidate", res.Totals)
	}
}

func TestScanDestinationProducesMovePlans(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(t.TempDir(), "PlanDisk")
	if err := os.MkdirAll(volMount, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "big", "data.bin"), "payload")

	res, err := Scan(context.Background(), []string{root}, Options{
		Destination: disks.Volume{UUID: "V-9", Name: "PlanDisk", MountPoint: volMount, FreeBytes: 5000, TotalBytes: 9000},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	c := findCandidate(t, res, filepath.Join(root, "big"))
	if c.Plan == nil {
		t.Fatal("plan missing, want a move dry-run verdict per candidate")
	}
	if c.Plan.Source != c.Path {
		t.Fatalf("plan source = %q, want %q", c.Plan.Source, c.Path)
	}
	if want := filepath.Join(volMount, "extmover", "big"); c.Plan.Destination != want {
		t.Fatalf("plan destination = %q, want %q", c.Plan.Destination, want)
	}
	// The planner must not re-derive the mover's numbers.
	if c.Plan.LogicalBytes != c.LogicalBytes {
		t.Fatalf("plan logical = %d, want candidate logical %d", c.Plan.LogicalBytes, c.LogicalBytes)
	}
	if c.Plan.FileCount != c.FileCount {
		t.Fatalf("plan file count = %d, want %d", c.Plan.FileCount, c.FileCount)
	}
	if !c.Plan.Admissible {
		t.Fatalf("plan inadmissible: %+v", c.Plan.Checks)
	}
}

func TestScanDeduplicatesRoots(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "x.txt"), "once")

	res, err := Scan(context.Background(), []string{root, root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("candidates = %+v, want the child reported once", res.Candidates)
	}
}

func TestScanTotalsReportSelectedSet(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "one", "a.txt"), "12345")
	writeFile(t, filepath.Join(root, "two", "b.txt"), "123")
	writeFile(t, filepath.Join(root, "three", "c.txt"), "1")

	res, err := Scan(context.Background(), []string{root}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Totals.SelectedCount != 3 {
		t.Fatalf("selected = %d, want 3", res.Totals.SelectedCount)
	}
	if want := int64(len("12345") + len("123") + len("1")); res.Totals.LogicalBytes != want {
		t.Fatalf("logical total = %d, want %d", res.Totals.LogicalBytes, want)
	}
	var reclaimTotal int64
	for _, c := range res.Candidates {
		reclaimTotal += c.ReclaimedBytes
	}
	if res.Totals.ReclaimedBytes != reclaimTotal {
		t.Fatalf("reclaimed total = %d, want %d (sum of candidates)", res.Totals.ReclaimedBytes, reclaimTotal)
	}
	var fileTotal int64
	for _, c := range res.Candidates {
		fileTotal += c.FileCount
	}
	if res.Totals.FileCount != fileTotal {
		t.Fatalf("file total = %d, want %d", res.Totals.FileCount, fileTotal)
	}
}
