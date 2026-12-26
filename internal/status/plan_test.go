package status

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/mover"
	"extmover/internal/registry"
)

// staleVolumePath is a recorded external path under a /Volumes root that
// does not exist on the test host (the same convention mover_test uses), so
// fixtures can model a volume that remounted under a new name.
const staleVolumePath = "/Volumes/OldDisk/extmover/item"

// planFixture builds one entry's on-disk shape and returns it with the live
// volume list the classifier should see.
type planFixture struct {
	name string
	// setup creates the fixture and returns the entry plus the live volumes.
	setup func(t *testing.T, root string) (*registry.Entry, []disks.Volume)
	want  RepairState
}

// TestRepairStateOfFixtureStates maps every repair-center fixture state,
// including the interrupted-repair crash window, to exactly one state.
func TestRepairStateOfFixtureStates(t *testing.T) {
	mounted := func(t *testing.T, root, name string) []disks.Volume {
		return []disks.Volume{{UUID: diskUUID, Name: name, MountPoint: filepath.Join(root, name)}}
	}

	fixtures := []planFixture{
		{
			name: "intact link with reachable copy is healthy",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}, mounted(t, root, "TestDisk")
			},
			want: RepairHealthy,
		},
		{
			name: "unmounted disk with intact link is offline",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				ext := filepath.Join(root, "GoneDisk", "extmover", "item") // never created
				src := filepath.Join(root, "item")
				mustSymlink(t, ext, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}, nil
			},
			want: RepairOffline,
		},
		{
			name: "missing source with reachable copy is link-broken",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				return &registry.Entry{Source: filepath.Join(root, "item"), ExternalPath: ext, DiskUUID: diskUUID}, mounted(t, root, "TestDisk")
			},
			want: RepairLinkBroken,
		},
		{
			name: "link aimed elsewhere with reachable copy is link-broken",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				other := filepath.Join(root, "other")
				mustWrite(t, other, "elsewhere")
				src := filepath.Join(root, "item")
				mustSymlink(t, other, src)
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}, mounted(t, root, "TestDisk")
			},
			want: RepairLinkBroken,
		},
		{
			name: "remount under a new name is destination-missing",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				newExt := filepath.Join(root, "NewDisk", "extmover", "item")
				mustWrite(t, newExt, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, staleVolumePath, src) // dangling: old mount is gone
				return &registry.Entry{Source: src, ExternalPath: staleVolumePath, DiskUUID: diskUUID}, mounted(t, root, "NewDisk")
			},
			want: RepairDestMissing,
		},
		{
			name: "real directory at the source is ambiguous",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				ext := filepath.Join(root, "TestDisk", "extmover", "item")
				mustWrite(t, ext, "data")
				src := filepath.Join(root, "item")
				mustWrite(t, filepath.Join(src, "inner.txt"), "real dir")
				return &registry.Entry{Source: src, ExternalPath: ext, DiskUUID: diskUUID}, mounted(t, root, "TestDisk")
			},
			want: RepairAmbiguous,
		},
		{
			name: "missing source and missing copy is ambiguous (broken_both)",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				return &registry.Entry{
					Source:       filepath.Join(root, "item"),                         // never created
					ExternalPath: filepath.Join(root, "TestDisk", "extmover", "item"), // never created
					DiskUUID:     diskUUID,
				}, mounted(t, root, "TestDisk")
			},
			want: RepairAmbiguous,
		},
		{
			name: "interrupted repair crash window is link-broken",
			setup: func(t *testing.T, root string) (*registry.Entry, []disks.Volume) {
				newExt := filepath.Join(root, "NewDisk", "extmover", "item")
				mustWrite(t, newExt, "data")
				src := filepath.Join(root, "item")
				mustSymlink(t, newExt, src) // link already swapped, registry not persisted
				return &registry.Entry{Source: src, ExternalPath: staleVolumePath, DiskUUID: diskUUID}, mounted(t, root, "NewDisk")
			},
			want: RepairLinkBroken,
		},
	}

	for _, tt := range fixtures {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			e, vols := tt.setup(t, root)
			m := Evaluate(e, vols)
			if got := RepairStateOf(e, m); got != tt.want {
				t.Fatalf("RepairStateOf = %q (status %q), want %q", got, m.Status, tt.want)
			}
		})
	}
}

