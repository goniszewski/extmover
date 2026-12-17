package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/status"
)

// repairPlanFixture builds a registry holding one entry per repair-center
// state plus the on-disk fixture tree and live volume list it needs. The
// entry IDs double as state labels.
func repairPlanFixture(t *testing.T) (root string, vols []disks.Volume) {
	t.Helper()
	root = t.TempDir()
	diskAt := func(name string) string { return filepath.Join(root, name) }

	// healthy: intact link, reachable copy.
	healthyExt := filepath.Join(diskAt("TestDisk"), "extmover", "healthy")
	writeTestFile(t, healthyExt, "healthy-data")
	healthySrc := filepath.Join(root, "healthy")
	if err := os.Symlink(healthyExt, healthySrc); err != nil {
		t.Fatal(err)
	}

	// offline: link intact and aimed at the recorded path, recorded disk
	// never mounted, copy never created.
	offlineSrc := filepath.Join(root, "offline")
	if err := os.Symlink(filepath.Join(diskAt("GoneDisk"), "extmover", "offline"), offlineSrc); err != nil {
		t.Fatal(err)
	}

	// link-broken: source deleted, copy reachable.
	lbExt := filepath.Join(diskAt("TestDisk"), "extmover", "linkbroken")
	writeTestFile(t, lbExt, "linkdata")

	// destination-missing after a remount under a new name: the link still
	// aims at the recorded old-mount path; the copy lives under the new
	// mount point of the same disk UUID.
	dmExt := filepath.Join(diskAt("NewVol"), "extmover", "destmissing")
	writeTestFile(t, dmExt, "remounted")
	dmSrc := filepath.Join(root, "destmissing")
	if err := os.Symlink("/Volumes/OldVol/extmover/destmissing", dmSrc); err != nil {
		t.Fatal(err)
	}

	// ambiguous: a real directory at the source path, copy reachable.
	adExt := filepath.Join(diskAt("TestDisk"), "extmover", "ambig")
	writeTestFile(t, adExt, "dircopy")
	adSrc := filepath.Join(root, "ambig")
	writeTestFile(t, filepath.Join(adSrc, "inner.txt"), "real dir")

	// ambiguous (broken_both): source missing and copy missing, disk mounted.
	ab := &registry.Entry{
		ID:           "E-both",
		Source:       filepath.Join(root, "both"),
		ExternalPath: filepath.Join(diskAt("TestDisk"), "extmover", "both"),
		DiskUUID:     "V-1",
		DiskName:     "TestDisk",
	}

	entries := []*registry.Entry{
		{ID: "E-healthy", Source: healthySrc, ExternalPath: healthyExt, DiskUUID: "V-1", DiskName: "TestDisk"},
		{ID: "E-offline", Source: offlineSrc, ExternalPath: filepath.Join(diskAt("GoneDisk"), "extmover", "offline"), DiskUUID: "V-GONE", DiskName: "GoneDisk"},
		{ID: "E-linkbroken", Source: filepath.Join(root, "linkbroken"), ExternalPath: lbExt, DiskUUID: "V-1", DiskName: "TestDisk"},
		{ID: "E-destmissing", Source: dmSrc, ExternalPath: "/Volumes/OldVol/extmover/destmissing", DiskUUID: "V-4", DiskName: "NewVol"},
		{ID: "E-ambig", Source: adSrc, ExternalPath: adExt, DiskUUID: "V-1", DiskName: "TestDisk"},
		ab,
	}
	writeRegistryFixture(t, entries)
	return root, []disks.Volume{
		{UUID: "V-1", Name: "TestDisk", MountPoint: diskAt("TestDisk")},
		{UUID: "V-4", Name: "NewVol", MountPoint: diskAt("NewVol")},
	}
}

