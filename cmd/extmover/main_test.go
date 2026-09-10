package main

import "testing"

func TestParseMoveArgsAcceptsToBeforeOrAfterSource(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "before", args: []string{"--to", "mac_mini_ext", "/tmp/source"}},
		{name: "after", args: []string{"/tmp/source", "--to", "mac_mini_ext"}},
		{name: "equals before", args: []string{"--to=mac_mini_ext", "/tmp/source"}},
		{name: "equals after", args: []string{"/tmp/source", "--to=mac_mini_ext"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source, disk, err := parseMoveArgs(tt.args)
			if err != nil {
				t.Fatalf("parseMoveArgs() error = %v", err)
			}
			if source != "/tmp/source" || disk != "mac_mini_ext" {
				t.Fatalf("parseMoveArgs() = (%q, %q), want (%q, %q)", source, disk, "/tmp/source", "mac_mini_ext")
			}
		})
	}
}

func TestParseMoveArgsRejectsInvalidInput(t *testing.T) {
	tests := [][]string{
		{},
		{"--to"},
		{"--unknown", "/tmp/source"},
		{"/tmp/one", "/tmp/two"},
		{"/tmp/source", "--to", "one", "--to=two"},
	}
	for _, args := range tests {
		if _, _, err := parseMoveArgs(args); err == nil {
			t.Fatalf("parseMoveArgs(%q) returned no error", args)
		}
	}
}
