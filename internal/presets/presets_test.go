package presets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAllPresetsHaveRequiredFields(t *testing.T) {
	for _, p := range All() {
		if p.ID == "" {
			t.Error("preset missing ID")
		}
		if p.Name == "" {
			t.Errorf("preset %q missing Name", p.ID)
		}
		if p.Description == "" {
			t.Errorf("preset %q missing Description", p.ID)
		}
		if p.Category == "" {
			t.Errorf("preset %q missing Category", p.ID)
		}
		if len(p.Paths) == 0 {
			t.Errorf("preset %q has no Paths", p.ID)
		}
		if p.Method != MethodSymlink && p.Method != MethodNativeConfig {
			t.Errorf("preset %q has invalid Method %q", p.ID, p.Method)
		}
		if p.Method == MethodNativeConfig && p.NativeConfigHint == "" {
			t.Errorf("preset %q uses native-config but has no NativeConfigHint", p.ID)
		}
	}
}

func TestPresetIDsAreUnique(t *testing.T) {
	seen := make(map[string]bool)
	for _, p := range All() {
		if seen[p.ID] {
			t.Errorf("duplicate preset ID: %q", p.ID)
		}
		seen[p.ID] = true
	}
}

func TestByID(t *testing.T) {
	p := ByID("xcode-derived-data")
	if p == nil {
		t.Fatal("xcode-derived-data not found")
	}
	if p.Name != "Xcode DerivedData" {
		t.Errorf("Name = %q, want %q", p.Name, "Xcode DerivedData")
	}
	if p.Method != MethodNativeConfig {
		t.Errorf("Method = %q, want %q", p.Method, MethodNativeConfig)
	}
	if !p.Regenerable {
		t.Error("xcode-derived-data should be regenerable")
	}

	if p := ByID("nonexistent"); p != nil {
		t.Error("ByID(nonexistent) should return nil")
	}
}

func TestByCategory(t *testing.T) {
	pkg := ByCategory("package-manager")
	if len(pkg) < 4 {
		t.Errorf("expected at least 4 package-manager presets, got %d", len(pkg))
	}
	for _, p := range pkg {
		if p.Category != "package-manager" {
			t.Errorf("preset %q has category %q, want package-manager", p.ID, p.Category)
		}
	}

	ai := ByCategory("ai-models")
	if len(ai) < 3 {
		t.Errorf("expected at least 3 ai-models presets, got %d", len(ai))
	}

	if empty := ByCategory("nonexistent"); len(empty) != 0 {
		t.Errorf("expected 0 presets for nonexistent category, got %d", len(empty))
	}
}

func TestDetect(t *testing.T) {
	// Create a temp home with some preset paths.
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Create the npm cache directory.
	npmDir := filepath.Join(home, ".npm")
	if err := os.MkdirAll(npmDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create the Xcode DerivedData directory.
	xcodeDir := filepath.Join(home, "Library/Developer/Xcode/DerivedData")
	if err := os.MkdirAll(xcodeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	detected := Detect()

	// Should find at least npm and xcode.
	found := make(map[string]bool)
	for _, d := range detected {
		found[d.ID] = true
	}
	if !found["npm-cache"] {
		t.Error("npm-cache should be detected")
	}
	if !found["xcode-derived-data"] {
		t.Error("xcode-derived-data should be detected")
	}

	// Verify the found path is correct.
	for _, d := range detected {
		if d.ID == "npm-cache" && d.FoundPath != npmDir {
			t.Errorf("npm-cache FoundPath = %q, want %q", d.FoundPath, npmDir)
		}
	}
}

func TestDetectEmptyHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	detected := Detect()
	if len(detected) != 0 {
		t.Errorf("expected no detections in empty home, got %d: %v", len(detected), detected)
	}
}

func TestDetectFirstExistingPathWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// lm-studio-models has two paths; create only the second.
	secondPath := filepath.Join(home, ".cache/lm-studio/models")
	if err := os.MkdirAll(secondPath, 0o755); err != nil {
		t.Fatal(err)
	}

	detected := Detect()
	for _, d := range detected {
		if d.ID == "lm-studio-models" {
			if d.FoundPath != secondPath {
				t.Errorf("FoundPath = %q, want %q", d.FoundPath, secondPath)
			}
			return
		}
	}
	t.Error("lm-studio-models should be detected via second path")
}

