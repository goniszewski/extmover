package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/registry"
	"extmover/internal/status"
)

func TestParseMoveArgsAcceptsToBeforeOrAfterSource(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "before", args: []string{"--to", "mac_mini_ext", "/tmp/source"}},
		{name: "after", args: []string{"/tmp/source", "--to", "mac_mini_ext"}},
		{name: "equals before", args: []string{"--to=mac_mini_ext", "/tmp/source"}},
		{name: "equals after", args: []string{"/tmp/source", "--to=mac_mini_ext"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mf, err := parseMoveArgs(tt.args)
			if err != nil {
				t.Fatalf("parseMoveArgs() error = %v", err)
			}
			if mf.source != "/tmp/source" || mf.toDisk != "mac_mini_ext" {
				t.Fatalf("parseMoveArgs() = (%q, %q), want (%q, %q)", mf.source, mf.toDisk, "/tmp/source", "mac_mini_ext")
			}
			if mf.dryRun || mf.asJSON {
				t.Fatalf("dry-run/json must default to false, got %v/%v", mf.dryRun, mf.asJSON)
			}
		})
	}
}

func TestParseMoveArgsRejectsInvalidInput(t *testing.T) {
	tests := [][]string{
		{},
		{"--to"},
		{"--unknown", "/tmp/source"},
		{"/tmp/one", "/tmp/two"},
		{"/tmp/source", "--to", "one", "--to=two"},
		{"/tmp/source", "--dry-run", "--dry-run"},
	}
	for _, args := range tests {
		if _, err := parseMoveArgs(args); err == nil {
			t.Fatalf("parseMoveArgs(%q) returned no error", args)
		}
	}
}

func TestParseMoveArgsDryRunAndJSON(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "both before", args: []string{"--dry-run", "--json", "/tmp/source"}},
		{name: "both after", args: []string{"/tmp/source", "--json", "--dry-run"}},
		{name: "equals forms", args: []string{"/tmp/source", "--dry-run=true", "--json=true"}},
		{name: "single dash", args: []string{"-dry-run", "-json", "/tmp/source"}},
		{name: "mixed with to", args: []string{"--to", "D", "--dry-run", "/tmp/source", "--json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mf, err := parseMoveArgs(tt.args)
			if err != nil {
				t.Fatalf("parseMoveArgs(%q) error = %v", tt.args, err)
			}
			if !mf.dryRun || !mf.asJSON {
				t.Fatalf("dry-run/json = %v/%v, want true/true", mf.dryRun, mf.asJSON)
			}
			if mf.source != "/tmp/source" {
				t.Fatalf("source = %q", mf.source)
			}
		})
	}
}

var updateGolden = flag.Bool("update", false, "rewrite golden fixture files")

var fixedNow = time.Date(2026, 9, 11, 8, 30, 0, 0, time.UTC)

func pinClock(t *testing.T) {
	t.Helper()
	orig := contract.Now
	contract.Now = func() time.Time { return fixedNow }
	t.Cleanup(func() { contract.Now = orig })
}

func pinVolumes(t *testing.T, vols []disks.Volume) {
	t.Helper()
	orig := listExternal
	listExternal = func() ([]disks.Volume, error) { return vols, nil }
	t.Cleanup(func() { listExternal = orig })
}

func pinInternal(t *testing.T, vol disks.Volume) {
	t.Helper()
	orig := internalVolume
	internalVolume = func() disks.Volume { return vol }
	t.Cleanup(func() { internalVolume = orig })
}

// fixtureInternalVolume is the pinned internal-storage read: the root
// volume, never a move target.
func fixtureInternalVolume() disks.Volume {
	return disks.Volume{
		UUID:       "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
		Name:       "Macintosh HD",
		MountPoint: "/",
		FreeBytes:  250000000000,
		TotalBytes: 500000000000,
	}
}

func inTempHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

