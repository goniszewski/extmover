package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCommandUsageCoversDispatchedCommands pins the --help map against the
// commands main actually dispatches: it reads main.go's source, extracts
// the switch cases, and asserts every dispatched command has a usage line.
// A new command added to main without a commandUsage entry fails here.
func TestCommandUsageCoversDispatchedCommands(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	// Dispatch cases in main are the ones whose body passes os.Args[2:]
	// to the command runner; other switches in the file (backend names,
	// profile subcommands, service verbs) must not match.
	re := regexp.MustCompile(`case "([a-z]+)":\s*\n\s*\w+\(os\.Args\[2:\]\)`)
	var dispatched []string
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		dispatched = append(dispatched, m[1])
	}
	if len(dispatched) == 0 {
		t.Fatal("no command cases found in main.go — regex drifted?")
	}
	for _, cmd := range dispatched {
		if _, ok := commandUsage[cmd]; !ok {
			t.Errorf("command %q is dispatched in main but has no --help usage line", cmd)
		}
	}
}

// TestHelpFlag pins the uniform per-command help intercept.
func TestHelpFlag(t *testing.T) {
	usage, ok := helpFlag("move", []string{"src", "--help"})
	if !ok || !strings.HasPrefix(usage, "usage: extmover move") {
		t.Errorf("helpFlag(move, [src --help]) = %q, %v", usage, ok)
	}
	if _, ok := helpFlag("move", []string{"src", "--dry-run"}); ok {
		t.Error("helpFlag fired without a help flag")
	}
	if _, ok := helpFlag("nosuchcommand", []string{"--help"}); ok {
		t.Error("helpFlag fired for an undispatched command")
	}
	if _, ok := helpFlag("move", []string{"-h"}); !ok {
		t.Error("helpFlag did not fire for -h")
	}
}

// TestReadCommandsRefuseStrayArguments pins that the read commands no
// longer silently ignore stray positionals or unknown flags.
func TestReadCommandsRefuseStrayArguments(t *testing.T) {
	inTempHome(t)
	pinVolumes(t, nil)

	commands := []struct {
		name string
		run  func(w *bytes.Buffer, args []string) int
	}{
		{"status", func(w *bytes.Buffer, args []string) int { return runStatus(w, args) }},
		{"list", func(w *bytes.Buffer, args []string) int { return runList(w, args) }},
		{"disks", func(w *bytes.Buffer, args []string) int { return runDisks(w, args) }},
		{"version", func(w *bytes.Buffer, args []string) int { return runVersion(w, args) }},
		{"presets", func(w *bytes.Buffer, args []string) int { return runPresets(w, args) }},
		{"monitor", func(w *bytes.Buffer, args []string) int { return runMonitor(w, args) }},
		{"doctor", func(w *bytes.Buffer, args []string) int { return runDoctor(w, args) }},
	}
	for _, c := range commands {
		for _, args := range [][]string{{"stray"}, {"--bogus"}} {
			var buf bytes.Buffer
			if code := c.run(&buf, args); code != 1 {
				t.Errorf("%s(%v) exit = %d, want 1 (stray arguments must be refused, not ignored)", c.name, args, code)
			}
		}
	}
}
