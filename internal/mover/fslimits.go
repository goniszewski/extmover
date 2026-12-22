package mover

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Filesystem type names as reported by statfs Fstypename on macOS.
const (
	FSTypeAPFS  = "apfs"
	FSTypeHFS   = "hfs"
	FSTypeExFAT = "exfat"
	FSTypeFAT32 = "msdos"
	FSTypeNTFS  = "ntfs"
)

// sourceMetadata describes macOS-specific metadata features found in a
// source tree that may not survive a copy to a different filesystem.
type sourceMetadata struct {
	HasXattrs         bool  // any non-system xattr present
	HasResourceForks  bool  // com.apple.ResourceFork xattr present
	HasFinderInfo     bool  // com.apple.FinderInfo xattr present
	HasACLs           bool  // com.apple.acl.text xattr present
	HasSparseFiles    bool  // logical size > physical blocks * block size
	HasHardLinks      bool  // any file with st_nlink > 1
	HasLargeFiles     bool  // any file >= 4 GiB (FAT32/exFAT limit)
	HasLongNames      bool  // any path component > 255 bytes (FAT32 limit)
	HasCaseConflicts  bool  // two names in same dir differ only by case
	MaxFileSize       int64 // largest regular file in bytes
	MaxNameLen        int   // longest path component in bytes
	XattrNames        []string
}

// filesystemLimits holds the capabilities of a destination filesystem.
type filesystemLimits struct {
	Type            string
	SupportsXattrs  bool
	SupportsACLs    bool
	SupportsSparse  bool
	SupportsCase    bool // case-sensitive names
	MaxFileSize     int64
	MaxNameLen      int
}

// filesystemLimitsFor returns the known capabilities of a filesystem type.
// Unknown types are conservatively assumed to support nothing macOS-specific.
func filesystemLimitsFor(fsType string) filesystemLimits {
	switch strings.ToLower(fsType) {
	case FSTypeAPFS:
		return filesystemLimits{
			Type: fsType, SupportsXattrs: true, SupportsACLs: true,
			SupportsSparse: true, SupportsCase: true,
			MaxFileSize: 1 << 60, MaxNameLen: 255,
		}
	case FSTypeHFS:
		return filesystemLimits{
			Type: fsType, SupportsXattrs: true, SupportsACLs: true,
			SupportsSparse: true, SupportsCase: true,
			MaxFileSize: 1 << 60, MaxNameLen: 255,
		}
	case FSTypeExFAT:
		return filesystemLimits{
			Type: fsType, SupportsXattrs: false, SupportsACLs: false,
			SupportsSparse: false, SupportsCase: false,
			MaxFileSize: 4<<30 - 1, MaxNameLen: 255,
		}
	case FSTypeFAT32:
		return filesystemLimits{
			Type: fsType, SupportsXattrs: false, SupportsACLs: false,
			SupportsSparse: false, SupportsCase: false,
			MaxFileSize: 4<<30 - 1, MaxNameLen: 255,
		}
	case FSTypeNTFS:
		return filesystemLimits{
			Type: fsType, SupportsXattrs: false, SupportsACLs: true,
			SupportsSparse: true, SupportsCase: false,
			MaxFileSize: 1 << 60, MaxNameLen: 255,
		}
	default:
		// Unknown filesystem: assume no macOS metadata support.
		return filesystemLimits{
			Type: fsType, SupportsXattrs: false, SupportsACLs: false,
			SupportsSparse: false, SupportsCase: false,
			MaxFileSize: 4<<30 - 1, MaxNameLen: 255,
		}
	}
}

// seamFilesystemType is a package-level seam so tests can inject the
// filesystem type without requiring real volumes of each type.
var seamFilesystemType = detectFilesystemType

// detectFilesystemType returns the statfs Fstypename for the volume
// containing path, lowercased. Returns "" on error.
func detectFilesystemType(path string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return ""
	}
	name := make([]byte, 0, 16)
	for _, c := range st.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return strings.ToLower(string(name))
}

