package registry

import (
	"testing"
	"time"
)

// TestLatestPicksMostRecentMove pins the selection undo is built on: the
// greatest MovedAt wins, and equal timestamps are broken by the
// lexicographically greatest ID (ULIDs encode creation time).
func TestLatestPicksMostRecentMove(t *testing.T) {
	t0 := time.Date(2026, 9, 13, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)

	tests := []struct {
		name    string
		entries []*Entry
		wantID  string
	}{
		{
			name:    "empty registry",
			entries: nil,
			wantID:  "",
		},
		{
			name: "later MovedAt wins",
			entries: []*Entry{
				{ID: "01K5ZQ00000000000000000001", Source: "/older", MovedAt: t0},
				{ID: "01K5ZQ00000000000000000002", Source: "/newer", MovedAt: t1},
			},
			wantID: "01K5ZQ00000000000000000002",
		},
		{
			name: "equal MovedAt broken by greater ID",
			entries: []*Entry{
				{ID: "01K5ZQ00000000000000000009", Source: "/first-issued", MovedAt: t0},
				{ID: "01K5ZQ00000000000000000010", Source: "/later-issued", MovedAt: t0},
			},
			wantID: "01K5ZQ00000000000000000010",
		},
		{
			name: "single entry",
			entries: []*Entry{
				{ID: "01K5ZQ00000000000000000001", Source: "/only", MovedAt: t0},
			},
			wantID: "01K5ZQ00000000000000000001",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := freshReg(tt.entries...)
			got := r.Latest()
			if tt.wantID == "" {
				if got != nil {
					t.Fatalf("Latest() = %+v, want nil", got)
				}
				return
			}
			if got == nil || got.ID != tt.wantID {
				t.Fatalf("Latest() = %+v, want entry %s", got, tt.wantID)
			}
		})
	}
}