// TestStaleRegistryLinkDetection pins the crash window's edges: it requires
// the live link on the recomputed path, the recorded path gone, and the
// disk mounted.
func TestStaleRegistryLinkDetection(t *testing.T) {
	build := func(t *testing.T, linkTarget string, createRecorded bool, vols []disks.Volume) (*registry.Entry, Entry) {
		root := t.TempDir()
		newExt := filepath.Join(root, "NewDisk", "extmover", "item")
		mustWrite(t, newExt, "data")
		recorded := staleVolumePath
		if createRecorded {
			// A local recorded path that exists: the record cannot be stale.
			recorded = filepath.Join(root, "recorded", "item")
			mustWrite(t, recorded, "data")
		}
		src := filepath.Join(root, "item")
		mustSymlink(t, linkTarget, src)
		e := &registry.Entry{Source: src, ExternalPath: recorded, DiskUUID: diskUUID}
		return e, Evaluate(e, vols)
	}
	newDiskMounted := func(t *testing.T) []disks.Volume {
		return []disks.Volume{{UUID: diskUUID, Name: "NewDisk", MountPoint: t.TempDir()}}
	}
	// The mount point must contain the live copy for the true case; give the
	// true case its own matching volume list.
	matchingVolume := func(t *testing.T, root string) []disks.Volume {
		return []disks.Volume{{UUID: diskUUID, Name: "NewDisk", MountPoint: filepath.Join(root, "NewDisk")}}
	}

	root := t.TempDir()
	live := filepath.Join(root, "NewDisk", "extmover", "item")
	mustWrite(t, live, "data")
	src := filepath.Join(root, "item")
	mustSymlink(t, live, src)
	e := &registry.Entry{Source: src, ExternalPath: staleVolumePath, DiskUUID: diskUUID}
	if m := Evaluate(e, matchingVolume(t, root)); !staleRegistryLink(e, m) {
		t.Fatalf("crash-window fixture must be detected (status %q target %q)", m.Status, m.ReadTarget)
	}

	other := filepath.Join(root, "elsewhere")
	mustWrite(t, other, "x")
	if e, m := build(t, other, false, newDiskMounted(t)); staleRegistryLink(e, m) {
		t.Fatal("a link aimed elsewhere is not the crash window")
	}
	if e, m := build(t, live, true, newDiskMounted(t)); staleRegistryLink(e, m) {
		t.Fatal("a live recorded path is not a stale record")
	}
	if e, m := build(t, live, false, nil); staleRegistryLink(e, m) {
		t.Fatal("an unmounted disk cannot be in the crash window")
	}
}

// TestRemountedPath mirrors mover.Repair's renamed-volume recompute: the
// portion after the recorded /Volumes/<old-name> root moves under the new
// mount point.
func TestRemountedPath(t *testing.T) {
	tests := []struct {
		recorded, mountPoint, want string
	}{
		{"/Volumes/OldDisk/extmover/item", "/Volumes/NewDisk", "/Volumes/NewDisk/extmover/item"},
		{"/Volumes/OldDisk/a/b/c", "/tmp/mp", "/tmp/mp/a/b/c"},
		{"/Users/demo/item", "/tmp/mp", ""}, // not under /Volumes
		{"/Volumes/OldDisk", "/tmp/mp", ""}, // no path below the volume root
	}
	for _, tt := range tests {
		if got := remountedPath(tt.recorded, tt.mountPoint); got != tt.want {
			t.Errorf("remountedPath(%q, %q) = %q, want %q", tt.recorded, tt.mountPoint, got, tt.want)
		}
	}
}