// writeRegistryFixture writes a registry with the given entries into the
// temp HOME the way extmover itself would have persisted it.
func writeRegistryFixture(t *testing.T, entries []*registry.Entry) {
	t.Helper()
	dir := registry.Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(&registry.Registry{Version: 1, Entries: entries}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry.Path(), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixtureEntries() []*registry.Entry {
	movedAt := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	return []*registry.Entry{
		{
			ID:           "01K5ZQ00000000000000000001",
			Source:       "/Users/demo/Projects/BigLib",
			ExternalPath: "/Volumes/mac_mini_ext/extmover/BigLib",
			DiskUUID:     "FD417272-B91F-4A56-9AA8-39F5BB8CC871",
			DiskName:     "mac_mini_ext",
			SizeBytes:    1073741824,
			MovedAt:      movedAt,
		},
		{
			ID:           "01K5ZQ00000000000000000002",
			Source:       "/Users/demo/Movies/cut.mp4",
			ExternalPath: "/Volumes/Backup/extmover/cut.mp4",
			DiskUUID:     "11111111-2222-3333-4444-555555555555",
			DiskName:     "Backup",
			SizeBytes:    524288000,
			MovedAt:      movedAt,
			Imported:     true,
			Notes:        "imported by scan",
		},
	}
}

func fixtureVolumes() []disks.Volume {
	return []disks.Volume{
		{
			UUID:       "FD417272-B91F-4A56-9AA8-39F5BB8CC871",
			Name:       "mac_mini_ext",
			MountPoint: "/Volumes/mac_mini_ext",
			FreeBytes:  123456789012,
			TotalBytes: 2000398934016,
		},
		{
			UUID:       "11111111-2222-3333-4444-555555555555",
			Name:       "Backup",
			MountPoint: "/Volumes/Backup",
			FreeBytes:  4096,
			TotalBytes: 8192,
		},
	}
}

func compareGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *updateGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	if string(want) != string(got) {
		t.Fatalf("output differs from golden %s\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestListJSONEnvelopeMatchesGolden(t *testing.T) {
	pinClock(t)
	pinVolumes(t, fixtureVolumes())
	inTempHome(t)
	writeRegistryFixture(t, fixtureEntries())

	var buf bytes.Buffer
	runList(&buf, []string{"--json"})
	compareGolden(t, "list_v1.json", buf.Bytes())
}

func TestDisksJSONEnvelopeMatchesGolden(t *testing.T) {
	pinClock(t)
	pinVolumes(t, fixtureVolumes())
	pinInternal(t, fixtureInternalVolume())

	var buf bytes.Buffer
	runDisks(&buf, []string{"--json"})
	compareGolden(t, "disks_v1.json", buf.Bytes())
}

func TestDisksJSONCarriesInternalStorage(t *testing.T) {
	pinClock(t)
	pinVolumes(t, fixtureVolumes())
	pinInternal(t, fixtureInternalVolume())

	var buf bytes.Buffer
	runDisks(&buf, []string{"--json"})

	var envelope struct {
		V        int             `json:"v"`
		Cmd      string          `json:"cmd"`
		Disks    []disks.Volume  `json:"disks"`
		Internal *disks.Volume   `json:"internal"`
	}
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("disks output is not an envelope: %v", err)
	}
	if envelope.V != 1 || envelope.Cmd != "disks" {
		t.Fatalf("envelope = v%d cmd %q, want v1 disks", envelope.V, envelope.Cmd)
	}
	if len(envelope.Disks) != len(fixtureVolumes()) {
		t.Fatalf("external disks = %d, want %d", len(envelope.Disks), len(fixtureVolumes()))
	}
	got := envelope.Internal
	if got == nil {
		t.Fatal("internal storage missing from the disks envelope")
	}
	want := fixtureInternalVolume()
	if *got != want {
		t.Fatalf("internal = %+v, want %+v", *got, want)
	}
	// The internal volume must never leak into the move-target list.
	for _, v := range envelope.Disks {
		if v.MountPoint == "/" {
			t.Fatalf("internal volume leaked into external disks: %+v", v)
		}
	}
}

// TestListJSONEntriesUnchangedInsideEnvelope pins the migration rule: the
// bytes of each registry entry inside the new envelope are token-for-token
// what `list --json` printed before the envelope existed.
func TestListJSONEntriesUnchangedInsideEnvelope(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	entries := fixtureEntries()
	writeRegistryFixture(t, entries)

	var buf bytes.Buffer
	runList(&buf, []string{"--json"})

	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatalf("envelope is not valid JSON: %v", err)
	}

	// What the pre-envelope command printed for the same entries.
	legacy, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if compact(t, members["entries"]) != compact(t, legacy) {
		t.Fatalf("entries changed inside the envelope\n new: %s\n old: %s", members["entries"], legacy)
	}
}

func compact(t *testing.T, b []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestListJSONEmptyRegistry(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	writeRegistryFixture(t, nil)

	var buf bytes.Buffer
	runList(&buf, []string{"--json"})
	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(members["entries"])); got != "[]" {
		t.Fatalf("empty registry must serialize as [], got %s", got)
	}
}

// TestVersionJSONDevelopmentDefaults covers an unstamped (`go build`) binary:
// the fallbacks must be truthful about being development builds.
func TestVersionJSONDevelopmentDefaults(t *testing.T) {
	pinClock(t)
	if cliVersion != "dev" || buildCommit != "unknown" {
		t.Fatalf("package defaults changed; dev fallback test needs updating (cliVersion=%q buildCommit=%q)", cliVersion, buildCommit)
	}
	var buf bytes.Buffer
	runVersion(&buf, []string{"--json"})

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "version" {
		t.Fatalf("cmd = %q, want version", cmd)
	}
	var p versionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.CLIVersion != "dev" {
		t.Errorf("cli_version = %q, want dev", p.CLIVersion)
	}
	if p.BuildCommit != "unknown" {
		t.Errorf("build_commit = %q, want unknown", p.BuildCommit)
	}
	if p.GoVersion != runtime.Version() {
		t.Errorf("go_version = %q, want %q", p.GoVersion, runtime.Version())
	}
	if p.Arch != runtime.GOARCH {
		t.Errorf("arch = %q, want %q", p.Arch, runtime.GOARCH)
	}
}

// TestVersionJSONStampedBuild simulates what the Makefile's -ldflags does:
// -X main.cliVersion=... -X main.buildCommit=... writes exactly these vars.
func TestVersionJSONStampedBuild(t *testing.T) {
	pinClock(t)
	origVersion, origCommit := cliVersion, buildCommit
	cliVersion, buildCommit = "v1.2.3-rc1", "e69dd57"
	t.Cleanup(func() { cliVersion, buildCommit = origVersion, origCommit })

	var buf bytes.Buffer
	runVersion(&buf, []string{"--json"})

	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"v":            "1",
		"cmd":          `"version"`,
		"cli_version":  `"v1.2.3-rc1"`,
		"build_commit": `"e69dd57"`,
	} {
		if got := strings.TrimSpace(string(members[field])); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
	if _, ok := members["go_version"]; !ok {
		t.Error("go_version missing from version envelope")
	}
	if _, ok := members["arch"]; !ok {
		t.Error("arch missing from version envelope")
	}
}

func TestVersionHumanOutput(t *testing.T) {
	var buf bytes.Buffer
	runVersion(&buf, nil)
	out := buf.String()
	for _, want := range []string{
		"extmover dev (contract v1)",
		"commit: unknown",
		"go:     " + runtime.Version(),
		"arch:   " + runtime.GOARCH,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("human version output missing %q; got:\n%s", want, out)
		}
	}
}