// TestRepairPlanJSONFixtureStates is acceptance criterion 1 and 2: one
// entry per state maps to its repair-center state with exactly the offered
// actions, exact paths, restore byte counts, and forget-entry unavailable.
func TestRepairPlanJSONFixtureStates(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, vols := repairPlanFixture(t)
	pinVolumes(t, vols)

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("repair --plan exit = %d; output:\n%s", code, buf.String())
	}

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v\n%s", err, buf.String())
	}
	if cmd != "repair" {
		t.Fatalf("cmd = %q, want repair", cmd)
	}
	var p repairPlanPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if !p.DryRun {
		t.Fatal("the plan envelope must carry dry_run=true")
	}
	if len(p.Entries) != 6 {
		t.Fatalf("entries = %d, want 6", len(p.Entries))
	}
	byID := map[string]status.RepairPlanEntry{}
	for _, e := range p.Entries {
		byID[e.ID] = e
	}

	actionNames := func(id string) []string {
		names := make([]string, 0, 4)
		for _, a := range byID[id].Actions {
			names = append(names, a.Action)
		}
		return names
	}
	forgetUnavailable := func(id string) {
		t.Helper()
		for _, a := range byID[id].Actions {
			if a.Action == status.ActionForgetEntry && a.Available {
				t.Fatalf("%s: forget-entry must be reported unavailable", id)
			}
		}
	}

	if got, want := byID["E-healthy"].State, status.RepairHealthy; got != want {
		t.Fatalf("healthy state = %q, want %q", got, want)
	}
	if got, want := actionNames("E-healthy"), []string{status.ActionRestoreSource, status.ActionReveal, status.ActionForgetEntry}; !reflectActions(got, want) {
		t.Fatalf("healthy actions = %v, want %v (no recreate-link: nothing to relink)", got, want)
	}
	restore := byID["E-healthy"].Actions[0]
	if restore.Bytes != int64(len("healthy-data")) ||
		!reflectPaths(restore.Paths, []string{byID["E-healthy"].ExternalPath, byID["E-healthy"].Source}) {
		t.Fatalf("healthy restore-source = %+v", restore)
	}

	if got, want := byID["E-offline"].State, status.RepairOffline; got != want {
		t.Fatalf("offline state = %q, want %q", got, want)
	}
	if got, want := actionNames("E-offline"), []string{status.ActionReveal, status.ActionForgetEntry}; !reflectActions(got, want) {
		t.Fatalf("offline must offer only reveal (+unavailable forget-entry), got %v", got)
	}

	if got, want := byID["E-linkbroken"].State, status.RepairLinkBroken; got != want {
		t.Fatalf("link-broken state = %q, want %q", got, want)
	}
	if got, want := actionNames("E-linkbroken"), []string{status.ActionRecreateLink, status.ActionReveal, status.ActionForgetEntry}; !reflectActions(got, want) {
		t.Fatalf("link-broken actions = %v, want %v", got, want)
	}
	recreate := byID["E-linkbroken"].Actions[0]
	if recreate.Paths == nil || recreate.Paths[0] != byID["E-linkbroken"].Source ||
		recreate.Paths[1] != byID["E-linkbroken"].ExternalPath {
		t.Fatalf("link-broken recreate-link paths = %+v", recreate)
	}

	if got, want := byID["E-destmissing"].State, status.RepairDestMissing; got != want {
		t.Fatalf("destination-missing state = %q, want %q", got, want)
	}
	dmRecreate := byID["E-destmissing"].Actions[0]
	wantTarget := filepath.Join(root, "NewVol", "extmover", "destmissing")
	if !dmRecreate.Available || !reflectPaths(dmRecreate.Paths, []string{byID["E-destmissing"].Source, wantTarget}) {
		t.Fatalf("destination-missing recreate-link = %+v, want it aimed at the recomputed %s", dmRecreate, wantTarget)
	}

	for _, id := range []string{"E-ambig", "E-both"} {
		if got, want := byID[id].State, status.RepairAmbiguous; got != want {
			t.Fatalf("%s state = %q, want %q", id, got, want)
		}
		if got, want := actionNames(id), []string{status.ActionReveal, status.ActionForgetEntry}; !reflectActions(got, want) {
			t.Fatalf("%s must offer only reveal (+unavailable forget-entry), got %v", id, got)
		}
	}
	for _, id := range []string{"E-healthy", "E-offline", "E-linkbroken", "E-destmissing", "E-ambig", "E-both"} {
		forgetUnavailable(id)
	}
}