// TestBuildRepairPlanActions pins the offered-action sets per state, the
// exact paths each action carries, and the restore-source byte count.
func TestBuildRepairPlanActions(t *testing.T) {
	mounted := func(root, name string) []disks.Volume {
		return []disks.Volume{{UUID: diskUUID, Name: name, MountPoint: filepath.Join(root, name)}}
	}
	root := t.TempDir()

	// healthy: restore-source offered (the copy is verifiable), no relink.
	healthyExt := filepath.Join(root, "TestDisk", "extmover", "healthy")
	mustWrite(t, healthyExt, "healthy-data") // 12 bytes
	healthySrc := filepath.Join(root, "healthy")
	mustSymlink(t, healthyExt, healthySrc)
	healthy := &registry.Entry{ID: "E-healthy", Source: healthySrc, ExternalPath: healthyExt, DiskUUID: diskUUID}

	// offline: nothing but reveal. Its recorded disk is not among the
	// mounted volumes, so the copy cannot be verified.
	offlineSrc := filepath.Join(root, "offline")
	mustSymlink(t, filepath.Join(root, "GoneDisk", "extmover", "offline"), offlineSrc)
	offline := &registry.Entry{ID: "E-offline", Source: offlineSrc,
		ExternalPath: filepath.Join(root, "GoneDisk", "extmover", "offline"), DiskUUID: "V-GONE"}

	// link-broken with a reachable copy: recreate-link and reveal.
	lbExt := filepath.Join(root, "TestDisk", "extmover", "linkbroken")
	mustWrite(t, lbExt, "linkdata")
	lb := &registry.Entry{ID: "E-lb", Source: filepath.Join(root, "linkbroken"), ExternalPath: lbExt, DiskUUID: diskUUID}

	// destination-missing after a remount: recreate-link aimed at the
	// recomputed path under the new mount point. The remounted disk has its
	// own UUID (Evaluate matches volumes by UUID).
	dmExt := filepath.Join(root, "NewDisk", "extmover", "item")
	mustWrite(t, dmExt, "remounted")
	dmSrc := filepath.Join(root, "destmissing")
	mustSymlink(t, staleVolumePath, dmSrc)
	dm := &registry.Entry{ID: "E-dm", Source: dmSrc, ExternalPath: staleVolumePath, DiskUUID: "V-NEW"}

	// ambiguous: a real directory at the source path.
	adExt := filepath.Join(root, "TestDisk", "extmover", "ambig")
	mustWrite(t, adExt, "dircopy")
	adSrc := filepath.Join(root, "ambig")
	mustWrite(t, filepath.Join(adSrc, "inner.txt"), "real dir")
	ad := &registry.Entry{ID: "E-ad", Source: adSrc, ExternalPath: adExt, DiskUUID: diskUUID}

	vols := append(mounted(root, "TestDisk"),
		disks.Volume{UUID: "V-NEW", Name: "NewDisk", MountPoint: filepath.Join(root, "NewDisk")})
	reg := &registry.Registry{Entries: []*registry.Entry{healthy, offline, lb, dm, ad}}
	plan := BuildRepairPlan(reg, vols, nil)
	if len(plan) != 5 {
		t.Fatalf("plan entries = %d, want 5", len(plan))
	}
	byID := map[string]RepairPlanEntry{}
	for _, p := range plan {
		byID[p.ID] = p
	}

	actionNames := func(p RepairPlanEntry) []string {
		names := make([]string, 0, len(p.Actions))
		for _, a := range p.Actions {
			names = append(names, a.Action)
			if a.Action == ActionForgetEntry && a.Available {
				t.Errorf("%s: forget-entry must be unavailable", p.ID)
			}
		}
		return names
	}

	if p := byID["E-healthy"]; p.State != RepairHealthy ||
		!reflect.DeepEqual(actionNames(p), []string{ActionRestoreSource, ActionReveal, ActionForgetEntry}) {
		t.Fatalf("healthy actions = %v (state %q)", actionNames(p), p.State)
	}
	if p := byID["E-offline"]; p.State != RepairOffline ||
		!reflect.DeepEqual(actionNames(p), []string{ActionReveal, ActionForgetEntry}) {
		t.Fatalf("offline actions = %v (state %q)", actionNames(p), p.State)
	}
	if p := byID["E-lb"]; p.State != RepairLinkBroken ||
		!reflect.DeepEqual(actionNames(p), []string{ActionRecreateLink, ActionReveal, ActionForgetEntry}) {
		t.Fatalf("link-broken actions = %v (state %q)", actionNames(p), p.State)
	}
	if p := byID["E-dm"]; p.State != RepairDestMissing ||
		!reflect.DeepEqual(actionNames(p), []string{ActionRecreateLink, ActionReveal, ActionForgetEntry}) {
		t.Fatalf("destination-missing actions = %v (state %q)", actionNames(p), p.State)
	}
	if p := byID["E-ad"]; p.State != RepairAmbiguous ||
		!reflect.DeepEqual(actionNames(p), []string{ActionReveal, ActionForgetEntry}) {
		t.Fatalf("ambiguous actions = %v (state %q)", actionNames(p), p.State)
	}

	// Exact paths and bytes on the offered actions.
	restore := byID["E-healthy"].Actions[0]
	if !restore.Available || !reflect.DeepEqual(restore.Paths, []string{healthyExt, healthySrc}) || restore.Bytes != 12 {
		t.Fatalf("healthy restore-source = %+v, want paths [%s %s] and 12 bytes", restore, healthyExt, healthySrc)
	}
	recreate := byID["E-lb"].Actions[0]
	if !recreate.Available || !reflect.DeepEqual(recreate.Paths, []string{lb.Source, lbExt}) {
		t.Fatalf("link-broken recreate-link = %+v", recreate)
	}
	if recreate := byID["E-dm"].Actions[0]; !recreate.Available ||
		!reflect.DeepEqual(recreate.Paths, []string{dmSrc, dmExt}) {
		t.Fatalf("destination-missing recreate-link must aim at the recomputed path %s: %+v", dmExt, recreate)
	}
	if reveal := byID["E-offline"].Actions[0]; !reveal.Available ||
		!reflect.DeepEqual(reveal.Paths, []string{offlineSrc, offline.ExternalPath, offline.ExternalPath}) {
		// The offline source is a symlink aimed at the recorded path, so
		// reveal lists source, link target and external path.
		t.Fatalf("offline reveal = %+v", reveal)
	}
}