func TestHumanTableOutputUnchanged(t *testing.T) {
	pinClock(t)
	pinVolumes(t, fixtureVolumes())
	inTempHome(t)
	writeRegistryFixture(t, fixtureEntries())

	var list bytes.Buffer
	runList(&list, nil)
	if got := list.String(); !strings.HasPrefix(got, "SOURCE") || !strings.Contains(got, "STATUS") ||
		!strings.Contains(got, "/Users/demo/Projects/BigLib") || !strings.Contains(got, "BROKEN") ||
		strings.Count(got, "\n") != 3 {
		t.Fatalf("human list output changed:\n%q", got)
	}

	var disksBuf bytes.Buffer
	runDisks(&disksBuf, nil)
	if got := disksBuf.String(); !strings.HasPrefix(got, "NAME") || !strings.Contains(got, "TOTAL") ||
		!strings.Contains(got, "/Volumes/mac_mini_ext") ||
		strings.Count(got, "\n") != 3 {
		t.Fatalf("human disks output changed:\n%q", got)
	}
}

// TestConsumerFixtureRejectsPreEnvelopeOutput is the in-process form of the
// worktree negative control: output shaped like the pre-contract commands
// (a bare array, no envelope) must be rejected by the reference consumer.
func TestConsumerFixtureRejectsPreEnvelopeOutput(t *testing.T) {
	legacy, err := json.Marshal(fixtureEntries())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := contract.DecodeEnvelope(legacy); err == nil {
		t.Fatal("pre-envelope bare array must be rejected by the consumer fixture")
	}
}

