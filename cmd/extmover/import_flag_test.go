package main

import (
	"bytes"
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