// TestBuildRepairPlanResidueAndCrashWindow pins residue reporting with
// exact paths and sizes, and the crash window's registry-only completion.
func TestBuildRepairPlanResidueAndCrashWindow(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "NewDisk")
	vols := []disks.Volume{{UUID: diskUUID, Name: "NewDisk", MountPoint: mount}}

	// Leftover .repair-tmp beside a healthy link.
	rExt := filepath.Join(mount, "extmover", "withtmp")
	mustWrite(t, rExt, "payload")
	rSrc := filepath.Join(root, "withtmp")
	mustSymlink(t, rExt, rSrc)
	mustSymlink(t, rExt, rSrc+".repair-tmp")

	// Partial .restore-tmp: an interrupted restore's copy-back.
	sExt := filepath.Join(mount, "extmover", "partial")
	mustWrite(t, sExt, "copy")
	sSrc := filepath.Join(root, "partial")
	mustSymlink(t, sExt, sSrc)
	mustWrite(t, filepath.Join(sSrc+".restore-tmp", "half.txt"), "12345")

	// Crash window: link already on the live copy, record stale. The
	// recorded path's remainder below its volume root must match the live
	// copy's — that is what makes the record stale rather than merely
	// broken.
	cExt := filepath.Join(mount, "extmover", "crash")
	mustWrite(t, cExt, "0123456789")
	cSrc := filepath.Join(root, "crash")
	mustSymlink(t, cExt, cSrc)

	reg := &registry.Registry{Entries: []*registry.Entry{
		{ID: "E-r", Source: rSrc, ExternalPath: rExt, DiskUUID: diskUUID},
		{ID: "E-s", Source: sSrc, ExternalPath: sExt, DiskUUID: diskUUID},
		{ID: "E-c", Source: cSrc, ExternalPath: "/Volumes/OldDisk/extmover/crash", DiskUUID: diskUUID},
	}}
	plan := BuildRepairPlan(reg, vols, nil)
	byID := map[string]RepairPlanEntry{}
	for _, p := range plan {
		byID[p.ID] = p
	}

	rRes := byID["E-r"].Residue
	if len(rRes) != 1 || rRes[0].Kind != ResidueRepairTmp || rRes[0].Path != rSrc+".repair-tmp" ||
		rRes[0].Bytes != int64(len(rExt)) {
		t.Fatalf("repair-tmp residue = %+v, want %s with %d bytes", rRes, rSrc+".repair-tmp", len(rExt))
	}
	sRes := byID["E-s"].Residue
	if len(sRes) != 1 || sRes[0].Kind != ResidueRestoreTmp || sRes[0].Path != sSrc+".restore-tmp" || sRes[0].Bytes != 5 {
		t.Fatalf("restore-tmp residue = %+v, want the partial copy at 5 bytes", sRes)
	}

	c := byID["E-c"]
	if c.State != RepairLinkBroken {
		t.Fatalf("crash-window state = %q, want %q", c.State, RepairLinkBroken)
	}
	var stale *RepairResidue
	for i := range c.Residue {
		if c.Residue[i].Kind == ResidueStaleRegistryLink {
			stale = &c.Residue[i]
		}
	}
	if stale == nil || stale.Path != cExt || stale.Bytes != 10 {
		t.Fatalf("registry-stale-link residue = %+v, want %s at 10 bytes", c.Residue, cExt)
	}
	recreate := c.Actions[0]
	if recreate.Action != ActionRecreateLink || !recreate.Available ||
		!reflect.DeepEqual(recreate.Paths, []string{cSrc, cExt}) || recreate.Note == "" {
		t.Fatalf("crash-window recreate-link = %+v, want an available registry-only completion aimed at %s", recreate, cExt)
	}

	// Entries without interrupted operations report no residue.
	if len(byID["E-r"].Residue) != 1 || len(byID["E-s"].Residue) != 1 {
		t.Fatalf("unexpected extra residue: %+v / %+v", byID["E-r"].Residue, byID["E-s"].Residue)
	}
}

