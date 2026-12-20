package mover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"extmover/internal/disks"
)

func TestFilesystemLimitsFor(t *testing.T) {
	tests := []struct {
		fsType        string
		wantXattrs    bool
		wantACLs      bool
		wantSparse    bool
		wantCase      bool
		wantMaxFile   int64
	}{
		{FSTypeAPFS, true, true, true, true, 1 << 60},
		{FSTypeHFS, true, true, true, true, 1 << 60},
		{FSTypeExFAT, false, false, false, false, 4<<30 - 1},
		{FSTypeFAT32, false, false, false, false, 4<<30 - 1},
		{FSTypeNTFS, false, true, true, false, 1 << 60},
		{"unknown-fs", false, false, false, false, 4<<30 - 1},
	}
	for _, tt := range tests {
		limits := filesystemLimitsFor(tt.fsType)
		if limits.SupportsXattrs != tt.wantXattrs {
			t.Errorf("filesystemLimitsFor(%q).SupportsXattrs = %v, want %v", tt.fsType, limits.SupportsXattrs, tt.wantXattrs)
		}
		if limits.SupportsACLs != tt.wantACLs {
			t.Errorf("filesystemLimitsFor(%q).SupportsACLs = %v, want %v", tt.fsType, limits.SupportsACLs, tt.wantACLs)
		}
		if limits.SupportsSparse != tt.wantSparse {
			t.Errorf("filesystemLimitsFor(%q).SupportsSparse = %v, want %v", tt.fsType, limits.SupportsSparse, tt.wantSparse)
		}
		if limits.SupportsCase != tt.wantCase {
			t.Errorf("filesystemLimitsFor(%q).SupportsCase = %v, want %v", tt.fsType, limits.SupportsCase, tt.wantCase)
		}
		if limits.MaxFileSize != tt.wantMaxFile {
			t.Errorf("filesystemLimitsFor(%q).MaxFileSize = %d, want %d", tt.fsType, limits.MaxFileSize, tt.wantMaxFile)
		}
	}
}

func TestFilesystemLimitWarnings(t *testing.T) {
	t.Run("APFS destination: no warnings for macOS metadata", func(t *testing.T) {
		meta := sourceMetadata{
			HasXattrs:        true,
			HasResourceForks: true,
			HasFinderInfo:    true,
			HasACLs:          true,
			HasSparseFiles:   true,
			XattrNames:       []string{"com.apple.FinderInfo", "com.apple.ResourceFork"},
		}
		limits := filesystemLimitsFor(FSTypeAPFS)
		warnings := filesystemLimitWarnings(meta, limits)
		if len(warnings) != 0 {
			t.Errorf("expected no warnings for APFS, got: %v", warnings)
		}
	})

	t.Run("exFAT destination: warns about xattrs, resource forks, Finder info, ACLs, sparse", func(t *testing.T) {
		meta := sourceMetadata{
			HasXattrs:        true,
			HasResourceForks: true,
			HasFinderInfo:    true,
			HasACLs:          true,
			HasSparseFiles:   true,
			XattrNames:       []string{"com.apple.FinderInfo", "com.apple.ResourceFork", "com.apple.quarantine"},
		}
		limits := filesystemLimitsFor(FSTypeExFAT)
		warnings := filesystemLimitWarnings(meta, limits)
		if len(warnings) < 4 {
			t.Errorf("expected at least 4 warnings for exFAT, got %d: %v", len(warnings), warnings)
		}
		joined := strings.Join(warnings, " ")
		for _, want := range []string{"extended attributes", "resource forks", "Finder", "ACLs", "sparse"} {
			if !strings.Contains(joined, want) {
				t.Errorf("warnings missing %q: %v", want, warnings)
			}
		}
	})

	t.Run("FAT32 destination: warns about large files", func(t *testing.T) {
		meta := sourceMetadata{
			HasLargeFiles: true,
			MaxFileSize:   5 << 30, // 5 GiB
		}
		limits := filesystemLimitsFor(FSTypeFAT32)
		warnings := filesystemLimitWarnings(meta, limits)
		if len(warnings) == 0 {
			t.Error("expected warning about large files on FAT32")
		}
		joined := strings.Join(warnings, " ")
		if !strings.Contains(joined, "file size limit") {
			t.Errorf("warnings missing file size limit: %v", warnings)
		}
	})

	t.Run("case-insensitive destination: warns about case conflicts", func(t *testing.T) {
		meta := sourceMetadata{HasCaseConflicts: true}
		limits := filesystemLimitsFor(FSTypeExFAT)
		warnings := filesystemLimitWarnings(meta, limits)
		if len(warnings) == 0 {
			t.Error("expected warning about case conflicts")
		}
		joined := strings.Join(warnings, " ")
		if !strings.Contains(joined, "case") {
			t.Errorf("warnings missing case conflict: %v", warnings)
		}
	})

	t.Run("NTFS destination: warns about xattrs but not ACLs or sparse", func(t *testing.T) {
		meta := sourceMetadata{
			HasXattrs:      true,
			HasACLs:        true,
			HasSparseFiles: true,
			XattrNames:     []string{"user.comment"},
		}
		limits := filesystemLimitsFor(FSTypeNTFS)
		warnings := filesystemLimitWarnings(meta, limits)
		joined := strings.Join(warnings, " ")
		if !strings.Contains(joined, "extended attributes") {
			t.Errorf("expected xattr warning for NTFS: %v", warnings)
		}
		if strings.Contains(joined, "ACLs will be lost") {
			t.Errorf("should NOT warn about ACLs on NTFS (it supports them): %v", warnings)
		}
		if strings.Contains(joined, "sparse") {
			t.Errorf("should NOT warn about sparse files on NTFS (it supports them): %v", warnings)
		}
	})

	t.Run("no metadata: no warnings", func(t *testing.T) {
		meta := sourceMetadata{}
		limits := filesystemLimitsFor(FSTypeExFAT)
		warnings := filesystemLimitWarnings(meta, limits)
		if len(warnings) != 0 {
			t.Errorf("expected no warnings for empty metadata, got: %v", warnings)
		}
	})
}

