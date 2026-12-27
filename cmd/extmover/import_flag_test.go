package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"extmover/internal/registry"
)

// TestImportRefusesFlagArguments: `import --help` used to walk a root
// literally named --help (finding nothing, exit 0). An argument that begins
// with `-` is now refused with the usage line and exit 1, and nothing is
// walked or registered.
func TestImportRefusesFlagArguments(t *testing.T) {
	inTempHome(t)

	var buf bytes.Buffer
	var code int
	stderr := captureStderr(t, func() {
		code = runImport(&buf, []string{"--help"})
	})
	if code != 1 {
		t.Fatalf("import exit = %d, want 1; output:\n%s", code, buf.String())
	}
	if !strings.Contains(stderr, "usage: extmover import") {
		t.Fatalf("stderr %q does not carry the usage line", stderr)
	}
	if buf.String() != "" {
		t.Fatalf("import must walk nothing on refusal, output:\n%s", buf.String())
	}
	reg, err := registry.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Entries) != 0 {
		t.Fatalf("import must not register entries on refusal: %+v", reg.Entries)
	}
}

// TestImportAcceptsDoubleDashMarker pins that import honors the conventional
// -- end-of-options marker (fresh-review finding F21): it used to refuse
// the marker itself as an option, so roots whose names begin with a dash
// could not be passed at all.
func TestImportAcceptsDoubleDashMarker(t *testing.T) {
	inTempHome(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "-dashroot"), 0o755); err != nil {
		t.Fatal(err)
	}
	prevDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevDir) })

	// Without the marker the dash-root is refused as an option.
	var buf bytes.Buffer
	if code := runImport(&buf, []string{"-dashroot"}); code != 1 {
		t.Errorf("import of a dash-root without -- exit = %d, want 1", code)
	}
	// With the marker it is accepted as a root (the scan itself may find
	// nothing to import; the parse must not refuse).
	buf.Reset()
	if code := runImport(&buf, []string{"--", "-dashroot"}); code != 0 {
		t.Errorf("import -- <dash-root> exit = %d, want 0; output:\n%s", code, buf.String())
	}
}