// TestBuildRepairPlanLastEvent cites the most recent matching journal
// record (records are appended chronologically) and nothing for an entry
// with no history.
func TestBuildRepairPlanLastEvent(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "TestDisk")
	mustWrite(t, filepath.Join(mount, "extmover", "a"), "data")
	aSrc := filepath.Join(root, "a")
	mustSymlink(t, filepath.Join(mount, "extmover", "a"), aSrc)
	bSrc := filepath.Join(root, "b")

	at1 := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	at2 := time.Date(2026, 9, 2, 10, 0, 0, 0, time.UTC)
	recs := []journal.Record{
		{At: at1, Event: journal.Move, EntryID: "E-a", Source: aSrc, ExternalPath: "/old/a"},
		{At: at2, Event: journal.Repair, EntryID: "E-a", Source: aSrc, ExternalPath: "/new/a"},
		{At: at2, Event: journal.Move, EntryID: "E-b", Source: bSrc, ExternalPath: "/b"},
	}

	reg := &registry.Registry{Entries: []*registry.Entry{
		{ID: "E-a", Source: aSrc, ExternalPath: "/new/a", DiskUUID: diskUUID},
		{ID: "E-none", Source: filepath.Join(root, "none"), ExternalPath: "/none", DiskUUID: diskUUID},
	}}
	plan := BuildRepairPlan(reg, []disks.Volume{{UUID: diskUUID, Name: "TestDisk", MountPoint: mount}}, recs)
	if len(plan) != 2 {
		t.Fatalf("plan entries = %d, want 2", len(plan))
	}
	last := plan[0].LastEvent
	if last == nil || last.Event != journal.Repair || last.ExternalPath != "/new/a" || !last.At.Equal(at2) {
		t.Fatalf("last event = %+v, want the most recent record (repair -> /new/a)", last)
	}
	if plan[1].LastEvent != nil {
		t.Fatalf("entry with no history must have no last event, got %+v", plan[1].LastEvent)
	}
}