func TestEnvelopeGeneratedAtIsRFC3339UTC(t *testing.T) {
	var buf bytes.Buffer
	runVersion(&buf, []string{"--json"})
	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	var ts time.Time
	if err := json.Unmarshal(members["generated_at"], &ts); err != nil {
		t.Fatalf("generated_at is not RFC3339: %v", err)
	}
	if _, offset := ts.Zone(); offset != 0 {
		t.Fatalf("generated_at must be UTC, got offset %d", offset)
	}
}

func TestEnvelopeContainsOnlyContractFields(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	writeRegistryFixture(t, fixtureEntries())

	var buf bytes.Buffer
	runList(&buf, []string{"--json"})
	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd", "entries", "generated_at", "v"}
	if got := sortedKeys(members); !reflect.DeepEqual(got, want) {
		t.Fatalf("list envelope fields = %v, want %v", got, want)
	}
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// encoding/json sorts map keys; keep the same guarantee here.
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// ---- status ----

func TestStatusJSONEnvelopeShape(t *testing.T) {
	pinClock(t)
	pinVolumes(t, fixtureVolumes())
	inTempHome(t)
	writeRegistryFixture(t, fixtureEntries())

	var buf bytes.Buffer
	if code := runStatus(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("runStatus exit = %d", code)
	}

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "status" {
		t.Fatalf("cmd = %q, want status", cmd)
	}
	var p statusPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(p.Entries))
	}

	// Fixture state: both disks are mounted and neither the recorded source
	// nor the external path exists, so both sides are verifiably broken.
	if p.Entries[0].Status != status.StatusBrokenBoth || p.Entries[1].Status != status.StatusBrokenBoth {
		t.Fatalf("statuses = %q/%q, want broken_both/broken_both", p.Entries[0].Status, p.Entries[1].Status)
	}
	if p.Entries[0].ID != "01K5ZQ00000000000000000001" || p.Entries[0].SourceKind != "missing" {
		t.Fatalf("entry read model = %+v", p.Entries[0])
	}
	if p.Entries[0].CheckedAt != fixedNow {
		t.Fatalf("checked_at = %v, want pinned %v", p.Entries[0].CheckedAt, fixedNow)
	}
	wantSummary := status.Summary{Total: 2, BrokenBoth: 2}
	if p.Summary != wantSummary {
		t.Fatalf("summary = %+v, want %+v", p.Summary, wantSummary)
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd", "entries", "generated_at", "summary", "v"}
	if got := sortedKeys(members); !reflect.DeepEqual(got, want) {
		t.Fatalf("status envelope fields = %v, want %v", got, want)
	}
}

