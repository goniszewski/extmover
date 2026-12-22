package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/registry"
)

func decodeVerifyEnvelope(t *testing.T, out []byte) verifyPayload {
	t.Helper()
	cmd, payload, err := contract.DecodeEnvelope(out)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v (%.200s)", err, out)
	}
	if cmd != "verify" {
		t.Fatalf("cmd = %q, want verify", cmd)
	}
	var p verifyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseVerifyArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    verifyFlags
		wantErr bool
	}{
		{
			name: "bare source",
			args: []string{"/tmp/source"},
			want: verifyFlags{source: "/tmp/source"},
		},
		{
			name: "flags before source",
			args: []string{"--json", "--baseline", "/tmp/source"},
			want: verifyFlags{source: "/tmp/source", asJSON: true, baseline: true},
		},
		{
			name: "flags after source",
			args: []string{"/tmp/source", "--json", "--baseline"},
			want: verifyFlags{source: "/tmp/source", asJSON: true, baseline: true},
		},
		{
			name: "equals and single dash forms",
			args: []string{"--json=true", "/tmp/source", "-baseline=true"},
			want: verifyFlags{source: "/tmp/source", asJSON: true, baseline: true},
		},
		{
			name:    "missing source",
			args:    []string{"--json"},
			wantErr: true,
		},
		{
			name:    "two sources",
			args:    []string{"/tmp/one", "/tmp/two"},
			wantErr: true,
		},
		{
			name:    "unknown flag",
			args:    []string{"/tmp/source", "--keep"},
			wantErr: true,
		},
		{
			name:    "flag specified twice",
			args:    []string{"--json", "/tmp/source", "--json"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vf, err := parseVerifyArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseVerifyArgs(%q) returned no error", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseVerifyArgs(%q) error = %v", tt.args, err)
			}
			if vf != tt.want {
				t.Fatalf("parseVerifyArgs(%q) = %+v, want %+v", tt.args, vf, tt.want)
			}
		})
	}
}

// runVerifyFixture moves a fresh tree through the real CLI move path, so
// every verify test starts from a genuinely persisted manifest.
func runVerifyFixture(t *testing.T) (src, dst string) {
	t.Helper()
	inTempHome(t)
	root := t.TempDir()
	src, volMount, dst := moveFixture(t, root)
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runMove(&buf, []string{src, "--to", "TestDisk", "--json"}); code != 0 {
		t.Fatalf("move exit = %d; output:\n%s", code, buf.String())
	}
	return src, dst
}

// TestVerifyCleanAfterMove covers the golden path end to end: a move
// persists a manifest, and verify afterwards reports every file matched.
func TestVerifyCleanAfterMove(t *testing.T) {
	pinClock(t)
	src, dst := runVerifyFixture(t)

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--json"}); code != 0 {
		t.Fatalf("verify exit = %d, want 0; output:\n%s", code, buf.String())
	}
	p := decodeVerifyEnvelope(t, buf.Bytes())
	if !p.OK || !p.Verifiable {
		t.Fatalf("ok/verifiable = %v/%v, want true/true", p.OK, p.Verifiable)
	}
	if p.Source != src || p.ExternalPath != dst {
		t.Fatalf("source/external_path = %q/%q, want %q/%q", p.Source, p.ExternalPath, src, dst)
	}
	if p.FilesMatched != 3 {
		t.Fatalf("files_matched = %d, want 3", p.FilesMatched)
	}
	if p.ManifestPath == "" || p.ManifestAt == nil {
		t.Fatalf("manifest metadata missing: %+v", p.VerifyResult)
	}
	if _, err := os.Stat(p.ManifestPath); err != nil {
		t.Fatalf("manifest file missing: %v", err)
	}

	buf.Reset()
	if code := runVerify(&buf, []string{src}); code != 0 {
		t.Fatalf("human verify exit = %d; output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{"OK: 3 files match the manifest", src, dst} {
		if !strings.Contains(out, want) {
			t.Errorf("human verify output missing %q; got:\n%s", want, out)
		}
	}
}