// TestRepairRefusalParityWithCLIPreflight pins RepairRefusal to the exact
// decision table and strings of the CLI's fresh repair preflight
// (cmd/extmover repairPreflightRefusal): healthy, offline and ambiguous are
// always refused; a relink state whose target cannot be verified is
// refused; only a verifiable link-broken or destination-missing proceeds.
// The TUI confirmable repair gates on this helper, so any drift from the
// CLI's gate fails here.
func TestRepairRefusalParityWithCLIPreflight(t *testing.T) {
	tests := []struct {
		name  string
		state RepairState
		m     Entry
		want  string
	}{
		{name: "healthy is refused", state: RepairHealthy, m: Entry{RepairSafe: true},
			want: "nothing to relink"},
		{name: "offline is refused", state: RepairOffline, m: Entry{RepairSafe: true},
			want: "the recorded disk is not mounted, so the relink target cannot be verified"},
		{name: "ambiguous is refused", state: RepairAmbiguous, m: Entry{RepairSafe: true},
			want: "two candidate copies; resolve manually"},
		{name: "link-broken with a verifiable target proceeds", state: RepairLinkBroken,
			m: Entry{RepairSafe: true}, want: ""},
		{name: "destination-missing with a verifiable target proceeds", state: RepairDestMissing,
			m: Entry{RepairSafe: true}, want: ""},
		{name: "link-broken without a verifiable target is refused", state: RepairLinkBroken,
			m: Entry{RepairSafe: false}, want: "the relink target cannot be verified from this state"},
		{name: "destination-missing without a verifiable target is refused", state: RepairDestMissing,
			m: Entry{RepairSafe: false}, want: "the relink target cannot be verified from this state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RepairRefusal(tt.state, tt.m); got != tt.want {
				t.Fatalf("RepairRefusal(%q, RepairSafe=%v) = %q, want %q",
					tt.state, tt.m.RepairSafe, got, tt.want)
			}
		})
	}

	// The same refusals fall out of real on-disk fixtures, classified the
	// way the TUI's transaction classifies: Evaluate + RepairStateOf.
	root := t.TempDir()
	mount := filepath.Join(root, "TestDisk")
	vols := []disks.Volume{{UUID: diskUUID, Name: "TestDisk", MountPoint: mount}}

	mkEntry := func(t *testing.T, name string) *registry.Entry {
		t.Helper()
		return &registry.Entry{ID: "E-" + name, Source: filepath.Join(root, name),
			ExternalPath: filepath.Join(mount, "extmover", name), DiskUUID: diskUUID}
	}

	healthy := mkEntry(t, "healthy")
	mustWrite(t, healthy.ExternalPath, "data")
	mustSymlink(t, healthy.ExternalPath, healthy.Source)

	offline := mkEntry(t, "offline")
	mustSymlink(t, offline.ExternalPath, offline.Source) // copy never created, disk unmounted
	// A recorded disk that is not among the mounted volumes: only then is
	// the entry offline rather than destination-missing.
	offline.DiskUUID = "V-GONE"

	lb := mkEntry(t, "linkbroken")
	mustWrite(t, lb.ExternalPath, "data") // source missing entirely

	ambig := mkEntry(t, "ambiguous")
	mustWrite(t, ambig.ExternalPath, "data")
	mustWrite(t, filepath.Join(ambig.Source, "inner.txt"), "real dir")

	for _, tt := range []struct {
		name string
		e    *registry.Entry
		want string
	}{
		{"healthy fixture", healthy, "nothing to relink"},
		{"offline fixture", offline, "the recorded disk is not mounted, so the relink target cannot be verified"},
		{"link-broken fixture", lb, ""},
		{"ambiguous fixture", ambig, "two candidate copies; resolve manually"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := Evaluate(tt.e, vols)
			if got := RepairRefusal(RepairStateOf(tt.e, m), m); got != tt.want {
				t.Fatalf("fixture refusal = %q (status %q), want %q", got, m.Status, tt.want)
			}
		})
	}
}

// TestBuildRepairPlanEntryMatchesBulkPlan pins the single-entry preview
// helper to exactly the read model the bulk plan reports for the same
// entry, so the TUI's selected-entry preview cannot drift from
// `repair --plan`.
func TestBuildRepairPlanEntryMatchesBulkPlan(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "TestDisk")
	vols := []disks.Volume{{UUID: diskUUID, Name: "TestDisk", MountPoint: mount}}

	mkEntry := func(t *testing.T, name string) *registry.Entry {
		t.Helper()
		return &registry.Entry{ID: "E-" + name, Source: filepath.Join(root, name),
			ExternalPath: filepath.Join(mount, "extmover", name), DiskUUID: diskUUID}
	}
	healthy := mkEntry(t, "healthy")
	mustWrite(t, healthy.ExternalPath, "data")
	mustSymlink(t, healthy.ExternalPath, healthy.Source)
	lb := mkEntry(t, "linkbroken")
	mustWrite(t, lb.ExternalPath, "data")

	reg := &registry.Registry{Entries: []*registry.Entry{healthy, lb}}
	bulk := BuildRepairPlan(reg, vols, nil)
	for i, e := range reg.Entries {
		single := BuildRepairPlanEntry(e, vols, nil)
		if !reflect.DeepEqual(single, bulk[i]) {
			t.Fatalf("single-entry preview for %s differs from the bulk plan:\n%+v\n%+v", e.ID, single, bulk[i])
		}
	}
}