// TestRepairPlanResidueCrashWindowAndCompletion is acceptance criterion 3:
// leftover temps and the crash window are reported with exact paths and
// sizes, the crash window offers recreate-link as a registry-only
// completion, and a real repair completes it without touching the
// filesystem.
func TestRepairPlanResidueCrashWindowAndCompletion(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	mount := filepath.Join(root, "CrashNew")

	payload := "0123456789"
	crashExt := filepath.Join(mount, "extmover", "crashitem")
	writeTestFile(t, crashExt, payload)
	crashSrc := filepath.Join(root, "crashitem")
	if err := os.Symlink(crashExt, crashSrc); err != nil {
		t.Fatal(err)
	}

	// Leftover .repair-tmp beside an intact link.
	tmpSrc := filepath.Join(root, "withtmp")
	tmpExt := filepath.Join(mount, "extmover", "withtmp")
	writeTestFile(t, tmpExt, "payload")
	if err := os.Symlink(tmpExt, tmpSrc); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmpExt, tmpSrc+".repair-tmp"); err != nil {
		t.Fatal(err)
	}

	// Leftover partial .restore-tmp from an interrupted restore.
	partialSrc := filepath.Join(root, "partial")
	partialExt := filepath.Join(mount, "extmover", "partial")
	writeTestFile(t, partialExt, "copy")
	if err := os.Symlink(partialExt, partialSrc); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(partialSrc+".restore-tmp", "half.txt"), "12345")

	entries := []*registry.Entry{
		{ID: "E-crash", Source: crashSrc, ExternalPath: "/Volumes/CrashOld/extmover/crashitem", DiskUUID: "V-1", DiskName: "CrashNew"},
		{ID: "E-tmp", Source: tmpSrc, ExternalPath: tmpExt, DiskUUID: "V-1", DiskName: "CrashNew"},
		{ID: "E-partial", Source: partialSrc, ExternalPath: partialExt, DiskUUID: "V-1", DiskName: "CrashNew"},
	}
	writeRegistryFixture(t, entries)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "CrashNew", MountPoint: mount}})

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("repair --plan exit = %d; output:\n%s", code, buf.String())
	}
	var p repairPlanPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	byID := map[string]status.RepairPlanEntry{}
	for _, e := range p.Entries {
		byID[e.ID] = e
	}

	tmpRes := byID["E-tmp"].Residue
	if len(tmpRes) != 1 || tmpRes[0].Kind != status.ResidueRepairTmp ||
		tmpRes[0].Path != tmpSrc+".repair-tmp" || tmpRes[0].Bytes != int64(len(tmpExt)) {
		t.Fatalf("repair-tmp residue = %+v, want %s.repair-tmp with %d bytes", tmpRes, tmpSrc, len(tmpExt))
	}
	partialRes := byID["E-partial"].Residue
	if len(partialRes) != 1 || partialRes[0].Kind != status.ResidueRestoreTmp ||
		partialRes[0].Path != partialSrc+".restore-tmp" || partialRes[0].Bytes != 5 {
		t.Fatalf("restore-tmp residue = %+v, want the partial copy at 5 bytes", partialRes)
	}

	crash := byID["E-crash"]
	if crash.State != status.RepairLinkBroken {
		t.Fatalf("crash-window state = %q, want %q", crash.State, status.RepairLinkBroken)
	}
	var stale *status.RepairResidue
	for i := range crash.Residue {
		if crash.Residue[i].Kind == status.ResidueStaleRegistryLink {
			stale = &crash.Residue[i]
		}
	}
	if stale == nil || stale.Path != crashExt || stale.Bytes != int64(len(payload)) {
		t.Fatalf("registry-stale-link residue = %+v, want %s at %d bytes", crash.Residue, crashExt, len(payload))
	}
	recreate := crash.Actions[0]
	if recreate.Action != status.ActionRecreateLink || !recreate.Available ||
		!reflectPaths(recreate.Paths, []string{crashSrc, crashExt}) || recreate.Note == "" {
		t.Fatalf("crash-window recreate-link = %+v, want an available registry-only completion", recreate)
	}

	// The offered completion is real: repair updates only the registry.
	before := snapshotTree(t, root)
	var apply bytes.Buffer
	if code := runRepair(&apply, []string{crashSrc}); code != 0 {
		t.Fatalf("repair apply exit = %d; output:\n%s", code, apply.String())
	}
	if target, err := os.Readlink(crashSrc); err != nil || target != crashExt {
		t.Fatalf("link changed during the registry-only completion: %q (%v)", target, err)
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	e := reg.FindBySource(crashSrc)
	if e == nil || e.ExternalPath != crashExt {
		t.Fatalf("registry after completion = %+v, want the recorded path updated to %s", e, crashExt)
	}
	recs := loadJournal(t)
	if len(recs) == 0 || recs[len(recs)-1].Event != journal.Repair ||
		recs[len(recs)-1].ExternalPath != crashExt || recs[len(recs)-1].EntryID != "E-crash" {
		t.Fatalf("journal after completion = %+v, want one repair record for E-crash at %s", recs, crashExt)
	}
	after := snapshotTree(t, root)
	if !maps.Equal(before, after) {
		t.Fatal("the registry-only completion changed the fixture tree")
	}
}