// TestVerifyDetectsModifiedDeletedAdded walks the three difference classes
// through the real command, checking the per-file naming and the exit code.
func TestVerifyDetectsModifiedDeletedAdded(t *testing.T) {
	pinClock(t)
	src, dst := runVerifyFixture(t)

	t.Run("modified file", func(t *testing.T) {
		// Write through the recorded external path — exactly how drift
		// behind the user's symlink happens.
		p := filepath.Join(dst, "doc.txt")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		data[0] ^= 0xFF
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}

		var buf bytes.Buffer
		if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
			t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
		}
		pay := decodeVerifyEnvelope(t, buf.Bytes())
		if pay.OK || !pay.Verifiable {
			t.Fatalf("ok/verifiable = %v/%v, want false/true", pay.OK, pay.Verifiable)
		}
		if len(pay.Changed) != 1 || pay.Changed[0].Path != "doc.txt" {
			t.Fatalf("changed = %+v, want doc.txt", pay.Changed)
		}

		buf.Reset()
		if code := runVerify(&buf, []string{src}); code != 1 {
			t.Fatalf("human verify exit = %d; output:\n%s", code, buf.String())
		}
		if out := buf.String(); !strings.Contains(out, "CHANGED doc.txt") || !strings.Contains(out, "content changed") {
			t.Fatalf("human output must name the changed file:\n%s", out)
		}

		// restore the original bytes
		if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("deleted file", func(t *testing.T) {
		if err := os.Remove(filepath.Join(dst, "sub", "nested.txt")); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
			t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
		}
		pay := decodeVerifyEnvelope(t, buf.Bytes())
		if len(pay.Missing) != 1 || pay.Missing[0] != filepath.Join("sub", "nested.txt") {
			t.Fatalf("missing = %+v", pay.Missing)
		}
		buf.Reset()
		if code := runVerify(&buf, []string{src}); code != 1 {
			t.Fatalf("human verify exit = %d; output:\n%s", code, buf.String())
		}
		if out := buf.String(); !strings.Contains(out, "MISSING sub/nested.txt") {
			t.Fatalf("human output must name the missing file:\n%s", out)
		}
		writeTestFile(t, filepath.Join(dst, "sub", "nested.txt"), "nested")
	})

	t.Run("added file", func(t *testing.T) {
		writeTestFile(t, filepath.Join(dst, "sneaked.txt"), "extra\n")
		var buf bytes.Buffer
		if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
			t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
		}
		pay := decodeVerifyEnvelope(t, buf.Bytes())
		if len(pay.Unexpected) != 1 || pay.Unexpected[0] != "sneaked.txt" {
			t.Fatalf("unexpected = %+v", pay.Unexpected)
		}
		buf.Reset()
		if code := runVerify(&buf, []string{src}); code != 1 {
			t.Fatalf("human verify exit = %d; output:\n%s", code, buf.String())
		}
		if out := buf.String(); !strings.Contains(out, "UNEXPECTED sneaked.txt") {
			t.Fatalf("human output must name the unexpected file:\n%s", out)
		}
		if err := os.Remove(filepath.Join(dst, "sneaked.txt")); err != nil {
			t.Fatal(err)
		}
	})

	// With every mutation reverted the copy must verify clean again.
	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--json"}); code != 0 {
		t.Fatalf("verify exit = %d, want 0 after reverting mutations; output:\n%s", code, buf.String())
	}
}

// TestVerifyNoManifestIsUnverifiableNeverAPass covers entries that predate
// manifests (imported or moved by an older build): verify must fail loudly
// and point at --baseline.
func TestVerifyNoManifestIsUnverifiableNeverAPass(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "TestDisk")
	ext := filepath.Join(volMount, "extmover", "item")
	src := filepath.Join(root, "item")
	writeTestFile(t, filepath.Join(ext, "doc.txt"), "hello world")
	if err := os.Symlink(ext, src); err != nil {
		t.Fatal(err)
	}
	writeRegistryFixture(t, []*registry.Entry{{
		ID:           "01K5ZQ00000000000000000009",
		Source:       src,
		ExternalPath: ext,
		DiskUUID:     "V-1",
		DiskName:     "TestDisk",
	}})
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
		t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
	}
	pay := decodeVerifyEnvelope(t, buf.Bytes())
	if pay.OK || pay.Verifiable {
		t.Fatalf("no-manifest must be ok=false verifiable=false: %+v", pay.VerifyResult)
	}
	if pay.Error == "" || !strings.Contains(pay.Error, "--baseline") {
		t.Fatalf("error must carry the baseline hint: %q", pay.Error)
	}

	buf.Reset()
	if code := runVerify(&buf, []string{src}); code != 1 {
		t.Fatalf("human verify exit = %d; output:\n%s", code, buf.String())
	}
	out := buf.String()
	for _, want := range []string{"UNVERIFIABLE", "--baseline"} {
		if !strings.Contains(out, want) {
			t.Errorf("human output missing %q; got:\n%s", want, out)
		}
	}
}

