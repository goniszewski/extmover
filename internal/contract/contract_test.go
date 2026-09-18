package contract

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func fixedClock(t *testing.T) {
	t.Helper()
	orig := Now
	Now = func() time.Time { return time.Date(2026, 9, 11, 8, 30, 0, 0, time.UTC) }
	t.Cleanup(func() { Now = orig })
}

type samplePayload struct {
	Alpha string `json:"alpha"`
	Count int    `json:"count"`
}

func TestEnvelopeSpreadsPayloadFlat(t *testing.T) {
	fixedClock(t)
	b, err := json.Marshal(Envelope{Cmd: "sample", Payload: samplePayload{Alpha: "x", Count: 2}})
	if err != nil {
		t.Fatal(err)
	}
	// Payload fields sit at the top level after the fixed envelope fields,
	// in declaration order.
	want := `{"v":1,"cmd":"sample","generated_at":"2026-09-11T08:30:00Z","alpha":"x","count":2}`
	if got := string(b); got != want {
		t.Fatalf("envelope mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestEncodeMatchesGolden(t *testing.T) {
	fixedClock(t)
	b, err := Encode("sample", samplePayload{Alpha: "value with & < raw", Count: 7})
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "v": 1,
  "cmd": "sample",
  "generated_at": "2026-09-11T08:30:00Z",
  "alpha": "value with & < raw",
  "count": 7
}
`
	if got := string(b); got != want {
		t.Fatalf("encoded envelope mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestEnvelopeRejectsNonObjectPayload(t *testing.T) {
	fixedClock(t)
	for name, payload := range map[string]any{
		"array":  []string{"nope"},
		"number": 42,
		"string": "nope",
	} {
		if _, err := json.Marshal(Envelope{Cmd: "sample", Payload: payload}); err == nil {
			t.Errorf("%s payload: expected error, got nil", name)
		} else if !strings.Contains(err.Error(), "sample") {
			t.Errorf("%s payload: error should name the command, got %q", name, err)
		}
	}
}

func TestEnvelopeNilPayload(t *testing.T) {
	fixedClock(t)
	b, err := Encode("sample", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"v\": 1,\n  \"cmd\": \"sample\",\n  \"generated_at\": \"2026-09-11T08:30:00Z\"\n}\n"
	if got := string(b); got != want {
		t.Fatalf("nil-payload envelope mismatch\n got: %q\nwant: %q", got, want)
	}
}

// TestConsumerFixture_ReadsV1Envelope decodes an envelope the way an
// external consumer is documented to: validate v, read cmd, then decode the
// payload members it knows.
func TestConsumerFixture_ReadsV1Envelope(t *testing.T) {
	fixedClock(t)
	raw, err := Encode("disks", disksShapedPayload{Disks: []diskShaped{{UUID: "U1", Name: "Backup", MountPoint: "/Volumes/Backup", FreeBytes: 10, TotalBytes: 20}}})
	if err != nil {
		t.Fatal(err)
	}
	cmd, payload, err := DecodeEnvelope(raw)
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "disks" {
		t.Fatalf("cmd = %q, want %q", cmd, "disks")
	}
	var got disksShapedPayload
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("payload decode: %v", err)
	}
	if len(got.Disks) != 1 || got.Disks[0].UUID != "U1" || got.Disks[0].Name != "Backup" {
		t.Fatalf("payload round-trip mismatch: %+v", got)
	}
	if got.Disks[0].MountPoint != "/Volumes/Backup" || got.Disks[0].FreeBytes != 10 || got.Disks[0].TotalBytes != 20 {
		t.Fatalf("payload round-trip mismatch: %+v", got.Disks[0])
	}
}

type disksShapedPayload struct {
	Disks []diskShaped `json:"disks"`
}

type diskShaped struct {
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	MountPoint string `json:"mount_point"`
	FreeBytes  int64  `json:"free_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

// TestConsumerFixture_RejectsUnsupportedContractVersion pins the fail-closed
// rule: anything that is not exactly the implemented version is refused —
// higher versions, lower versions, missing, and non-numeric.
func TestConsumerFixture_RejectsUnsupportedContractVersion(t *testing.T) {
	cases := map[string]string{
		"future version": `{"v":2,"cmd":"list","entries":[]}`,
		"version zero":   `{"v":0,"cmd":"list","entries":[]}`,
		"missing v":      `{"cmd":"list","entries":[]}`,
		"string v":       `{"v":"1","cmd":"list","entries":[]}`,
		"null v":         `{"v":null,"cmd":"list","entries":[]}`,
		"not an object":  `[1,2,3]`,
	}
	for name, doc := range cases {
		_, _, err := DecodeEnvelope([]byte(doc))
		if err == nil {
			t.Errorf("%s: expected rejection, got nil error", name)
			continue
		}
		if !strings.Contains(err.Error(), "contract:") {
			t.Errorf("%s: error should carry the contract: prefix, got %q", name, err)
		}
	}
}

// TestConsumerFixture_IgnoresUnknownAdditiveFields pins the additive-field
// tolerance rule: unknown envelope members and unknown payload members must
// not break a v1 consumer, and known fields must still round-trip.
func TestConsumerFixture_IgnoresUnknownAdditiveFields(t *testing.T) {
	doc := `{
	  "v": 1,
	  "cmd": "disks",
	  "generated_at": "2026-09-11T08:30:00Z",
	  "future_envelope_field": {"nested": true},
	  "disks": [
	    {"uuid": "U1", "name": "Backup", "mount_point": "/Volumes/Backup", "free_bytes": 10, "total_bytes": 20, "future_disk_field": 42},
	    {"uuid": "U2", "name": "Media", "mount_point": "/Volumes/Media", "free_bytes": 1, "total_bytes": 2}
	  ]
	}`
	cmd, payload, err := DecodeEnvelope([]byte(doc))
	if err != nil {
		t.Fatalf("unknown fields must be tolerated, got: %v", err)
	}
	if cmd != "disks" {
		t.Fatalf("cmd = %q, want %q", cmd, "disks")
	}
	var got disksShapedPayload
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("payload decode: %v", err)
	}
	if len(got.Disks) != 2 || got.Disks[0].UUID != "U1" || got.Disks[1].UUID != "U2" {
		t.Fatalf("known fields must survive additive growth: %+v", got)
	}
	if !bytes.Contains(payload, []byte(`"mount_point"`)) {
		t.Fatalf("reference decoder should expose payload members, got: %s", payload)
	}
}