// TestRepairPlanWritesNothing is acceptance criterion 4: the plan (JSON,
// text, and filtered) leaves the registry, journal, manifests and fixture
// trees byte-identical.
func TestRepairPlanWritesNothing(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, vols := repairPlanFixture(t)
	pinVolumes(t, vols)
	if err := journal.Append(journal.Record{Event: journal.Move, EntryID: "E-healthy",
		Source: filepath.Join(root, "healthy"), ExternalPath: "/Volumes/TestDisk/extmover/healthy"}); err != nil {
		t.Fatal(err)
	}

	before := map[string]map[string]string{
		"root": snapshotTree(t, root),
		"home": snapshotTree(t, os.Getenv("HOME")),
	}
	for _, args := range [][]string{{"--plan"}, {"--plan", "--json"}, {"--plan", "--json", filepath.Join(root, "healthy")}} {
		var buf bytes.Buffer
		if code := runRepair(&buf, args); code != 0 {
			t.Fatalf("repair %v exit = %d; output:\n%s", args, code, buf.String())
		}
	}
	for label, beforeSnap := range before {
		dir := root
		if label == "home" {
			dir = os.Getenv("HOME")
		}
		if !maps.Equal(beforeSnap, snapshotTree(t, dir)) {
			t.Errorf("%s tree changed during repair --plan", label)
		}
	}
}