// TestVerifyBaselineWritesManifestThenDetectsDrift is the documented
// recovery path: baseline an old entry, then verify against it.
func TestVerifyBaselineWritesManifestThenDetectsDrift(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	root := t.TempDir()
	volMount := filepath.Join(root, "TestDisk")
	ext := filepath.Join(volMount, "extmover", "item")
	src := filepath.Join(root, "item")
	writeTestFile(t, filepath.Join(ext, "doc.txt"), "hello world")
	if err := os.Symlink(ext, src); err != nil {
		t.Fatal(err)
	}
	writeRegistryFixture(t, []*registry.Entry{{
		ID:           "01K5ZQ00000000000000000010",
		Source:       src,
		ExternalPath: ext,
		DiskUUID:     "V-1",
		DiskName:     "TestDisk",
	}})
	pinVolumes(t, []disks.Volume{{UUID: "V-1", Name: "TestDisk", MountPoint: volMount}})

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--baseline", "--json"}); code != 0 {
		t.Fatalf("baseline exit = %d, want 0; output:\n%s", code, buf.String())
	}
	pay := decodeVerifyEnvelope(t, buf.Bytes())
	if !pay.BaselineWritten || !pay.OK || pay.FilesHashed != 1 {
		t.Fatalf("baseline payload = %+v", pay)
	}
	if _, err := os.Stat(pay.ManifestPath); err != nil {
		t.Fatalf("baseline manifest missing: %v", err)
	}

	// Now verify passes.
	buf.Reset()
	if code := runVerify(&buf, []string{src, "--json"}); code != 0 {
		t.Fatalf("verify after baseline exit = %d; output:\n%s", code, buf.String())
	}
	pay = decodeVerifyEnvelope(t, buf.Bytes())
	if !pay.OK || pay.FilesMatched != 1 {
		t.Fatalf("verify after baseline = %+v", pay.VerifyResult)
	}

	// And drift is caught against the fresh baseline.
	if err := os.WriteFile(filepath.Join(ext, "doc.txt"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
		t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
	}
	pay = decodeVerifyEnvelope(t, buf.Bytes())
	if len(pay.Changed) != 1 || pay.Changed[0].Path != "doc.txt" {
		t.Fatalf("changed = %+v, want doc.txt", pay.Changed)
	}
}

func TestVerifyUnknownSourceFails(t *testing.T) {
	pinClock(t)
	inTempHome(t)
	writeRegistryFixture(t, nil)

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{"/nonexistent/path", "--json"}); code != 1 {
		t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
	}
	pay := decodeVerifyEnvelope(t, buf.Bytes())
	if pay.OK || pay.Error == "" || !strings.Contains(pay.Error, "no registry entry") {
		t.Fatalf("payload = %+v", pay)
	}
}

// TestVerifyOfflineExternalFails: the manifest exists but the disk is
// unmounted (external path unreachable) — a failure, never a pass.
func TestVerifyOfflineExternalFails(t *testing.T) {
	pinClock(t)
	src, dst := runVerifyFixture(t)

	// Simulate an unmounted disk by removing the recorded external path.
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--json"}); code != 1 {
		t.Fatalf("verify exit = %d, want 1; output:\n%s", code, buf.String())
	}
	pay := decodeVerifyEnvelope(t, buf.Bytes())
	if pay.OK || pay.Error == "" {
		t.Fatalf("payload = %+v", pay)
	}
	if pay.Verifiable != true {
		t.Fatalf("offline entry is verifiable in principle: %+v", pay.VerifyResult)
	}
}

// TestUsageListsVerify pins the help requirement: every command, including
// verify, is listed with its flags.
func TestUsageListsVerify(t *testing.T) {
	if !strings.Contains(usageText, "extmover verify <src> [--baseline] [--json]") {
		t.Fatalf("usage does not list verify:\n%s", usageText)
	}
}

// TestVerifyPayloadContractShape pins the JSON member names consumers rely
// on (snake_case, additive-tolerant).
func TestVerifyPayloadContractShape(t *testing.T) {
	pinClock(t)
	src, _ := runVerifyFixture(t)

	var buf bytes.Buffer
	if code := runVerify(&buf, []string{src, "--json"}); code != 0 {
		t.Fatalf("verify exit = %d; output:\n%s", code, buf.String())
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &members); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"ok", "verifiable", "files_matched", "source", "external_path", "manifest_path", "manifest_written_at"} {
		if _, ok := members[field]; !ok {
			t.Errorf("verify envelope missing %q; got %v", field, sortedKeys(members))
		}
	}
}
