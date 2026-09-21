package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"extmover/internal/registry"
)

// The bubbles table pads every rendered cell one space per side
// (table.DefaultStyles uses Padding(0, 1)), so a row occupies
// sum(col.Width) + 2*len(cols) terminal cells and the Status column rides
// at the right edge. The altscreen renderer clips anything wider than the
// window, so an over-budget row beheads the status label: at 120 columns
// OFFLINE used to render as OFF because resize only reserved 4 spare cells
// instead of the 10 padding cells the five columns actually consume.
func newListWidthFixture(t *testing.T) listModel {
	t.Helper()
	m := newListModel()
	m.allRows = []entryRow{{
		entry: &registry.Entry{
			ID:        "width-fixture",
			Source:    "/Users/robert/Movies/big-render.mov",
			DiskName:  "Backup SSD",
			SizeBytes: 1536,
		},
		status: "OFFLINE",
	}}
	m.applyFilter()
	return m
}

func resizeCaseName(width int) string {
	switch width {
	case 120:
		return "reported width 120"
	case 70:
		return "exact minimum width 70"
	case 71:
		return "one cell above minimum"
	case 69:
		return "one cell below minimum (source floor)"
	case 40:
		return "narrow width (source floor)"
	case 200:
		return "wide terminal"
	}
	return "terminal"
}

func TestListResizeWidthAccounting(t *testing.T) {
	const fixedWidths = 14 + 8 + 10 + 8  // Disk, Size, Age, Status
	const cellPadding = 2 * 5            // each column is padded one space per side
	const minTableWidth = 20 + fixedWidths + cellPadding

	widths := []int{120, 71, 70, 69, 40, 200}
	for _, w := range widths {
		t.Run(resizeCaseName(w), func(t *testing.T) {
			m := newListWidthFixture(t)
			m.resize(w, 10)

			cols := m.table.Columns()
			if len(cols) != 5 {
				t.Fatalf("column count = %d, want 5 (no column may be hidden)", len(cols))
			}
			for _, c := range cols {
				if c.Width <= 0 {
					t.Errorf("column %q width = %d; bubbles hides columns with width <= 0", c.Title, c.Width)
				}
			}
			if got := cols[0].Width; got != max(20, w-fixedWidths-cellPadding) {
				t.Errorf("source column width = %d, want %d", got, max(20, w-fixedWidths-cellPadding))
			}
			if got := cols[len(cols)-1].Width; got < len("OFFLINE") {
				t.Errorf("status column width = %d, must fit the full OFFLINE label", got)
			}

			rendered := m.table.View()
			for _, title := range []string{"Source", "Disk", "Size", "Age", "Status"} {
				if !strings.Contains(rendered, title) {
					t.Errorf("table at width %d lost column %q", w, title)
				}
			}

			if w < minTableWidth {
				// Below the 70-cell table minimum the row still overflows;
				// the floor keeps the path column alive instead.
				return
			}

			// At or above the minimum the whole table must fit the window:
			// JoinVertical pads every line to the widest one, so this is the
			// width of the widest rendered line. If it fits, the terminal
			// clips nothing and the status label renders in full.
			if lineW := lipgloss.Width(rendered); lineW > w {
				status := cols[len(cols)-1]
				visible := lipgloss.Width(rendered) - w
				t.Errorf("table renders %d cells at terminal width %d; the rightmost %d cells are clipped and OFFLINE shows as %q",
					lineW, w, visible, "OFFLINE"[:max(0, status.Width+2-1-visible)])
			}
		})
	}
}
