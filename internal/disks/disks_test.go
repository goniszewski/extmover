package disks

import "testing"

func TestDiskutilPlist(t *testing.T) {
	data := []byte(`<?xml version="1.0"?>
<plist version="1.0"><dict><key>VolumeUUID</key><string>A-B-C</string>
<key>VolumeName</key><string>A &amp; B</string><key>MountPoint</key><string>/Volumes/A &amp; B</string>
<key>Writable</key><true/><key>FilesystemType</key><string>apfs</string></dict></plist>`)
	info, err := parsePlistDict(data)
	if err != nil || info["VolumeUUID"] != "A-B-C" || info["MountPoint"] != "/Volumes/A & B" || info["FilesystemType"] != "apfs" {
		t.Fatalf("unexpected diskutil response: %+v %v", info, err)
	}
	if _, err := parsePlistDict(data[:len(data)-10]); err == nil {
		t.Fatal("accepted a partial volume record")
	}
}
