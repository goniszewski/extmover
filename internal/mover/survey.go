package mover

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// TreeNode is one node of a directory survey produced by Survey. Sizes are
// logical (sum of regular-file sizes); symlinks are never followed, matching
// surveyTree's semantics in plan.go.
type TreeNode struct {
	Name      string      `json:"name"`
	Path      string      `json:"path"`
	Kind      string      `json:"kind"` // directory|file|symlink|other
	SizeBytes int64       `json:"size_bytes"`
	Children  []*TreeNode `json:"children,omitempty"`
	// OtherBytes and OtherCount aggregate children that were not recorded
	// (depth limit or node cap reached); the GUI renders them as an
	// "everything else" segment.
	OtherBytes int64 `json:"other_bytes,omitempty"`
	OtherCount int64 `json:"other_count,omitempty"`
}

// SurveyOptions bounds a Survey. Zero values select the defaults.
type SurveyOptions struct {
	// MaxDepth is how many levels below the root are recorded as nodes.
	// Deeper entries still contribute to sizes but are aggregated into
	// their parent's OtherBytes/OtherCount. Default: 3.
	MaxDepth int
	// MaxNodes caps the total number of recorded nodes; beyond the cap,
	// entries are aggregated like the depth limit. Default: 50000.
	MaxNodes int
}

// SurveyResult is the outcome of a Survey: the recorded tree plus totals
// for the whole walked tree (including aggregated parts).
type SurveyResult struct {
	Root         *TreeNode
	LogicalBytes int64
	FileCount    int64
	DirCount     int64
	SymlinkCount int64
	OtherCount   int64
	// Truncated reports that some entries were aggregated instead of
	// recorded (depth limit or node cap).
	Truncated bool
	// Errs lists bounded walk failures (unreadable directories), at most
	// five, mirroring surveyTree's reporting bound.
	Errs []string
}

const (
	defaultSurveyDepth = 3
	defaultSurveyNodes = 50000
	surveyMaxErrs      = 5
)

// Survey walks root without following symlinks and builds a size-annotated
// tree for the "what's taking space?" views. It shares surveyTree's walk
// semantics (logical sizes, symlink counts, no following) but, unlike
// surveyTree, it does not open every regular file for readability — a
// survey is informational and must stay fast on large caches. The full
// tree is always walked so sizes are exact; MaxDepth and MaxNodes only
// bound what is recorded as nodes.
func Survey(root string, opts SurveyOptions) (*SurveyResult, error) {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = defaultSurveyDepth
	}
	if opts.MaxNodes <= 0 {
		opts.MaxNodes = defaultSurveyNodes
	}
	root = filepath.Clean(root)
	fi, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}

	res := &SurveyResult{}
	rootNode := &TreeNode{
		Name: filepath.Base(root),
		Path: root,
		Kind: kindOf(fi),
	}
	res.Root = rootNode
	if rootNode.Kind != "directory" {
		// A survey of a single file or symlink is just that node.
		rootNode.SizeBytes = sizeOf(fi)
		countNode(res, rootNode.Kind, sizeOf(fi))
		return res, nil
	}
	countNode(res, rootNode.Kind, 0) // the root directory itself

	// dirs maps a recorded directory path to its node so walk callbacks
	// can attach children without searching.
	dirs := map[string]*TreeNode{root: rootNode}
	nodes := 1
	depthOf := func(path string) int {
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return 0
		}
		return strings.Count(rel, string(filepath.Separator)) + 1
	}

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			boundErr(res, path, err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			boundErr(res, path, err)
			return nil
		}
		kind := kindOf(info)
		size := sizeOf(info)
		countNode(res, kind, size)

		parentPath := filepath.Dir(path)
		parent, recorded := dirs[parentPath]
		depth := depthOf(path)
		if !recorded || depth > opts.MaxDepth || nodes >= opts.MaxNodes {
			// Aggregate into the nearest recorded ancestor. When the
			// parent itself was not recorded (deep tree), walk up until
			// a recorded directory is found; sizes still roll up exactly
			// because every ancestor's SizeBytes is incremented below.
			for {
				parentPath = filepath.Dir(parentPath)
				if parentPath == root || parentPath == "." || parentPath == string(filepath.Separator) {
					parent = dirs[root]
					break
				}
				if p, ok := dirs[parentPath]; ok {
					parent = p
					break
				}
			}
			if parent == nil {
				parent = rootNode
			}
			parent.OtherBytes += size
			parent.OtherCount++
			res.Truncated = true
			// The walk continues into aggregated directories so every
			// descendant's size still rolls up exactly once into a
			// recorded ancestor.
			return nil
		}

		node := &TreeNode{
			Name:      filepath.Base(path),
			Path:      path,
			Kind:      kind,
			SizeBytes: size,
		}
		parent.Children = append(parent.Children, node)
		nodes++
		if kind == "directory" {
			dirs[path] = node
		}
		return nil
	})
	if err != nil {
		boundErr(res, root, err)
	}

	// Roll sizes up: every recorded node's SizeBytes is its own size plus
	// its recorded children's and its aggregated OtherBytes. Because the
	// walk visited parents before children, a single reverse pass over the
	// recorded nodes in walk order is not directly available; instead
	// accumulate bottom-up recursively.
	rollup(rootNode)
	sortChildren(rootNode)
	return res, nil
}

// rollup sets each directory node's SizeBytes to the sum of its subtree
// (recorded children plus aggregated other), bottom-up.
func rollup(n *TreeNode) int64 {
	if n.Kind != "directory" {
		return n.SizeBytes
	}
	total := n.OtherBytes
	for _, c := range n.Children {
		total += rollup(c)
	}
	n.SizeBytes = total
	return total
}

// sortChildren orders children by size (largest first), then name, so both
// the text report and the treemap show the biggest consumers first.
func sortChildren(n *TreeNode) {
	sort.Slice(n.Children, func(i, j int) bool {
		if n.Children[i].SizeBytes != n.Children[j].SizeBytes {
			return n.Children[i].SizeBytes > n.Children[j].SizeBytes
		}
		return n.Children[i].Name < n.Children[j].Name
	})
	for _, c := range n.Children {
		sortChildren(c)
	}
}

// kindOf classifies a node the same way surveyTree does.
func kindOf(info os.FileInfo) string {
	switch {
	case info.Mode().IsRegular():
		return "file"
	case info.IsDir():
		return "directory"
	case info.Mode()&fs.ModeSymlink != 0:
		return "symlink"
	default:
		return "other"
	}
}

// sizeOf returns the logical size contribution of a node: regular files
// contribute their size; everything else (including symlinks, which are
// never followed) contributes zero.
func sizeOf(info os.FileInfo) int64 {
	if info.Mode().IsRegular() {
		return info.Size()
	}
	return 0
}

// countNode adds one walked node to the result totals.
func countNode(res *SurveyResult, kind string, size int64) {
	res.LogicalBytes += size
	switch kind {
	case "file":
		res.FileCount++
	case "directory":
		res.DirCount++
	case "symlink":
		res.SymlinkCount++
	default:
		res.OtherCount++
	}
}

// boundErr records a walk failure, bounded like surveyTree's.
func boundErr(res *SurveyResult, path string, err error) {
	if len(res.Errs) < surveyMaxErrs {
		res.Errs = append(res.Errs, path+": "+err.Error())
	}
}

// LogicalSize walks root without following symlinks and returns the sum of
// regular-file sizes. It shares surveyTree's size semantics but skips the
// per-file readability open(), so it stays fast on large caches; use it
// when only the total matters (e.g. preset size badges).
func LogicalSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