func TestRepairPlanShowsRetainedMoveOriginal(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "source")
	dst := filepath.Join(root, "volume", "copy")
	marker := src + ".pre-symlink-backup"
	mustWrite(t, dst, "live data")
	mustWrite(t, filepath.Join(marker, "original"), "retained data")
	mustSymlink(t, dst, src)
	e := &registry.Entry{Source: src, ExternalPath: dst, DiskUUID: "fixture"}
	p := BuildRepairPlanEntry(e, []disks.Volume{{UUID: e.DiskUUID, MountPoint: filepath.Dir(dst)}}, nil)
	for _, action := range p.Actions {
		if action.Action == ActionRestoreSource && action.Available {
			t.Fatal("repair plan unexpectedly offered restore over a pending original")
		}
	}
	if len(p.Residue) != 1 || p.Residue[0].Kind != ResidueMoveBackup ||
		p.Residue[0].Path != marker || p.Residue[0].Bytes != int64(len("retained data")) {
		t.Fatalf("recovery marker missing from plan: %+v", p.Residue)
	}
}

// TestBuildRepairPlanReportsUndoTmpResidue pins that a leftover .undo-tmp
// marker is reported as residue — previously residue() listed only the
// move-backup, repair-tmp, and restore-tmp suffixes, so an interrupted
// undo's staging (partial copy, possibly the parked previous symlink) was
// invisible to repair --plan.
func TestBuildRepairPlanReportsUndoTmpResidue(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "NewDisk")
	vols := []disks.Volume{{UUID: diskUUID, Name: "NewDisk", MountPoint: mount}}

	ext := filepath.Join(mount, "extmover", "item")
	mustWrite(t, ext, "payload")
	src := filepath.Join(root, "item")
	mustSymlink(t, ext, src)
	// An interrupted undo's marker: staging copy inside.
	mustWrite(t, filepath.Join(src+mover.UndoTmpSuffix, "half.txt"), "12345")

	reg := &registry.Registry{Entries: []*registry.Entry{
		{ID: "E-u", Source: src, ExternalPath: ext, DiskUUID: diskUUID},
	}}
	plan := BuildRepairPlan(reg, vols, nil)
	if len(plan) != 1 {
		t.Fatalf("plan has %d entries, want 1", len(plan))
	}
	res := plan[0].Residue
	if len(res) != 1 || res[0].Kind != ResidueUndoTmp || res[0].Path != src+mover.UndoTmpSuffix || res[0].Bytes != 5 {
		t.Fatalf("undo-tmp residue = %+v, want the partial copy at 5 bytes", res)
	}
}

// TestBuildRepairPlanReportsUnreadableResidue pins that residue whose
// Lstat fails for a reason other than not-exist is REPORTED (with the
// error) instead of silently skipped — previously an unreadable marker
// became invisible to repair --plan. The fixture uses a regular file as
// a path prefix component, which makes Lstat fail with ENOTDIR.
func TestBuildRepairPlanReportsUnreadableResidue(t *testing.T) {
	root := t.TempDir()
	mount := filepath.Join(root, "NewDisk")
	vols := []disks.Volume{{UUID: diskUUID, Name: "NewDisk", MountPoint: mount}}

	ext := filepath.Join(mount, "extmover", "item")
	mustWrite(t, ext, "payload")
	// A regular file where a directory should be: any Lstat below it
	// fails with ENOTDIR, not ErrNotExist.
	blocker := filepath.Join(root, "blocker")
	mustWrite(t, blocker, "i am a file")
	src := filepath.Join(blocker, "item")

	reg := &registry.Registry{Entries: []*registry.Entry{
		{ID: "E-u", Source: src, ExternalPath: ext, DiskUUID: diskUUID},
	}}
	plan := BuildRepairPlan(reg, vols, nil)
	if len(plan) != 1 {
		t.Fatalf("plan has %d entries, want 1", len(plan))
	}
	res := plan[0].Residue
	if len(res) == 0 {
		t.Fatal("unreadable residue was silently skipped")
	}
	found := false
	for _, r := range res {
		if strings.Contains(r.Note, "unreadable") {
			found = true
		}
	}
	if !found {
		t.Fatalf("residue %+v does not report the unreadable marker", res)
	}
}
