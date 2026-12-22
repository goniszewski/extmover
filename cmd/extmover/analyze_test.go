package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/contract"
	"extmover/internal/mover"
)

// analyzeFixture builds a known tree:
//
//	root/a.bin            100 bytes
//	root/sub/b.bin         50 bytes
//	root/sub/deep/c.bin    25 bytes
//	root/link -> a.bin   (symlink, not followed)
func analyzeFixture(t *testing.T) string {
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

func runAnalyzeJSON(t *testing.T, args ...string) analyzePayload {
	t.Helper()
	var out bytes.Buffer
	if code := runAnalyze(&out, args); code != 0 {
		t.Fatalf("runAnalyze exit code %d, output:\n%s", code, out.String())
	}
	cmd, payload, err := contract.DecodeEnvelope(out.Bytes())
	if err != nil {
		t.Fatalf("DecodeEnvelope: %v", err)
	}
	if cmd != "analyze" {
		t.Fatalf("cmd = %q, want analyze", cmd)
	}
	var p analyzePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		t.Fatalf("payload decode: %v", err)
	}
	return p
}

func TestAnalyzeJSONTree(t *testing.T) {
	root := analyzeFixture(t)
	p := runAnalyzeJSON(t, root, "--json")

	if p.Path != root {
		t.Errorf("path = %q, want %q", p.Path, root)
	}
	if p.LogicalBytes != 175 {
		t.Errorf("logical_bytes = %d, want 175 (symlink not followed)", p.LogicalBytes)
	}
	if p.FileCount != 3 || p.DirCount != 3 || p.SymlinkCount != 1 {
		t.Errorf("counts = %d/%d/%d, want 3/3/1", p.FileCount, p.DirCount, p.SymlinkCount)
	}
	if p.Tree == nil || p.Tree.Kind != "directory" {
		t.Fatalf("tree root missing or wrong kind: %+v", p.Tree)
	}
	if p.Tree.SizeBytes != 175 {
		t.Errorf("tree root size = %d, want 175 (must equal logical_bytes)", p.Tree.SizeBytes)
	}

	byName := map[string]*mover.TreeNode{}
	for _, c := range p.Tree.Children {
		byName[c.Name] = c
	}
	if byName["a.bin"].SizeBytes != 100 || byName["a.bin"].Kind != "file" {
		t.Errorf("a.bin node wrong: %+v", byName["a.bin"])
	}
	if byName["link"].Kind != "symlink" || byName["link"].SizeBytes != 0 {
		t.Errorf("link must be a zero-size symlink node, got %+v", byName["link"])
	}
	sub := byName["sub"]
	if sub == nil || sub.SizeBytes != 75 {
		t.Fatalf("sub node wrong: %+v", sub)
	}
	var deep *mover.TreeNode
	for _, c := range sub.Children {
		if c.Name == "deep" {
			deep = c
		}
	}
	if deep == nil || deep.SizeBytes != 25 || len(deep.Children) != 1 || deep.Children[0].Name != "c.bin" {
		t.Errorf("deep nesting wrong: %+v", sub.Children)
	}
}

func TestAnalyzeFlagsBeforeAndAfterPath(t *testing.T) {
	root := analyzeFixture(t)
	for _, args := range [][]string{
		{root, "--json"},
		{"--json", root},
		{"--json", "--depth", "2", root},
		{root, "--depth=2", "--json"},
	} {
		p := runAnalyzeJSON(t, args...)
		if p.LogicalBytes != 175 {
			t.Errorf("args %v: logical_bytes = %d, want 175", args, p.LogicalBytes)
		}
	}
}

func TestAnalyzeDepthAggregatesButKeepsSizesExact(t *testing.T) {
	root := analyzeFixture(t)
	p := runAnalyzeJSON(t, root, "--json", "--depth", "1")

	if !p.Truncated {
		t.Error("depth 1 must mark the survey truncated")
	}
	if p.LogicalBytes != 175 {
		t.Errorf("logical_bytes = %d, want 175 (aggregation must not lose sizes)", p.LogicalBytes)
	}
	// Sum of leaf-recorded sizes plus other_bytes must equal the total.
	var total int64
	var sum func(n *mover.TreeNode)
	sum = func(n *mover.TreeNode) {
		if n.Kind != "directory" {
			total += n.SizeBytes
		}
		total += n.OtherBytes
		for _, c := range n.Children {
			sum(c)
		}
	}
	sum(p.Tree)
	if total != 175 {
		t.Errorf("recorded + aggregated sizes = %d, want 175", total)
	}
}

func TestAnalyzeMissingPath(t *testing.T) {
	var out bytes.Buffer
	code := runAnalyze(&out, []string{filepath.Join(t.TempDir(), "nope"), "--json"})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 for missing path", code)
	}
}

func TestAnalyzeTextOutput(t *testing.T) {
	root := analyzeFixture(t)
	var out bytes.Buffer
	if code := runAnalyze(&out, []string{root}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	text := out.String()
	for _, want := range []string{"100B", "175B", "a.bin", "sub", "Total:"} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
}

func TestParseAnalyzeArgsErrors(t *testing.T) {
	cases := [][]string{
		{},                        // missing path
		{"--bogus", "x"},          // unknown option
		{"--json", "--json", "x"}, // duplicate flag
		{"--depth"},               // missing value
		{"--depth", "0", "x"},     // invalid depth
		{"a", "b"},                // two paths
	}
	for _, args := range cases {
		if _, err := parseAnalyzeArgs(args); err == nil {
			t.Errorf("parseAnalyzeArgs(%v) succeeded, want error", args)
		}
	}
}