// TestStatusJSONLiveStates runs status against real fixture filesystems so
// each of the five statuses is produced through the actual command, and the
// safe-action flags and mount state travel in the envelope.
func TestStatusJSONLiveStates(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "TestDisk")

	buildEntry := func(name string, e *registry.Entry) {
		t.Helper()
		e.ID = "id-" + name
		e.DiskUUID = "V-1"
		e.DiskName = "TestDisk"
		e.ExternalPath = filepath.Join(volMount, "extmover", name)
		e.Source = filepath.Join(root, name)
	}

	extOK := &registry.Entry{}
	buildEntry("ok", extOK)
	if err := os.MkdirAll(filepath.Dir(extOK.ExternalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extOK.ExternalPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extOK.ExternalPath, extOK.Source); err != nil {
		t.Fatal(err)
	}

	offline := &registry.Entry{}
	buildEntry("off", offline)
	offline.DiskUUID = "V-OFFLINE" // never mounted
	if err := os.Symlink(offline.ExternalPath, offline.Source); err != nil {
		t.Fatal(err)
	}

	brokenExt := &registry.Entry{}
	buildEntry("bext", brokenExt)
	if err := os.Symlink(brokenExt.ExternalPath, brokenExt.Source); err != nil {
		t.Fatal(err)
	}

	brokenSym := &registry.Entry{}
	buildEntry("bsym", brokenSym)
	if err := os.WriteFile(brokenSym.ExternalPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brokenSym.Source, []byte("real file"), 0o644); err != nil {
		t.Fatal(err)
	}

	brokenBoth := &registry.Entry{}
	buildEntry("both", brokenBoth)

	writeRegistryFixture(t, []*registry.Entry{extOK, offline, brokenExt, brokenSym, brokenBoth})
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runStatus(&buf, []string{"--json"}); code != 0 {
		t.Fatalf("runStatus exit = %d", code)
	}
	var p statusPayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}

	bySource := map[string]status.Entry{}
	for _, e := range p.Entries {
		bySource[e.Source] = e
	}
	wantStatus := map[string]status.Status{
		extOK.Source:      status.StatusOK,
		offline.Source:    status.StatusOffline,
		brokenExt.Source:  status.StatusBrokenExterna,
		brokenSym.Source:  status.StatusBrokenSymlink,
		brokenBoth.Source: status.StatusBrokenBoth,
	}
	for src, want := range wantStatus {
		got, ok := bySource[src]
		if !ok {
			t.Fatalf("entry for %s missing from output", src)
		}
		if got.Status != want {
			t.Errorf("%s: status = %q, want %q (warnings %v)", filepath.Base(src), got.Status, want, got.Warnings)
		}
	}
	if got := bySource[offline.Source]; got.Status != status.StatusOffline {
		t.Fatalf("offline must never be presented as broken; got %q", got.Status)
	} else {
		if got.DiskMounted {
			t.Error("offline entry must report disk_mounted=false")
		}
		if len(got.Warnings) == 0 {
			t.Error("offline entry must warn that the external copy is unverified")
		}
	}
	if got := bySource[extOK.Source]; !got.RepairSafe || !got.RestoreSafe || got.DiskMountPoint != volMount {
		t.Errorf("ok entry flags/mount = %v/%v/%q", got.RepairSafe, got.RestoreSafe, got.DiskMountPoint)
	}
	if got := bySource[offline.Source]; got.RepairSafe || got.RestoreSafe {
		t.Errorf("offline entry must not offer safe actions: %+v", got)
	}
	if got := bySource[brokenExt.Source]; !got.RepairSafe || got.RestoreSafe {
		t.Errorf("broken_external: repair_safe=%v restore_safe=%v, want true/false", got.RepairSafe, got.RestoreSafe)
	}
	wantSummary := status.Summary{Total: 5, OK: 1, Offline: 1, BrokenSymlink: 1, BrokenExternal: 1, BrokenBoth: 1}
	if p.Summary != wantSummary {
		t.Fatalf("summary = %+v, want %+v", p.Summary, wantSummary)
	}
}

func TestStatusHumanOutput(t *testing.T) {
	pinVolumes(t, fixtureVolumes())
	inTempHome(t)
	writeRegistryFixture(t, fixtureEntries())

	var buf bytes.Buffer
	if code := runStatus(&buf, nil); code != 0 {
		t.Fatalf("runStatus exit = %d", code)
	}
	out := buf.String()
	// Text mode prints the shared labels (BROKEN for broken_both), the
	// same words list and doctor print — not the raw classifier strings
	// (fresh-review finding F21).
	if !strings.HasPrefix(out, "STATUS") || !strings.Contains(out, "BROKEN") ||
		strings.Contains(out, "broken_both") ||
		!strings.Contains(out, "/Users/demo/Projects/BigLib") {
		t.Fatalf("human status output changed:\n%q", out)
	}
}

