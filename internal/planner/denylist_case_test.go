package planner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDenyReasonMatchesDenylistCaseInsensitively pins the case-insensitive
// denylist match. The default macOS volume is case-insensitive: /system
// resolves to the real /System, so a lowercase- or mixed-case-spelled
// system path or home Library path must return the canonical denylist
// entry, while near-misses stay not denied in any case.
func TestDenyReasonMatchesDenylistCaseInsensitively(t *testing.T) {
	home := inTempHome(t)
	tests := []struct {
		path string
		want string
	}{
		// System namespaces in mixed case return the canonical entry.
		{"/system", "/System"},
		{"/system/Library", "/System"},
		{"/USR/local", "/usr"},
		{"/usr/../library/Caches", "/Library"},
		// Home Library plumbing in mixed case returns the canonical entry.
		{home + "/library", home + "/Library"},
		{home + "/LIBRARY", home + "/Library"},
		{home + "/library/Containers/com.foo", home + "/Library/Containers"},
		{home + "/LIBRARY/containers/x", home + "/Library/Containers"},
		{home + "/library/group containers/x", home + "/Library/Group Containers"},
		// Near-misses are not denied, in any case.
		{"/usrshare", ""},
		{"/USRSHARE", ""},
		{"/VolumesAlt", ""},
		{"/VOLUMESALT", ""},
		{home + "/Libraries", ""},
		{home + "/LIBRARIES", ""},
		{home + "/Library/Desktop", ""},
		{home + "/library/desktop", ""},
	}
	for _, tt := range tests {
		if got := DenyReason(tt.path); got != tt.want {
			t.Errorf("DenyReason(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

// TestScanLowercaseDenylistChildNeverCandidate pins the scan-level effect:
// a child whose on-disk spelling is lowercase — the spelling the default
// macOS volume stores and ReadDir reports — is itemized as ReasonDenylist
// with the canonical entry, never offered as a candidate, and never walked.
func TestScanLowercaseDenylistChildNeverCandidate(t *testing.T) {
	home := inTempHome(t)
	writeFile(t, filepath.Join(home, "library", "caches.db"), "never counted")
	writeFile(t, filepath.Join(home, "Music", "song.mp3"), " candidate")

	// The fixture is only honest on a case-insensitive volume: only there
	// is the lowercase-spelled directory really the denylisted ~/Library.
	if _, err := os.Stat(filepath.Join(home, "Library")); err != nil {
		t.Skipf("volume holding %s is case-sensitive: the on-disk lowercase spelling would not be the denylisted ~/Library", home)
	}

	res, err := Scan(context.Background(), []string{home}, Options{})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	var denied bool
	for _, x := range res.Excluded {
		if x.Reason != ReasonDenylist || !strings.EqualFold(x.Path, filepath.Join(home, "library")) {
			continue
		}
		denied = true
		if x.Detail != filepath.Join(home, "Library") {
			t.Fatalf("denylist detail = %q, want canonical entry %q", x.Detail, filepath.Join(home, "Library"))
		}
	}
	if !denied {
		t.Fatalf("lowercase-spelled denylist child not itemized as denylist: %+v", res.Excluded)
	}
	for _, cand := range res.Candidates {
		if strings.EqualFold(cand.Path, filepath.Join(home, "library")) {
			t.Fatalf("lowercase-spelled denylist child offered as candidate: %+v", cand)
		}
	}
	// Its content was never walked: only Music is counted.
	if res.Totals.LogicalBytes != int64(len(" candidate")) {
		t.Fatalf("logical total = %d, want only Music counted", res.Totals.LogicalBytes)
	}
}
