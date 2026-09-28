package ui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"

	"extmover/internal/registry"
	"extmover/internal/scanner"
)

// The old byte-slice truncation cut inside multi-byte runes: a path with
// Polish diacritics rendered as invalid UTF-8.
func TestShortenPathNeverSplitsRunes(t *testing.T) {
	p := "/x/" + strings.Repeat("ż", 30) + "/a"
	got := shortenPath(p, 38)
	if !utf8.ValidString(got) {
		t.Errorf("shortenPath produced invalid UTF-8: %q", got)
	}
	if w := lipgloss.Width(got); w > 38 {
		t.Errorf("shortenPath rendered %d cells, want at most 38", w)
	}
}

// A path wider than the Source column keeps its tail behind an ellipsis,
// on rune boundaries, within the column's display width.
func TestShortenPathKeepsTailWithinWidth(t *testing.T) {
	t.Setenv("HOME", "/Users/robert")
	p := "/x/" + strings.Repeat("ż", 30) + "/a-long-directory-name"
	got := shortenPath(p, 38)
	if !utf8.ValidString(got) {
		t.Fatalf("shortenPath produced invalid UTF-8: %q", got)
	}
	if w := lipgloss.Width(got); w > 38 {
		t.Errorf("shortenPath rendered %d cells, want at most 38", w)
	}
	if !strings.HasPrefix(got, "…") {
		t.Errorf("shortenPath = %q, want an ellipsis-prefixed tail", got)
	}
	if !strings.HasSuffix(got, "directory-name") {
		t.Errorf("shortenPath = %q, want the filename tail preserved", got)
	}
}

// At a wide terminal the Source column grows past the legacy 38-cell cap,
// so rows must show more of the path.
func TestListRerendersRowsAtSourceColumnWidth(t *testing.T) {
	m := newListModel()
	m.resize(200, 10)

	long := "/" + strings.Repeat("d", 119)
	m.setEntries(cursorFixture(), nil)
	m.allRows = []entryRow{{
		entry: &registry.Entry{ID: "long", Source: long},
	}}
	m.applyFilter()

	rendered := m.table.Rows()[0][0]
	if w := lipgloss.Width(rendered); w <= 38 {
		t.Errorf("source cell shows %d cells at a 200-column terminal; want more than the legacy 38", w)
	}
	if w, col := lipgloss.Width(rendered), m.table.Columns()[0].Width; w > col {
		t.Errorf("source cell renders %d cells, want at most the column width %d", w, col)
	}
}

// Only a whole home-directory prefix may collapse to ~.
func TestShortenPathHomePrefixBoundary(t *testing.T) {
	t.Setenv("HOME", "/Users/robert")
	cases := []struct{ in, want string }{
		{"/Users/robertX/a", "/Users/robertX/a"},
		{"/Users/robertoid", "/Users/robertoid"},
		{"/Users/robert/a", "~/a"},
		{"/Users/robert", "~"},
	}
	for _, tc := range cases {
		if got := shortenPath(tc.in, 38); got != tc.want {
			t.Errorf("shortenPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The import checklist renders one line per candidate inside the terminal
// width, including the trailing disk name.
func TestImportChecklistTruncatesToWidth(t *testing.T) {
	m := importModel{
		step:   importStepSelect,
		width:  45,
		height: 24,
		candidates: []scanner.Candidate{{
			Source:   "/x/" + strings.Repeat("ż", 30) + "/a-long-directory-name",
			DiskName: "SSD",
		}},
		checked: []bool{false},
	}

	var line string
	for _, l := range strings.Split(m.view(), "\n") {
		if strings.Contains(l, "[ ]") {
			line = l
			break
		}
	}
	if line == "" {
		t.Fatal("checklist row not rendered")
	}
	if !utf8.ValidString(line) {
		t.Errorf("checklist line is invalid UTF-8: %q", line)
	}
	if w := lipgloss.Width(line); w > m.width {
		t.Errorf("checklist line renders %d cells, want at most the terminal width %d", w, m.width)
	}
	if !strings.HasSuffix(line, "SSD") {
		t.Errorf("checklist line lost the disk name: %q", line)
	}
}
