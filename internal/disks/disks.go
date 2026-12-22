package disks

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Volume describes one mounted external disk. The JSON tags are part of the
// v1 output contract (see internal/contract); snake_case is stable.
type Volume struct {
	UUID       string `json:"uuid"`
	Name       string `json:"name"`
	MountPoint string `json:"mount_point"`
	FreeBytes  int64  `json:"free_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

func ListExternal() ([]Volume, error) {
	entries, err := os.ReadDir("/Volumes")
	if err != nil {
		return nil, fmt.Errorf("read /Volumes: %w", err)
	}
	var vols []Volume
	for _, e := range entries {
		mp := filepath.Join("/Volumes", e.Name())
		fi, err := os.Lstat(mp)
		if err != nil {
			continue
		}
		// skip symlinks (e.g. /Volumes/Macintosh HD -> /)
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		// skip the internal volume(s) hosting the root filesystem so the
		// system disk never appears as a move target
		if sameDeviceAsRoot(mp) {
			continue
		}
		info, err := diskutilInfo(mp)
		if err != nil {
			continue
		}
		uuid := info["VolumeUUID"]
		name := info["VolumeName"]
		if uuid == "" {
			continue // skip non-standard mounts
		}
		free, total := statfsSpace(mp)
		vols = append(vols, Volume{
			UUID:       uuid,
			Name:       name,
			MountPoint: mp,
			FreeBytes:  free,
			TotalBytes: total,
		})
	}
	return vols, nil
}

// Internal returns the volume hosting the root filesystem — the Mac's
// internal storage. It is never a move target (ListExternal excludes it);
// it exists so consumers can show internal capacity next to the external
// volumes. Best-effort: the space numbers come from statfs on "/" and the
// name/UUID from diskutil when available, so the call always succeeds.
func Internal() Volume {
	free, total := statfsSpace("/")
	v := Volume{
		Name:       "Internal",
		MountPoint: "/",
		FreeBytes:  free,
		TotalBytes: total,
	}
	if info, err := diskutilInfo("/"); err == nil {
		if name := info["VolumeName"]; name != "" {
			v.Name = name
		}
		v.UUID = info["VolumeUUID"]
	}
	return v
}

func FindByUUID(uuid string) (*Volume, error) {
	vols, err := ListExternal()
	if err != nil {
		return nil, err
	}
	for i := range vols {
		if vols[i].UUID == uuid {
			v := vols[i]
			return &v, nil
		}
	}
	return nil, fmt.Errorf("volume with UUID %q not mounted", uuid)
}

func IsUnderVolume(path string, vols []Volume) *Volume {
	for i := range vols {
		v := &vols[i]
		if strings.HasPrefix(path, v.MountPoint+"/") || path == v.MountPoint {
			return v
		}
	}
	return nil
}

func FreeSpace(path string) int64 {
	free, _ := statfsSpace(path)
	return free
}

func Mount(nameOrUUID string) error {
	return exec.Command("diskutil", "mount", nameOrUUID).Run()
}

// diskutilInfo runs `diskutil info -plist <path>` and parses the string values.
func diskutilInfo(mountPoint string) (map[string]string, error) {
	out, err := exec.Command("diskutil", "info", "-plist", mountPoint).Output()
	if err != nil {
		return nil, err
	}
	return parsePlistDict(out)
}

// parsePlistDict parses a plist <dict> using the stdlib XML tokenizer.
// It only extracts string-valued keys (booleans, integers etc. are ignored).
func parsePlistDict(data []byte) (map[string]string, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	result := make(map[string]string)
	var currentKey string
	inKey := false
	inStr := false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return result, nil // partial result is fine for our use
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "key":
				inKey = true
				currentKey = ""
			case "string":
				if currentKey != "" {
					inStr = true
				}
			default:
				// non-string value — clear key so we don't mis-assign
				if !inKey {
					currentKey = ""
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "key":
				inKey = false
			case "string":
				inStr = false
				currentKey = ""
			}
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" {
				continue
			}
			if inKey {
				currentKey = text
			} else if inStr {
				result[currentKey] = text
			}
		}
	}
	return result, nil
}

func statfsSpace(path string) (free, total int64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	free = int64(st.Bfree) * int64(st.Bsize)
	total = int64(st.Blocks) * int64(st.Bsize)
	return
}

// sameDeviceAsRoot reports whether path resides on the device that hosts "/".
func sameDeviceAsRoot(path string) bool {
	var rootStat, pathStat syscall.Stat_t
	if syscall.Stat("/", &rootStat) != nil || syscall.Stat(path, &pathStat) != nil {
		return false
	}
	return rootStat.Dev == pathStat.Dev
}