func TestExpandHome(t *testing.T) {
	tests := []struct {
		rel  string
		home string
		want string
	}{
		{".npm", "/Users/test", "/Users/test/.npm"},
		{"Library/Caches", "/Users/test", "/Users/test/Library/Caches"},
		{"$HOME/.cargo", "/Users/test", "/Users/test/.cargo"},
		{"", "/Users/test", ""},
		{".npm", "", ""},
	}
	for _, tt := range tests {
		got := expandHome(tt.rel, tt.home)
		if got != tt.want {
			t.Errorf("expandHome(%q, %q) = %q, want %q", tt.rel, tt.home, got, tt.want)
		}
	}
}

func TestRegenerablePresetsHaveNoWarningOrSoftWarning(t *testing.T) {
	// Regenerable presets should generally not have scary warnings.
	// Non-regenerable presets should have warnings.
	for _, p := range All() {
		if !p.Regenerable && p.Warning == "" {
			t.Logf("non-regenerable preset %q has no warning (consider adding one)", p.ID)
		}
	}
}

func TestNativeConfigPresetsHaveHints(t *testing.T) {
	for _, p := range All() {
		if p.Method == MethodNativeConfig && p.NativeConfigHint == "" {
			t.Errorf("native-config preset %q missing NativeConfigHint", p.ID)
		}
	}
}

// TestDetectSkipsSymlinkedPaths pins the suggestions-dashboard contract:
// a preset path that is a symlink holds no local data to reclaim (ExtMover's
// own move leaves exactly such a link), so it must not be offered as a
// relocation candidate or measured as ~0 bytes.
func TestDetectSkipsSymlinkedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// A real npm cache and a symlinked Homebrew cache (the post-move state).
	npmDir := filepath.Join(home, ".npm")
	if err := os.MkdirAll(npmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realBrew := filepath.Join(home, "real-brew-cache")
	if err := os.MkdirAll(realBrew, 0o755); err != nil {
		t.Fatal(err)
	}
	brewLink := filepath.Join(home, "Library/Caches/Homebrew")
	if err := os.MkdirAll(filepath.Dir(brewLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realBrew, brewLink); err != nil {
		t.Fatal(err)
	}

	detected := Detect()
	found := make(map[string]string)
	for _, d := range detected {
		found[d.ID] = d.FoundPath
	}
	if _, ok := found["npm-cache"]; !ok {
		t.Error("npm-cache (real directory) should be detected")
	}
	if path, ok := found["homebrew-cache"]; ok {
		t.Errorf("homebrew-cache is a symlink and must not be detected, got path %q", path)
	}
}

// TestDetectSymlinkedFirstPathFallsThrough to the preset's remaining paths:
// a symlinked first candidate must not hide a real second candidate.
func TestDetectSymlinkedFirstPathFallsThrough(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// lm-studio-models has two candidate paths; make the first a symlink
	// and the second a real directory.
	firstPath := filepath.Join(home, ".lmstudio/models")
	realDir := filepath.Join(home, "elsewhere/models")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(firstPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, firstPath); err != nil {
		t.Fatal(err)
	}
	secondPath := filepath.Join(home, ".cache/lm-studio/models")
	if err := os.MkdirAll(secondPath, 0o755); err != nil {
		t.Fatal(err)
	}

	detected := Detect()
	for _, d := range detected {
		if d.ID == "lm-studio-models" {
			if d.FoundPath != secondPath {
				t.Errorf("FoundPath = %q, want the real second path %q", d.FoundPath, secondPath)
			}
			return
		}
	}
	t.Error("lm-studio-models should be detected via its real second path")
}
