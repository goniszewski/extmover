package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestCompletionsDoNotOfferRejectedFlags pins that the generated completion
// scripts never offer --json for commands that reject it — completing to a
// command that exits 1 is worse than no completion. import takes roots, not
// options; service, completion and help take no --json either.
func TestCompletionsDoNotOfferRejectedFlags(t *testing.T) {
	var bash, zsh, fish bytes.Buffer
	if code := runCompletion(&bash, []string{"bash"}); code != 0 {
		t.Fatal(code)
	}
	if code := runCompletion(&zsh, []string{"zsh"}); code != 0 {
		t.Fatal(code)
	}
	if code := runCompletion(&fish, []string{"fish"}); code != 0 {
		t.Fatal(code)
	}

	// bash: import must not share the --json group with the commands that
	// implement it.
	if strings.Contains(bash.String(), "import|list|status|disks|doctor|version") {
		t.Error("bash completion still groups import with the --json commands")
	}
	// zsh: the catch-all fallback must not offer --json.
	if strings.Contains(zsh.String(), "*)\n            _arguments '--json") {
		t.Error("zsh catch-all fallback still offers --json for every command")
	}
	// fish: no unconditional global --json line.
	for _, line := range strings.Split(fish.String(), "\n") {
		if strings.HasPrefix(line, "complete -c extmover -l json") {
			t.Errorf("fish global --json line offers the flag for every command: %q", line)
		}
	}

	// Positive control: doctor really implements --json now, so all three
	// shells must still offer it there.
	if !strings.Contains(bash.String(), "list|status|disks|doctor|version") {
		t.Error("bash completion lost the --json group for commands that implement it")
	}
	if !strings.Contains(fish.String(), "__fish_seen_subcommand_from list status move plan undo verify history restore repair disks presets analyze monitor doctor version") {
		t.Error("fish completion lost the scoped --json rule")
	}
	if strings.Contains(fish.String(), "monitor doctor version profile") {
		t.Error("fish completion still groups profile into the broad --json rule")
	}
	// fish: profile diff rejects --json, so the profile-scoped rule must
	// exclude it (fresh-review finding F21).
	if !strings.Contains(fish.String(), "__fish_seen_subcommand_from profile; and not __fish_seen_subcommand_from diff") {
		t.Error("fish completion offers --json for profile diff, which rejects it")
	}
}
