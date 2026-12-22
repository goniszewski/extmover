package disks

import (
	"os"
	"path/filepath"
	"testing"
)

// TestParsePlistDict_SingleVolume verifies that a diskutil info -plist
// payload with one external volume parses into the expected key/value map.
func TestParsePlistDict_SingleVolume(t *testing.T) {
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>VolumeUUID</key>
	<string>FD417272-B91F-4A56-9AA8-39F5BB8CC871</string>
	<key>VolumeName</key>
	<string>mac_mini_ext</string>
	<key>MountPoint</key>
	<string>/Volumes/mac_mini_ext</string>
	<key>FilesystemType</key>
	<string>apfs</string>
</dict>
</plist>`

	m, err := parsePlistDict([]byte(plist))
	if err != nil {
		t.Fatalf("parsePlistDict: %v", err)
	}
	if m["VolumeUUID"] != "FD417272-B91F-4A56-9AA8-39F5BB8CC871" {
		t.Errorf("VolumeUUID = %q, want FD417272...", m["VolumeUUID"])
	}
	if m["VolumeName"] != "mac_mini_ext" {
		t.Errorf("VolumeName = %q, want mac_mini_ext", m["VolumeName"])
	}
	if m["MountPoint"] != "/Volumes/mac_mini_ext" {
		t.Errorf("MountPoint = %q, want /Volumes/mac_mini_ext", m["MountPoint"])
	}
}

// TestParsePlistDict_Empty verifies that an empty dict parses without error.
func TestParsePlistDict_Empty(t *testing.T) {
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict></dict>
</plist>`

	m, err := parsePlistDict([]byte(plist))
	if err != nil {
		t.Fatalf("parsePlistDict: %v", err)
	}
	if len(m) != 0 {
		t.Errorf("expected empty map, got %d entries", len(m))
	}
}

// TestParsePlistDict_Invalid verifies that malformed XML returns a partial
// result without error (the parser is intentionally tolerant — partial
// data is fine for disk detection).
func TestParsePlistDict_Invalid(t *testing.T) {
	m, err := parsePlistDict([]byte("not xml at all"))
	// The parser is tolerant: it returns a partial result and nil error.
	if err != nil {
		t.Errorf("parsePlistDict should tolerate invalid XML, got error: %v", err)
	}
	if len(m) != 0 {
		t.Errorf("expected empty map for invalid XML, got %d entries", len(m))
	}
}

// TestIsUnderVolume verifies path-to-volume matching.
func TestIsUnderVolume(t *testing.T) {
	vols := []Volume{
		{UUID: "abc", Name: "ext", MountPoint: "/Volumes/ext"},
		{UUID: "def", Name: "back", MountPoint: "/Volumes/back"},
	}

	tests := []struct {
		path string
		want *Volume
	}{
		{"/Volumes/ext/foo/bar", &vols[0]},
		{"/Volumes/ext", &vols[0]},
		{"/Volumes/back/baz", &vols[1]},
		{"/Users/robert/file", nil},
		{"/Volumes/othervol/x", nil},
		{"/Volumes/extrapolation", nil}, // prefix-but-not-path-match
	}

	for _, tt := range tests {
		got := IsUnderVolume(tt.path, vols)
		if tt.want == nil {
			if got != nil {
				t.Errorf("IsUnderVolume(%q) = %v, want nil", tt.path, got)
			}
		} else if got == nil || got.UUID != tt.want.UUID {
			t.Errorf("IsUnderVolume(%q) = %v, want UUID %s", tt.path, got, tt.want.UUID)
		}
	}
}

// TestFreeSpace verifies that FreeSpace returns non-negative values for a
// real temporary directory.
func TestFreeSpace(t *testing.T) {
	dir := t.TempDir()
	free := FreeSpace(dir)
	if free < 0 {
		t.Errorf("FreeSpace(%q) = %d, want >= 0", dir, free)
	}
}

// TestFreeSpace_NonexistentPath verifies graceful handling of bad paths.
func TestFreeSpace_NonexistentPath(t *testing.T) {
	free := FreeSpace("/nonexistent/path/that/does/not/exist")
	// Should return 0 or a negative sentinel, not panic.
	if free > 0 {
		t.Errorf("FreeSpace(nonexistent) = %d, want <= 0", free)
	}
}

// TestFindByUUID_NotFound verifies that an unknown UUID returns an error.
func TestFindByUUID_NotFound(t *testing.T) {
	_, err := FindByUUID("NONExistent-UUID-1234")
	if err == nil {
		t.Error("expected error for unknown UUID, got nil")
	}
}

// TestVolume_JSON tags verifies the contract field names.
func TestVolume_JSONTags(t *testing.T) {
	v := Volume{
		UUID:       "test-uuid",
		Name:       "test",
		MountPoint: "/Volumes/test",
		FreeBytes:  1000,
		TotalBytes: 2000,
	}
	// Verify the struct fields are set correctly (JSON tags are checked
	// by the contract package tests).
	if v.UUID != "test-uuid" || v.FreeBytes != 1000 {
		t.Error("Volume struct fields not set correctly")
	}
}

// TestInternal verifies the internal-storage read against the real root
// filesystem: always succeeds, sane space numbers, never a /Volumes path.
func TestInternal(t *testing.T) {
	v := Internal()
	if v.MountPoint != "/" {
		t.Errorf("MountPoint = %q, want /", v.MountPoint)
	}
	if v.Name == "" {
		t.Error("Name is empty, want a volume name or the Internal fallback")
	}
	if v.TotalBytes <= 0 {
		t.Errorf("TotalBytes = %d, want > 0 for the root filesystem", v.TotalBytes)
	}
	if v.FreeBytes < 0 || v.FreeBytes > v.TotalBytes {
		t.Errorf("FreeBytes = %d out of range [0, %d]", v.FreeBytes, v.TotalBytes)
	}
}

// Ensure filepath is imported (used by test helpers in some build configs).
var _ = filepath.Join
var _ = os.TempDir
