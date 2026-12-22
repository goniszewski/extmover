package planner

import (
	"context"
	"path/filepath"
	"testing"
)

// TestScanSkipsBlankRoots: a blank root reaches filepath.Abs("") and
// resolves to the caller's working directory, so a scan would silently walk
// whatever tree the command happened to run in and offer its children as
// reclaimable-space candidates. No caller defines that — the CLI's plan verb
// passes argv roots through verbatim — so the scan boundary refuses blank
// and whitespace-only roots, the same decision the import scan makes. The
// roots beside a blank one are still scanned.
func TestScanSkipsBlankRoots(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "file.txt"), "x")

	for _, blank := range []string{"", "   ", "\t"} {
		res, err := Scan(context.Background(), []string{blank}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Roots)+len(res.Excluded)+len(res.Refused)+len(res.Unreadable)+len(res.Candidates) != 0 {
			t.Fatalf("Scan(%q) touched the working directory: %+v", blank, res)
		}
	}

	res, err := Scan(context.Background(), []string{"", root, "  "}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Roots) != 1 || res.Roots[0] != root {
		t.Fatalf("roots = %v, want exactly [%s]", res.Roots, root)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("candidates = %+v, want exactly root's one file", res.Candidates)
	}
}