// TestRepairPreflightRefusals is acceptance criterion 5: healthy, offline
// and ambiguous entries are refused with a one-line error naming the live
// state, and an entry whose state changed between plan and apply (the
// external copy removed after the plan) is refused by the fresh preflight.
func TestRepairPreflightRefusals(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, vols := repairPlanFixture(t)
	pinVolumes(t, vols)

	refused := []struct {
		id, source, wantState string
	}{
		{"E-healthy", filepath.Join(root, "healthy"), "healthy"},
		{"E-offline", filepath.Join(root, "offline"), "offline"},
		{"E-ambig", filepath.Join(root, "ambig"), "ambiguous"},
		{"E-both", filepath.Join(root, "both"), "ambiguous"},
	}
	// Warm the mutation lock's sidecar file so the comparison below measures
	// the refused commands, not the lock's first creation.
	if _, err := registry.Mutate(func(r *registry.Registry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	beforeHome := snapshotTree(t, os.Getenv("HOME"))
	beforeRoot := snapshotTree(t, root)
	for _, tt := range refused {
		var buf bytes.Buffer
		var stderr string
		stderr = captureStderr(t, func() {
			// runRepair's process-level exit is what the CLI returns; here we
			// call the dispatcher and check its code directly.
			buf.Reset()
			if code := runRepair(&buf, []string{tt.source}); code != 1 {
				t.Errorf("repair %s exit = %d, want 1; output:\n%s", tt.source, code, buf.String())
			}
		})
		lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "repair refused") || !strings.Contains(lines[0], tt.wantState) {
			t.Errorf("%s: stderr = %q, want exactly one line naming the %s state", tt.id, stderr, tt.wantState)
		}
	}
	if !maps.Equal(beforeHome, snapshotTree(t, os.Getenv("HOME"))) {
		t.Fatal("refused repairs changed the registry or journal")
	}
	if !maps.Equal(beforeRoot, snapshotTree(t, root)) {
		t.Fatal("refused repairs changed the fixture tree")
	}

	// State changed between plan and apply: the plan offers recreate-link,
	// then the external copy disappears, and the fresh preflight refuses.
	raceSrc := filepath.Join(root, "race")
	raceExt := filepath.Join(root, "TestDisk", "extmover", "race")
	writeTestFile(t, raceExt, "soon gone")
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	race := &registry.Entry{ID: "E-race", Source: raceSrc, ExternalPath: raceExt, DiskUUID: "V-1", DiskName: "TestDisk"}
	reg.Entries = append(reg.Entries, race)
	writeRegistryFixture(t, reg.Entries)

	var plan bytes.Buffer
	if code := runRepair(&plan, []string{"--plan", "--json", raceSrc}); code != 0 {
		t.Fatalf("plan exit = %d; output:\n%s", code, plan.String())
	}
	var p repairPlanPayload
	if err := json.Unmarshal(plan.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 || p.Entries[0].State != status.RepairLinkBroken {
		t.Fatalf("planned state = %+v, want link-broken", p.Entries)
	}
	if p.Entries[0].Actions[0].Action != status.ActionRecreateLink || !p.Entries[0].Actions[0].Available {
		t.Fatalf("plan must offer recreate-link: %+v", p.Entries[0].Actions)
	}

	if err := os.Remove(raceExt); err != nil {
		t.Fatal(err)
	}
	var stderr string
	stderr = captureStderr(t, func() {
		var buf bytes.Buffer
		if code := runRepair(&buf, []string{raceSrc}); code != 1 {
			t.Errorf("stale repair exit = %d, want 1; output:\n%s", code, buf.String())
		}
	})
	if !strings.Contains(stderr, "ambiguous") {
		t.Fatalf("the fresh preflight must refuse the stale plan naming ambiguous, got %q", stderr)
	}
	reg, err = registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := reg.FindBySource(raceSrc).ExternalPath; got != raceExt {
		t.Fatalf("refused stale repair mutated the entry: %q", got)
	}
}

// TestRepairPlanOfflineAfterMountDirRemoval is acceptance criterion 6:
// removing the external-drive fixture's mount directory (the fixture model
// of detaching) turns affected entries offline, with no mutation offered.
func TestRepairPlanOfflineAfterMountDirRemoval(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	mount := filepath.Join(root, "TestDisk")
	ext := filepath.Join(mount, "extmover", "item")
	writeTestFile(t, ext, "data")
	src := filepath.Join(root, "item")
	if err := os.Symlink(ext, src); err != nil {
		t.Fatal(err)
	}
	writeRegistryFixture(t, []*registry.Entry{
		{ID: "E-1", Source: src, ExternalPath: ext, DiskUUID: "V-1", DiskName: "TestDisk"},
	})
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: mount}})

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("plan exit = %d", code)
	}
	var p repairPlanPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Entries[0].State != status.RepairHealthy {
		t.Fatalf("state before removal = %q, want healthy", p.Entries[0].State)
	}

	// Detach in the fixture model: the mount directory is gone and the
	// volume list no longer reports the disk.
	if err := os.RemoveAll(mount); err != nil {
		t.Fatal(err)
	}
	pinVolumes(t, nil)

	buf.Reset()
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("plan after removal exit = %d", code)
	}
	p = repairPlanPayload{}
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Entries[0].State != status.RepairOffline {
		t.Fatalf("state after removal = %q, want offline", p.Entries[0].State)
	}
	if p.Entries[0].Status != status.StatusOffline {
		t.Fatalf("underlying status = %q, want offline", p.Entries[0].Status)
	}
	got := []string{}
	for _, a := range p.Entries[0].Actions {
		got = append(got, a.Action)
	}
	if !reflectActions(got, []string{status.ActionReveal, status.ActionForgetEntry}) {
		t.Fatalf("offline actions after removal = %v, want only reveal (+unavailable forget-entry)", got)
	}
}

