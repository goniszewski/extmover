package disks

import (
	"math"
	"testing"
)

func TestClassifySpaceBoundaries(t *testing.T) {
	const threshold = 1000
	cases := []struct {
		name      string
		vol       *Volume
		threshold int64
		disabled  bool
		want      SpaceLevel
	}{
		{
			name:      "free exactly at threshold is normal",
			vol:       &Volume{FreeBytes: threshold, TotalBytes: 10 * threshold},
			threshold: threshold,
			want:      SpaceNormal,
		},
		{
			name:      "free one byte below threshold warns",
			vol:       &Volume{FreeBytes: threshold - 1, TotalBytes: 10 * threshold},
			threshold: threshold,
			want:      SpaceWarning,
		},
		{
			name:      "zero threshold never warns",
			vol:       &Volume{FreeBytes: 0, TotalBytes: 1 << 30},
			threshold: 0,
			want:      SpaceNormal,
		},
		{
			name:      "negative threshold never warns",
			vol:       &Volume{FreeBytes: 0, TotalBytes: 1 << 30},
			threshold: -1,
			want:      SpaceNormal,
		},
		{
			name:      "disabled wins over empty volume",
			vol:       &Volume{FreeBytes: 0, TotalBytes: 1 << 30},
			threshold: threshold,
			disabled:  true,
			want:      SpaceDisabled,
		},
		{
			name:      "disabled wins over below-threshold",
			vol:       &Volume{FreeBytes: 1, TotalBytes: 1 << 30},
			threshold: threshold,
			disabled:  true,
			want:      SpaceDisabled,
		},
		{
			name:      "nil volume is unknown",
			vol:       nil,
			threshold: threshold,
			want:      SpaceUnknown,
		},
		{
			name:      "unmeasured capacity is unknown, not full",
			vol:       &Volume{FreeBytes: 0, TotalBytes: 0},
			threshold: threshold,
			want:      SpaceUnknown,
		},
		{
			name:      "negative free reading is unknown",
			vol:       &Volume{FreeBytes: -1, TotalBytes: 1 << 30},
			threshold: threshold,
			want:      SpaceUnknown,
		},
		{
			name:      "huge free space is normal",
			vol:       &Volume{FreeBytes: math.MaxInt64, TotalBytes: math.MaxInt64},
			threshold: threshold,
			want:      SpaceNormal,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifySpace(tt.vol, tt.threshold, tt.disabled); got != tt.want {
				t.Fatalf("ClassifySpace(%v, %d, %v) = %v, want %v", tt.vol, tt.threshold, tt.disabled, got, tt.want)
			}
		})
	}
}

func TestSpaceLevelString(t *testing.T) {
	cases := map[SpaceLevel]string{
		SpaceNormal:    "ok",
		SpaceWarning:   "low",
		SpaceDisabled:  "off",
		SpaceUnknown:   "unknown",
		SpaceLevel(99): "unknown",
	}
	for level, want := range cases {
		if got := level.String(); got != want {
			t.Errorf("SpaceLevel(%d).String() = %q, want %q", level, got, want)
		}
	}
}

func TestProjectedFree(t *testing.T) {
	cases := []struct {
		name string
		vol  *Volume
		need int64
		want int64
	}{
		{"nil volume projects zero", nil, 10, 0},
		{"no reading projects zero", &Volume{FreeBytes: 0, TotalBytes: 1 << 30}, 10, 0},
		{"plain subtraction", &Volume{FreeBytes: 1000, TotalBytes: 2000}, 400, 600},
		{"exact fit saturates at zero", &Volume{FreeBytes: 1000, TotalBytes: 2000}, 1000, 0},
		{"over-fit saturates at zero", &Volume{FreeBytes: 1000, TotalBytes: 2000}, 1001, 0},
		{"huge need saturates, never wraps negative", &Volume{FreeBytes: 1 << 62, TotalBytes: 1 << 62}, math.MaxInt64, 0},
		{"huge free space stays exact", &Volume{FreeBytes: math.MaxInt64, TotalBytes: math.MaxInt64}, 5, math.MaxInt64 - 5},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := ProjectedFree(tt.vol, tt.need); got != tt.want {
				t.Fatalf("ProjectedFree(%v, %d) = %d, want %d", tt.vol, tt.need, got, tt.want)
			}
		})
	}
}