func TestSurveySourceMetadata(t *testing.T) {
	t.Run("plain files: no special metadata", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		meta := surveySourceMetadata(dir)
		if meta.HasXattrs {
			t.Error("plain file should not have xattrs")
		}
		if meta.HasLargeFiles {
			t.Error("small file should not trigger large file detection")
		}
		if meta.HasCaseConflicts {
			t.Error("single file should not have case conflicts")
		}
		if meta.MaxFileSize != 5 {
			t.Errorf("MaxFileSize = %d, want 5", meta.MaxFileSize)
		}
	})

	t.Run("case-conflicting names detected", func(t *testing.T) {
		dir := t.TempDir()
		// On a case-insensitive filesystem (default macOS), we can't create
		// both "File.txt" and "file.txt" in the same directory. Skip if the
		// second create fails.
		if err := os.WriteFile(filepath.Join(dir, "File.txt"), []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("b"), 0o644); err != nil {
			t.Skip("filesystem is case-insensitive; cannot create case-conflicting names")
		}
		// Verify both files actually exist as separate entries.
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) < 2 {
			t.Skip("filesystem collapsed case-conflicting names into one entry")
		}
		meta := surveySourceMetadata(dir)
		if !meta.HasCaseConflicts {
			t.Error("case-conflicting names should be detected")
		}
	})

	t.Run("long filename detected", func(t *testing.T) {
		dir := t.TempDir()
		longName := strings.Repeat("a", 256)
		if err := os.WriteFile(filepath.Join(dir, longName), []byte("x"), 0o644); err != nil {
			t.Skip("filesystem does not support 256-byte names:", err)
		}
		meta := surveySourceMetadata(dir)
		if !meta.HasLongNames {
			t.Error("256-byte filename should be detected as long")
		}
		if meta.MaxNameLen < 256 {
			t.Errorf("MaxNameLen = %d, want >= 256", meta.MaxNameLen)
		}
	})

	t.Run("large file detected", func(t *testing.T) {
		dir := t.TempDir()
		// Create a sparse file that appears large (5 GiB logical size).
		f, err := os.Create(filepath.Join(dir, "large.bin"))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(5 << 30); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		meta := surveySourceMetadata(dir)
		if !meta.HasLargeFiles {
			t.Error("5 GiB file should be detected as large")
		}
		if meta.MaxFileSize < 5<<30 {
			t.Errorf("MaxFileSize = %d, want >= %d", meta.MaxFileSize, 5<<30)
		}
	})

	t.Run("xattr detection on macOS", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "file.txt")
		if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Set a custom xattr (only works on filesystems that support them).
		err := unix.Setxattr(path, "user.test", []byte("value"), 0)
		if err != nil {
			t.Skip("xattrs not supported on this filesystem:", err)
		}
		meta := surveySourceMetadata(dir)
		if !meta.HasXattrs {
			t.Error("file with custom xattr should be detected")
		}
		if len(meta.XattrNames) == 0 {
			t.Error("xattr names should be recorded")
		}
	})
}

func TestPlanMoveIncludesFilesystemWarnings(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst", "item")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Inject exFAT as the destination filesystem type.
	prev := seamFilesystemType
	seamFilesystemType = func(path string) string { return FSTypeExFAT }
	t.Cleanup(func() { seamFilesystemType = prev })

	// Set an xattr on the source file to trigger a warning.
	xattrPath := filepath.Join(src, "file.txt")
	if err := unix.Setxattr(xattrPath, "user.test", []byte("value"), 0); err != nil {
		t.Skip("xattrs not supported:", err)
	}

	plan := PlanMove(PlanOptions{
		Source:      src,
		Destination: dst,
		Volume:      disks.Volume{UUID: "TEST-UUID", Name: "TestDisk", MountPoint: dir},
	})

	// The plan should include a warning about xattrs being lost on exFAT.
	found := false
	for _, w := range plan.Warnings {
		if strings.Contains(w, "extended attributes") || strings.Contains(w, "xattr") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected filesystem limits warning in plan, got warnings: %v", plan.Warnings)
	}
}

func TestDetectFilesystemType(t *testing.T) {
	// The root filesystem on macOS is always APFS.
	fsType := detectFilesystemType("/")
	if fsType == "" {
		t.Skip("could not detect filesystem type")
	}
	if fsType != FSTypeAPFS {
		t.Logf("root filesystem type: %s (expected apfs on macOS)", fsType)
	}
	// TempDir is also on the same filesystem.
	dir := t.TempDir()
	fsType2 := detectFilesystemType(dir)
	if fsType2 == "" {
		t.Error("could not detect filesystem type for temp dir")
	}
}