// TestRepairPlanFilteringAndEmpty covers `repair --plan <source>`, unknown
// sources, the empty registry, and the human output shape.
func TestRepairPlanFilteringAndEmpty(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root, vols := repairPlanFixture(t)
	pinVolumes(t, vols)

	var buf bytes.Buffer
	if code := runRepair(&buf, []string{"--plan", "--json", filepath.Join(root, "healthy")}); code != 0 {
		t.Fatalf("filtered plan exit = %d; output:\n%s", code, buf.String())
	}
	var p repairPlanPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 || p.Entries[0].ID != "E-healthy" {
		t.Fatalf("filtered plan = %+v, want only E-healthy", p.Entries)
	}

	buf.Reset()
	var stderr string
	stderr = captureStderr(t, func() {
		if code := runRepair(&buf, []string{"--plan", filepath.Join(root, "untracked")}); code != 1 {
			t.Errorf("untracked source exit = %d, want 1", code)
		}
	})
	if !strings.Contains(stderr, "no registry entry for") {
		t.Fatalf("untracked source stderr = %q", stderr)
	}

	// The empty registry plans to nothing and still exits 0.
	inTempHome(t)
	writeRegistryFixture(t, nil)
	buf.Reset()
	if code := runRepair(&buf, []string{"--plan", "--json"}); code != 0 {
		t.Fatalf("empty registry plan exit = %d", code)
	}
	p = repairPlanPayload{}
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Entries == nil || len(p.Entries) != 0 {
		t.Fatalf("empty registry entries = %s, want []", buf.String())
	}
	buf.Reset()
	if code := runRepair(&buf, []string{"--plan"}); code != 0 {
		t.Fatalf("empty registry text plan exit = %d", code)
	}
	if !strings.Contains(buf.String(), "no tracked entries") {
		t.Fatalf("empty registry text output = %q", buf.String())
	}

	// Human output: one block per entry with states, actions, the last
	// journal event, and the unavailable forget-entry.
	inTempHome(t)
	root, vols = repairPlanFixture(t)
	pinVolumes(t, vols)
	if err := journal.Append(journal.Record{Event: journal.Move, EntryID: "E-healthy",
		Source:       filepath.Join(root, "healthy"),
		ExternalPath: "/Volumes/TestDisk/extmover/healthy"}); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if code := runRepair(&buf, []string{"--plan"}); code != 0 {
		t.Fatalf("text plan exit = %d", code)
	}
	out := buf.String()
	for _, want := range []string{
		"Repair plan (read-only, nothing written)",
		"healthy  " + filepath.Join(root, "healthy"),
		"recreate-link: " + filepath.Join(root, "linkbroken"),
		"restore-source:",
		"12B to copy back",
		"forget-entry: unavailable",
		"last event:",
		"move -> /Volumes/TestDisk/extmover/healthy",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("human plan output missing %q; got:\n%s", want, out)
		}
	}
}

