package status

import (
	"os"
	"path/filepath"
	"testing"

	"extmover/internal/mover"
	"extmover/internal/registry"
)

func TestAssessPendingRecovery(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "external")
	other := filepath.Join(root, "other")
	for _, path := range []string{src, dst, other} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dst, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, original, volume, destination, source, want string
		row                                               *registry.Entry
		readable                                          bool
	}{
		{"original retained while offline", "present_unverified", "not_observed", "not_checked", src, RecoveryOriginalRetained, nil, true},
		{"source and destination", "missing", "mounted_at_expected_path", "present_unverified", src, RecoveryPossibleRollback, nil, true},
		{"corrupt registry not proof of rollback", "missing", "mounted_at_expected_path", "present_unverified", src, RecoveryInspect, nil, false},
		{"wrong drive", "missing", "not_observed", "not_checked", src, RecoveryInspect, nil, true},
		{"drive renamed", "missing", "mounted_elsewhere", "not_checked", src, RecoveryInspect, nil, true},
		{"uncertain original", "unreadable", "mounted_at_expected_path", "present_unverified", src, RecoveryInspect, nil, true},
		{"matching committed row", "missing", "mounted_at_expected_path", "present_unverified", link, RecoveryJournalResidue,
			&registry.Entry{ID: "intent", Source: link, ExternalPath: dst, DiskUUID: "disk"}, true},
		{"old intent for different move", "missing", "mounted_at_expected_path", "present_unverified", link, RecoveryInspect,
			&registry.Entry{ID: "other", Source: link, ExternalPath: dst, DiskUUID: "disk"}, true},
		{"journal row but changed link", "missing", "mounted_at_expected_path", "present_unverified", src, RecoveryInspect,
			&registry.Entry{ID: "intent", Source: src, ExternalPath: dst, DiskUUID: "disk"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mover.PendingMoveInspection{PendingMove: mover.PendingMove{ID: "intent", Source: tc.source, ExternalPath: dst, DiskUUID: "disk"},
				OriginalState: tc.original, VolumeState: tc.volume, DestinationState: tc.destination}
			if got := assessRecovery(m, tc.row, tc.readable); got != tc.want {
				t.Fatalf("state = %q; want %q", got, tc.want)
			}
		})
	}
}