// ---- move --dry-run ----

// moveFixture builds a source tree (19 logical bytes: 11 + 6 + 2 in 3
// files, 2 dirs, 1 symlink) and a fake volume mount point under root.
func moveFixture(t *testing.T, root string) (src, volMount, dst string) {
	t.Helper()
	src = filepath.Join(root, "source", "item")
	volMount = filepath.Join(root, "TestDisk")
	dst = filepath.Join(volMount, "extmover", "item")

	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(src, "doc.txt"), "hello world")
	writeFile(filepath.Join(src, "sub", "nested.txt"), "nested")
	writeFile(filepath.Join(src, "run.sh"), "x\n")
	if err := os.Symlink("doc.txt", filepath.Join(src, "alias")); err != nil {
		t.Fatal(err)
	}
	return src, volMount, dst
}

// snapshotTree hashes every node under root (symlinks by target text) so a
// test can prove a command performed zero filesystem side effects.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			snap[path] = "error:" + err.Error()
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snap[path] = "link:" + target
			return nil
		}
		if d.IsDir() {
			snap[path] = "dir"
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		snap[path] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snap
}

func TestMoveDryRunJSONValidPlan(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	before := map[string]map[string]string{
		"root": snapshotTree(t, root),
		"home": snapshotTree(t, os.Getenv("HOME")),
	}

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--dry-run", "--json"}); code != 0 {
		t.Fatalf("dry-run exit = %d, output:\n%s", code, buf.String())
	}

	cmd, payload, err := contract.DecodeEnvelope(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "move" {
		t.Fatalf("cmd = %q, want move", cmd)
	}
	var p movePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	if !p.DryRun || !p.Admissible {
		t.Fatalf("dry_run/admissible = %v/%v, want true/true", p.DryRun, p.Admissible)
	}
	if p.Source != src || p.Destination != dst {
		t.Fatalf("source/destination = %q/%q, want %q/%q", p.Source, p.Destination, src, dst)
	}
	if p.Disk == nil || p.Disk.UUID != "V-1" {
		t.Fatalf("disk = %+v, want the selected volume", p.Disk)
	}
	if p.Plan == nil || p.Plan.LogicalBytes != 19 || p.Plan.FileCount != 3 || p.Plan.DirCount != 2 || p.Plan.SymlinkCount != 1 {
		t.Fatalf("plan totals = %+v", p.Plan)
	}
	if len(p.Plan.Checks) != 8 {
		t.Fatalf("checks = %d, want 8", len(p.Plan.Checks))
	}
	names := map[string]bool{}
	for _, c := range p.Plan.Checks {
		names[c.Name] = true
		if !c.OK {
			t.Errorf("check %s failed: %s", c.Name, c.Detail)
		}
	}
	if !names["source_no_special_files"] {
		t.Error("plan checks missing source_no_special_files")
	}

	for label, beforeSnap := range before {
		root2 := root
		if label == "home" {
			root2 = os.Getenv("HOME")
		}
		if !maps.Equal(beforeSnap, snapshotTree(t, root2)) {
			t.Errorf("%s tree changed during dry run", label)
		}
	}
}