// TestUsageListsRepairPlan pins the usage line, mirroring the other
// commands' usage tests.
func TestUsageListsRepairPlan(t *testing.T) {
	if !strings.Contains(usageText, "extmover repair [--plan] [<source>] [--json]") {
		t.Fatalf("usage does not list repair --plan:\n%s", usageText)
	}
}

func reflectActions(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func reflectPaths(got, want []string) bool {
	return reflectActions(got, want)
}

func TestRepairPlanShowsPendingMoveWithoutRegistry(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	pinVolumes(t, nil)
	root := t.TempDir()
	src := filepath.Join(root, "unregistered-source")
	dst := filepath.Join(root, "volume", "copy")
	original := filepath.Join(src+".pre-symlink-backup", "original")
	stage := filepath.Join(filepath.Dir(dst), ".extmover-copy-fixture", "copy")
	dir := filepath.Join(registry.Dir(), "pending-moves")
	const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := mover.PendingMove{Version: 1, ID: id, Source: src, Original: original,
		ExternalPath: dst, StagedPath: stage, DiskUUID: "fixture-uuid"}
	record, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(dir, id+".json")
	if err := os.WriteFile(recordPath, record, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, original, "preserved")
	writeTestFile(t, dst, "preserved")

	// Inventory must surface an intent even when there is no registry row,
	// without creating one or changing the output schema for clean entries.
	var list bytes.Buffer
	if code := runList(&list, []string{"--json"}); code != 0 {
		t.Fatalf("list exit %d: %s", code, &list)
	}
	var inventory listPayload
	if err := json.Unmarshal(list.Bytes(), &inventory); err != nil || len(inventory.Entries) != 0 ||
		len(inventory.Pending) != 1 || inventory.Pending[0].State != status.RecoveryOriginalRetained ||
		len(inventory.Warnings) != 1 {
		t.Fatalf("pending move not exposed by list: %s (%v)", &list, err)
	}

	var prior string
	for i := 0; i < 2; i++ {
		var buf bytes.Buffer
		if code := runRepair(&buf, []string{"--plan", src, "--json"}); code != 0 {
			t.Fatalf("exit %d: %s", code, &buf)
		}
		var payload repairPlanPayload
		if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Entries) != 0 || len(payload.PendingMoves) != 1 || len(payload.PendingMoveWarnings) != 1 ||
			payload.PendingMoves[0].PendingMove != p || payload.PendingMoves[0].OriginalState != "present_unverified" ||
			payload.PendingMoves[0].DestinationState != "not_checked" {
			t.Fatalf("pending move lost or overclaimed: %s", &buf)
		}
		if i != 0 && buf.String() != prior {
			t.Fatalf("unchanged state produced a different plan: %s", &buf)
		}
		prior = buf.String()
		b, err := os.ReadFile(recordPath)
		if err != nil || !bytes.Equal(b, record) {
			t.Fatalf("intent changed: %q %v", b, err)
		}
		for _, path := range []string{original, dst} {
			b, err := os.ReadFile(path)
			if err != nil || string(b) != "preserved" {
				t.Fatalf("copy changed: %s %q %v", path, b, err)
			}
		}
		if _, err := os.Stat(registry.Path()); !os.IsNotExist(err) {
			t.Fatalf("unexpected registry write: %v", err)
		}
	}
	var text bytes.Buffer
	if code := runRepair(&text, []string{"--plan"}); code != 0 || !strings.Contains(text.String(), original) ||
		!strings.Contains(text.String(), "fixture-uuid") || !strings.Contains(text.String(), "inspect only") {
		t.Fatalf("pending move missing from text: %d %s", code, &text)
	}

	// Registry corruption must not hide independent recovery records; keep
	// the non-zero exit so automation does not mistake this for full health.
	if err := os.WriteFile(registry.Path(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var corrupt bytes.Buffer
	captureStderr(t, func() {
		if code := runRepair(&corrupt, []string{"--plan", "--json"}); code != 1 {
			t.Errorf("corrupt registry returned %d", code)
		}
	})
	var payload repairPlanPayload
	if err := json.Unmarshal(corrupt.Bytes(), &payload); err != nil ||
		len(payload.PendingMoves) != 1 || payload.PendingMoves[0].Original != original {
		t.Fatalf("pending path lost on corrupt registry: %s (%v)", &corrupt, err)
	}
}

func TestRegisteredRecoveryIsVisibleWithoutChangingLinkHealth(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "external")
	original := filepath.Join(src+mover.MoveBackupSuffix, "original")
	writeTestFile(t, dst, "fixture")
	if err := os.Symlink(dst, src); err != nil {
		t.Fatal(err)
	}
	writeRegistryFixture(t, []*registry.Entry{{ID: "healthy-link", Source: src, ExternalPath: dst}})
	pinVolumes(t, nil)
	shown := "Recovery needed: original retained"
	for _, pending := range []bool{false, true} {
		if pending {
			writeTestFile(t, original, "fixture")
		}
		var statusText, statusJSON, planText, planJSON, list, doctor bytes.Buffer
		runList(&list, nil)
		// doctor keeps its historical link-health exit code; the text
		// distinguishes recovery without breaking existing automation.
		if runStatus(&statusText, nil) != 0 || runStatus(&statusJSON, []string{"--json"}) != 0 ||
			runRepair(&planText, []string{"--plan"}) != 0 ||
			runRepair(&planJSON, []string{"--plan", "--json"}) != 0 || runDoctor(&doctor, nil) != 0 {
			t.Fatal("unexpected CLI exit")
		}
		for name, out := range map[string]string{"list": list.String(), "doctor": doctor.String(), "status": statusText.String(), "repair": planText.String()} {
			if strings.Contains(out, shown) != pending {
				t.Errorf("%s recovery label pending=%v: %s", name, pending, out)
			}
		}
		var listJSON bytes.Buffer
		if runList(&listJSON, []string{"--json"}) != 0 {
			t.Fatal("list --json failed")
		}
		var inventory listPayload
		if err := json.Unmarshal(listJSON.Bytes(), &inventory); err != nil || len(inventory.Entries) != 1 ||
			(inventory.Entries[0].MoveRecovery != nil) != pending {
			t.Fatalf("bad inventory: %s (%v)", &listJSON, err)
		}
		var stat statusPayload
		var plan repairPlanPayload
		if err := json.Unmarshal(statusJSON.Bytes(), &stat); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(planJSON.Bytes(), &plan); err != nil {
			t.Fatal(err)
		}
		if len(stat.Entries) != 1 || stat.Entries[0].Status != status.StatusOK || stat.Summary.OK != 1 ||
			len(plan.Entries) != 1 || plan.Entries[0].Status != status.StatusOK || plan.Entries[0].State != status.RepairHealthy {
			t.Fatalf("changed link-health contract: %s / %s", &statusJSON, &planJSON)
		}
		for _, recovery := range []*status.MoveRecovery{stat.Entries[0].MoveRecovery, plan.Entries[0].MoveRecovery} {
			if (recovery != nil) != pending || recovery != nil && recovery.OriginalPath != original {
				t.Fatalf("bad recovery field pending=%v: %+v", pending, recovery)
			}
		}
		if pending && (!strings.Contains(planText.String(), original) || !strings.Contains(planText.String(), dst)) {
			t.Fatalf("missing copy paths: %s", &planText)
		}
	}
}