// surveySourceMetadata walks root without following symlinks and records
// macOS-specific metadata features that may not survive a copy to a
// different filesystem. Read errors are skipped (the preflight's
// source_readable check already reports those).
func surveySourceMetadata(root string) sourceMetadata {
	var meta sourceMetadata
	xattrSeen := make(map[string]bool)
	dirEntries := make(map[string]map[string]string) // dir -> lowercase name -> original name

	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}

		// Track name length.
		base := filepath.Base(path)
		if len(base) > meta.MaxNameLen {
			meta.MaxNameLen = len(base)
		}
		if len(base) > 255 {
			meta.HasLongNames = true
		}

		// Track case conflicts within each directory.
		dir := filepath.Dir(path)
		lower := strings.ToLower(base)
		if dirEntries[dir] == nil {
			dirEntries[dir] = make(map[string]string)
		}
		if orig, exists := dirEntries[dir][lower]; exists && orig != base {
			meta.HasCaseConflicts = true
		}
		dirEntries[dir][lower] = base

		if info.Mode().IsRegular() {
			if info.Size() > meta.MaxFileSize {
				meta.MaxFileSize = info.Size()
			}
			if info.Size() >= 4<<30 {
				meta.HasLargeFiles = true
			}
			// Detect sparse files: logical size significantly exceeds
			// physical blocks allocated.
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				physical := int64(st.Blocks) * 512
				if info.Size() > physical+4096 && info.Size() > 0 {
					meta.HasSparseFiles = true
				}
				if st.Nlink > 1 {
					meta.HasHardLinks = true
				}
			}
		}

		// Survey xattrs on files and directories (not symlinks).
		if info.Mode()&fs.ModeSymlink == 0 {
			names, err := surveyXattrNames(path)
			if err == nil {
				for _, name := range names {
					if systemXAttrs[name] {
						continue
					}
					meta.HasXattrs = true
					if !xattrSeen[name] {
						xattrSeen[name] = true
						meta.XattrNames = append(meta.XattrNames, name)
					}
					switch name {
					case "com.apple.ResourceFork":
						meta.HasResourceForks = true
					case "com.apple.FinderInfo":
						meta.HasFinderInfo = true
					case "com.apple.acl.text":
						meta.HasACLs = true
					}
				}
			}
		}
		return nil
	})
	return meta
}

// surveyXattrNames returns the names of extended attributes on path without
// following symlinks. Returns nil on error or unsupported platform.
func surveyXattrNames(path string) ([]string, error) {
	sz, err := unix.Llistxattr(path, nil)
	if err != nil || sz <= 0 {
		return nil, err
	}
	buf := make([]byte, sz)
	sz, err = unix.Llistxattr(path, buf)
	if err != nil {
		return nil, err
	}
	// Parse null-terminated strings from the buffer.
	var names []string
	start := 0
	for i := 0; i < sz; i++ {
		if buf[i] == 0 {
			if i > start {
				names = append(names, string(buf[start:i]))
			}
			start = i + 1
		}
	}
	return names, nil
}

// filesystemLimitWarnings compares source metadata against destination
// filesystem capabilities and returns human-readable warnings about what
// will not survive the copy. Returns nil if everything is compatible.
func filesystemLimitWarnings(meta sourceMetadata, limits filesystemLimits) []string {
	var warnings []string

	if meta.HasXattrs && !limits.SupportsXattrs {
		names := meta.XattrNames
		if len(names) > 5 {
			names = names[:5]
		}
		warnings = append(warnings, fmt.Sprintf(
			"destination filesystem (%s) does not support extended attributes; "+
				"%d xattr(s) will be lost: %s",
			limits.Type, len(meta.XattrNames), strings.Join(names, ", ")))
	}
	if meta.HasResourceForks && !limits.SupportsXattrs {
		warnings = append(warnings,
			"destination filesystem ("+limits.Type+") does not support resource forks; "+
				"resource fork data will be lost")
	}
	if meta.HasFinderInfo && !limits.SupportsXattrs {
		warnings = append(warnings,
			"destination filesystem ("+limits.Type+") does not support Finder info; "+
				"Finder metadata (labels, comments, icon position) will be lost")
	}
	if meta.HasACLs && !limits.SupportsACLs {
		warnings = append(warnings,
			"destination filesystem ("+limits.Type+") does not support ACLs; "+
				"access control lists will be lost (POSIX permissions are preserved)")
	}
	if meta.HasSparseFiles && !limits.SupportsSparse {
		warnings = append(warnings,
			"destination filesystem ("+limits.Type+") does not support sparse files; "+
				"sparse files will consume their full logical size on the destination")
	}
	if meta.HasLargeFiles && limits.MaxFileSize < 4<<30 {
		warnings = append(warnings, fmt.Sprintf(
			"destination filesystem (%s) has a %d GiB file size limit; "+
				"source contains files up to %d bytes which exceed this limit",
			limits.Type, limits.MaxFileSize>>30, meta.MaxFileSize))
	}
	if meta.HasLongNames && limits.MaxNameLen < meta.MaxNameLen {
		warnings = append(warnings, fmt.Sprintf(
			"destination filesystem (%s) has a %d-byte filename limit; "+
				"source contains names up to %d bytes",
			limits.Type, limits.MaxNameLen, meta.MaxNameLen))
	}
	if meta.HasCaseConflicts && !limits.SupportsCase {
		warnings = append(warnings,
			"destination filesystem ("+limits.Type+") is case-insensitive; "+
				"files whose names differ only by case will collide")
	}
	return warnings
}