func TestMoveDryRunNegativeCases(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(t *testing.T, root, src, volMount, dst string)
		wantFail string
	}{
		{
			name:     "destination collision",
			setup:    func(t *testing.T, root, src, volMount, dst string) { writeTestFile(t, dst, "occupied") },
			wantFail: "destination_free",
		},
		{
			name: "unreadable source subtree",
			setup: func(t *testing.T, root, src, volMount, dst string) {
				sealed := filepath.Join(src, "sub")
				if err := os.Chmod(sealed, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(sealed, 0o755) })
			},
			wantFail: "source_readable",
		},
		{
			name: "source already a symlink",
			setup: func(t *testing.T, root, src, volMount, dst string) {
				if err := os.RemoveAll(src); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(root, "elsewhere"), src); err != nil {
					t.Fatal(err)
				}
			},
			wantFail: "source_not_symlink",
		},
		{
			name: "missing source",
			setup: func(t *testing.T, root, src, volMount, dst string) {
				if err := os.RemoveAll(src); err != nil {
					t.Fatal(err)
				}
			},
			wantFail: "source_exists",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			pinClock(t)
			inTempHome(t)
			root := t.TempDir()
			src, volMount, dst := moveFixture(t, root)
			tt.setup(t, root, src, volMount, dst)
			pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

			before := map[string]map[string]string{
				"root": snapshotTree(t, root),
				"home": snapshotTree(t, os.Getenv("HOME")),
			}

			var buf bytes.Buffer
			if code := runMove(&buf, []string{src, "--to", "TestDisk", "--dry-run", "--json"}); code != 1 {
				t.Fatalf("dry-run exit = %d, want 1; output:\n%s", code, buf.String())
			}

			var p movePayload
			if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
				t.Fatalf("envelope: %v\n%s", err, buf.String())
			}
			if p.Admissible {
				t.Fatal("plan must be inadmissible")
			}
			if p.Plan == nil {
				t.Fatalf("plan missing from envelope: %s", buf.String())
			}
			found := false
			for _, c := range p.Plan.Checks {
				if c.Name == tt.wantFail && !c.OK {
					found = true
				}
			}
			if !found {
				t.Fatalf("check %q must fail; checks: %+v", tt.wantFail, p.Plan.Checks)
			}

			for label, beforeSnap := range before {
				root2 := root
				if label == "home" {
					root2 = os.Getenv("HOME")
				}
				if !maps.Equal(beforeSnap, snapshotTree(t, root2)) {
					t.Errorf("%s tree changed during dry run", label)
				}
			}
		})
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestMoveDryRunHumanOutput pins the human dry-run report.
func TestMoveDryRunHumanOutput(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	src, volMount, _ := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--dry-run"}); code != 0 {
		t.Fatalf("dry-run exit = %d; output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{"Move plan (dry run, nothing written)", "[ok  ] source_exists", "[ok  ] volume_capacity", "19B"} {
		if !strings.Contains(out, want) {
			t.Errorf("human dry-run output missing %q; got:\n%s", want, out)
		}
	}
}

// TestMoveActualJSONAndRegistry proves the actual move entry point runs the
// same engine (and therefore the same preflight) and records the logical
// byte total in the registry.
func TestMoveActualJSONAndRegistry(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}

	var p movePayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.DryRun || !p.Admissible || p.Error != "" {
		t.Fatalf("payload = %+v", p)
	}
	if p.Source != src || p.Destination != dst {
		t.Fatalf("source/destination = %q/%q", p.Source, p.Destination)
	}

	fi, err := os.Lstat(src)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("source must be a symlink after move: %v/%v", fi, err)
	}
	if target, err := os.Readlink(src); err != nil || target != dst {
		t.Fatalf("link target = %q (%v), want %q", target, err, dst)
	}

	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 1 || reg.Entries[0].Source != src || reg.Entries[0].SizeBytes != 19 {
		t.Fatalf("registry after move = %+v", reg.Entries)
	}
}

// TestMoveActualRefusedCollisionLeavesNoTrace is the negative control at the
// CLI level: a refused actual move must add no registry entry and leave the
// filesystem untouched.
func TestMoveActualRefusedCollisionLeavesNoTrace(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	writeTestFile(t, dst, "occupied")
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	before := snapshotTree(t, root)

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 1 {
		t.Fatalf("move exit = %d, want 1; output:\n%s", code, buf.String())
	}

	var p movePayload
	if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Admissible || p.Error == "" {
		t.Fatalf("payload = %+v", p)
	}
	if p.Plan == nil {
		t.Fatalf("refused move must carry the plan: %s", buf.String())
	}
	failed := false
	for _, c := range p.Plan.Checks {
		if c.Name == "destination_free" && !c.OK {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("destination_free must fail: %+v", p.Plan.Checks)
	}

	if !maps.Equal(before, snapshotTree(t, root)) {
		t.Fatal("refused move changed the filesystem")
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Fatalf("refused move registered entries: %+v", reg.Entries)
	}
}
