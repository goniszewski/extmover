package mover

import (
	"os"
	"path/filepath"
	"testing"
)

// surveyFixture builds:
//
//	root/a.bin            100 bytes
//	root/sub/b.bin         50 bytes
//	root/sub/deep/c.bin    25 bytes
//	root/link -> a.bin
func surveyFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel string, size int) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.bin", 100)
	write("sub/b.bin", 50)
	write("sub/deep/c.bin", 25)
	if err := os.Symlink(filepath.Join(root, "a.bin"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSurveyTotalsMatchTree(t *testing.T) {
	root := surveyFixture(t)
	res, err := Survey(root, SurveyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.LogicalBytes != 175 {
		t.Errorf("LogicalBytes = %d, want 175", res.LogicalBytes)
	}
	if res.Root.SizeBytes != res.LogicalBytes {
		t.Errorf("root.SizeBytes = %d, want %d (tree must roll up to the total)",
			res.Root.SizeBytes, res.LogicalBytes)
	}
	if res.FileCount != 3 || res.DirCount != 3 || res.SymlinkCount != 1 {
		t.Errorf("counts = %d/%d/%d, want 3/3/1", res.FileCount, res.DirCount, res.SymlinkCount)
	}
	if res.Truncated {
		t.Error("default options must not truncate this small tree")
	}
}

func TestSurveyDoesNotFollowSymlinks(t *testing.T) {
	root := surveyFixture(t)
	res, err := Survey(root, SurveyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Root.Children {
		if c.Name == "link" {
			if c.Kind != "symlink" || c.SizeBytes != 0 || len(c.Children) != 0 {
				t.Errorf("symlink node must be a leaf with zero size, got %+v", c)
			}
			return
		}
	}
	t.Error("symlink node missing from root children")
}

func TestSurveyDepthLimitAggregates(t *testing.T) {
	root := surveyFixture(t)
	res, err := Survey(root, SurveyOptions{MaxDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Error("MaxDepth 1 must truncate this tree")
	}
	// Sizes stay exact: the total is unchanged and every byte is either
	// recorded on a node or aggregated in other_bytes exactly once.
	if res.Root.SizeBytes != 175 || res.LogicalBytes != 175 {
		t.Errorf("sizes must stay exact under aggregation: root=%d total=%d",
			res.Root.SizeBytes, res.LogicalBytes)
	}
	var accounted int64
	var sum func(n *TreeNode)
	sum = func(n *TreeNode) {
		if n.Kind != "directory" {
			accounted += n.SizeBytes
		}
		accounted += n.OtherBytes
		for _, c := range n.Children {
			sum(c)
		}
	}
	sum(res.Root)
	if accounted != 175 {
		t.Errorf("recorded + aggregated = %d, want 175 (no double counting)", accounted)
	}
}

func TestSurveyNodeCapAggregates(t *testing.T) {
	root := surveyFixture(t)
	// Cap of 2 nodes: root + one child; everything else aggregates.
	res, err := Survey(root, SurveyOptions{MaxDepth: 10, MaxNodes: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Error("MaxNodes 2 must truncate this tree")
	}
	if res.Root.SizeBytes != 175 {
		t.Errorf("root.SizeBytes = %d, want 175 under node cap", res.Root.SizeBytes)
	}
	count := 0
	var walk func(n *TreeNode)
	walk = func(n *TreeNode) {
		count++
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(res.Root)
	if count > 2 {
		t.Errorf("recorded %d nodes, cap was 2", count)
	}
}

func TestSurveySingleFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "one.bin")
	if err := os.WriteFile(p, make([]byte, 42), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Survey(p, SurveyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Root.Kind != "file" || res.Root.SizeBytes != 42 || res.LogicalBytes != 42 {
		t.Errorf("single-file survey wrong: %+v", res.Root)
	}
	if res.FileCount != 1 {
		t.Errorf("FileCount = %d, want 1", res.FileCount)
	}
}

func TestSurveyMissingRoot(t *testing.T) {
	if _, err := Survey(filepath.Join(t.TempDir(), "nope"), SurveyOptions{}); err == nil {
		t.Fatal("expected error for missing root")
	}
}

func TestSurveyChildrenSortedBySize(t *testing.T) {
	root := surveyFixture(t)
	res, err := Survey(root, SurveyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	children := res.Root.Children
	for i := 1; i < len(children); i++ {
		if children[i-1].SizeBytes < children[i].SizeBytes {
			t.Errorf("children not sorted by size desc: %+v", children)
			break
		}
	}
}

func TestLogicalSize(t *testing.T) {
	root := surveyFixture(t)
	if got := LogicalSize(root); got != 175 {
		t.Errorf("LogicalSize = %d, want 175", got)
	}
	if got := LogicalSize(filepath.Join(root, "link")); got != 0 {
		t.Errorf("LogicalSize of a symlink = %d, want 0 (never followed)", got)
	}
}
