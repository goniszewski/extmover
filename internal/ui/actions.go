package ui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/registry"
)

// pathAction is one safe, read-only navigation action on the selected
// registry entry: it only launches Finder/pbcopy and never moves, repairs,
// deletes, or rewrites an entry.
type pathAction int

const (
	actRevealSource pathAction = iota
	actRevealDest
	actOpenDest
	actCopySource
	actCopyDest
	actOpenVolume
)

// openBin and pbcopyBin are pinned absolute paths: actions never resolve
// through $PATH and never run through a shell.
const (
	openBin   = "/usr/bin/open"
	pbcopyBin = "/usr/bin/pbcopy"
)

func (a pathAction) String() string {
	switch a {
	case actRevealSource:
		return "reveal_source"
	case actRevealDest:
		return "reveal_dest"
	case actOpenDest:
		return "open_dest"
	case actCopySource:
		return "copy_source"
	case actCopyDest:
		return "copy_dest"
	case actOpenVolume:
		return "open_volume"
	}
	return "unknown"
}

func (a pathAction) successLabel() string {
	switch a {
	case actRevealSource:
		return "Revealed source in Finder"
	case actRevealDest:
		return "Revealed destination in Finder"
	case actOpenDest:
		return "Opened destination in Finder"
	case actCopySource:
		return "Copied source path"
	case actCopyDest:
		return "Copied destination path"
	case actOpenVolume:
		return "Opened destination volume"
	}
	return "Done"
}

// resolveAction validates, at action time, that the entry state supports act
// and returns the target path the action should run against. Existence is
// only required where the action itself needs it: revealing/opening the
// destination needs a reachable external copy, revealing the source needs
// the link itself (a broken symlink is still revealable), and copying a
// path is exactly how a missing item gets diagnosed, so it never checks the
// filesystem.
func resolveAction(a pathAction, e *registry.Entry, vols []disks.Volume) (string, error) {
	if e == nil {
		return "", fmt.Errorf("no entry selected")
	}
	switch a {
	case actRevealSource:
		if e.Source == "" {
			return "", fmt.Errorf("entry has no source path")
		}
		if _, err := os.Lstat(e.Source); err != nil {
			return "", fmt.Errorf("source is missing: %s", e.Source)
		}
		return e.Source, nil
	case actRevealDest, actOpenDest:
		if e.ExternalPath == "" {
			return "", fmt.Errorf("entry has no destination path")
		}
		if _, err := os.Stat(e.ExternalPath); err != nil {
			for _, v := range vols {
				if v.UUID == e.DiskUUID {
					return "", fmt.Errorf("destination is missing on the disk: %s", e.ExternalPath)
				}
			}
			return "", fmt.Errorf("destination offline — disk not mounted")
		}
		return e.ExternalPath, nil
	case actCopySource:
		if e.Source == "" {
			return "", fmt.Errorf("entry has no source path")
		}
		return e.Source, nil
	case actCopyDest:
		if e.ExternalPath == "" {
			return "", fmt.Errorf("entry has no destination path")
		}
		return e.ExternalPath, nil
	case actOpenVolume:
		for _, v := range vols {
			if v.UUID == e.DiskUUID {
				return v.MountPoint, nil
			}
		}
		if e.DiskName != "" {
			return "", fmt.Errorf("disk %q is not mounted", e.DiskName)
		}
		return "", fmt.Errorf("disk %s is not mounted", e.DiskUUID)
	}
	return "", fmt.Errorf("unknown action")
}

// commandFor builds the exec command for an already-validated target. The
// path is passed as a single argv element — spaces and Unicode travel
// verbatim, nothing is interpolated or quoted through a shell.
func commandFor(a pathAction, target string) *exec.Cmd {
	switch a {
	case actRevealSource, actRevealDest:
		return exec.Command(openBin, "-R", target)
	case actOpenDest, actOpenVolume:
		return exec.Command(openBin, target)
	case actCopySource, actCopyDest:
		cmd := exec.Command(pbcopyBin)
		cmd.Stdin = strings.NewReader(target)
		return cmd
	}
	return exec.Command(openBin, target)
}

// runPathAction re-resolves mounted volumes so validation sees the disk
// state at action time (not at list load), then validates and launches.
func runPathAction(a pathAction, e *registry.Entry) error {
	vols, err := disks.ListExternal()
	if err != nil {
		vols = nil
	}
	target, err := resolveAction(a, e, vols)
	if err != nil {
		return err
	}
	cmd := commandFor(a, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s: %s", a.successLabel(), msg)
	}
	return nil
}

// runActionCmd wraps an action as a bubbletea Cmd so the UI stays
// responsive and the table selection is never touched while it runs.
func runActionCmd(a pathAction, e *registry.Entry) tea.Cmd {
	return func() tea.Msg {
		if e == nil {
			return pathActionDoneMsg{action: a, err: fmt.Errorf("no entry selected")}
		}
		return pathActionDoneMsg{action: a, err: runPathAction(a, e)}
	}
}
