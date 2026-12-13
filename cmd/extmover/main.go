package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/disks"
	"extmover/internal/mover"
	"extmover/internal/registry"
	"extmover/internal/scanner"
	"extmover/internal/ui"
)

func main() {
	if len(os.Args) < 2 {
		runTUI()
		return
	}
	switch os.Args[1] {
	case "list":
		cmdList(os.Args[2:])
	case "move":
		cmdMove(os.Args[2:])
	case "restore":
		cmdRestore(os.Args[2:])
	case "repair":
		cmdRepair(os.Args[2:])
	case "import":
		cmdImport(os.Args[2:])
	case "disks":
		cmdDisks(os.Args[2:])
	case "recover":
		cmdRecover(os.Args[2:])
	case "doctor":
		cmdDoctor(os.Args[2:])
	case "service":
		cmdService(os.Args[2:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func runTUI() {
	app := ui.NewApp()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx))
	app.Connect(ctx, p.Send)
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	fs.Parse(args)

	reg, err := registry.Load()
	die(err)

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		die(enc.Encode(reg.Entries))
		return
	}

	vols, _ := disks.ListExternal()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SOURCE\tDISK\tSIZE\tSTATUS")
	for _, e := range reg.Entries {
		status := "OK"
		if _, err := os.Stat(e.ExternalPath); err != nil {
			status = "OFFLINE"
			for _, v := range vols {
				if v.UUID == e.DiskUUID {
					status = "BROKEN"
					break
				}
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Source, e.DiskName, humanBytes(e.SizeBytes), status)
	}
	w.Flush()
}

func cmdMove(args []string) {
	fs := flag.NewFlagSet("move", flag.ExitOnError)
	toDisk := fs.String("to", "", "disk name or UUID")
	fs.Parse(sourceLast(args))

	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover move <source> [--to <disk>]")
		os.Exit(1)
	}
	src := expandHome(fs.Arg(0))
	abs, err := filepath.Abs(src)
	die(err)

	vols, err := disks.ListExternal()
	die(err)
	if len(vols) == 0 {
		die(fmt.Errorf("no external disks mounted"))
	}

	var vol disks.Volume
	if *toDisk != "" {
		found := false
		for _, v := range vols {
			if strings.EqualFold(v.Name, *toDisk) || v.UUID == *toDisk {
				vol = v
				found = true
				break
			}
		}
		if !found {
			die(fmt.Errorf("disk %q not found", *toDisk))
		}
	} else {
		// use default or first
		reg, err := registry.Load()
		die(err)
		if reg.DefaultDiskUUID != "" {
			for _, v := range vols {
				if v.UUID == reg.DefaultDiskUUID {
					vol = v
					break
				}
			}
		}
		if vol.MountPoint == "" {
			vol = vols[0]
		}
	}

	dst := filepath.Join(vol.MountPoint, "extmover", filepath.Base(abs))
	fmt.Printf("Moving %s → %s\n", abs, dst)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	entry, err := mover.MoveManaged(mover.MoveOptions{
		Context:     ctx,
		Source:      abs,
		Destination: dst,
		DiskUUID:    vol.UUID,
		DiskName:    vol.Name,
		ProgressFn:  func(line string) { fmt.Println(line) },
	})
	die(err)

	fmt.Printf("Done. Registry updated. Original retained at %q.\n", entry.RecoveryPath)
}

func cmdRestore(args []string) {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	keep := fs.Bool("keep", false, "keep external copy after restore")
	fs.Parse(sourceLast(args))
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover restore <source> [--keep]")
		os.Exit(1)
	}
	src := expandHome(fs.Arg(0))
	abs, _ := filepath.Abs(src)

	reg, err := registry.Load()
	die(err)
	e := mover.FindManaged(reg, abs)
	if e == nil {
		die(fmt.Errorf("no registry entry for %s", abs))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	die(mover.RestoreManaged(mover.RestoreOptions{
		Context:    ctx,
		Entry:      e,
		KeepCopy:   *keep,
		ProgressFn: func(line string) { fmt.Println(line) },
	}))
	fmt.Printf("Restored. External copy retained at %q.\n", e.ExternalPath)
}

func cmdRepair(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover repair <source>")
		os.Exit(1)
	}
	abs, _ := filepath.Abs(expandHome(args[0]))
	reg, err := registry.Load()
	die(err)
	e := mover.FindManaged(reg, abs)
	if e == nil {
		die(fmt.Errorf("no registry entry for %s", abs))
	}
	vols, _ := disks.ListExternal()
	// find current mount point for the disk
	var mountPoint string
	for _, v := range vols {
		if v.UUID == e.DiskUUID {
			mountPoint = v.MountPoint
			break
		}
	}
	die(mover.RepairManaged(e, mountPoint))
	fmt.Println("Repaired.")
}

func cmdImport(args []string) {
	roots := args
	if len(roots) == 0 {
		roots = scanner.DefaultRoots()
	}
	vols, err := disks.ListExternal()
	die(err)
	reg, err := registry.Load()
	die(err)
	candidates, err := scanner.Scan(roots, vols, reg)
	die(err)
	if len(candidates) == 0 {
		fmt.Println("No unregistered external symlinks found.")
		return
	}
	added := 0
	_, err = registry.Update(func(latest *registry.Registry) error {
		for _, c := range candidates {
			if latest.FindBySource(c.Source) != nil {
				continue
			}
			target, err := os.Readlink(c.Source)
			if err != nil {
				return fmt.Errorf("candidate %q changed since scanning; retry import", c.Source)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(c.Source), target)
			}
			if filepath.Clean(target) != c.ExternalPath {
				return fmt.Errorf("candidate %q changed target since scanning; retry import", c.Source)
			}
			latest.Add(&registry.Entry{Source: c.Source, ExternalPath: c.ExternalPath,
				DiskUUID: c.DiskUUID, DiskName: c.DiskName, Imported: true})
			added++
		}
		return nil
	})
	die(err)
	fmt.Printf("Imported %d entries.\n", added)
}

func cmdDisks(args []string) {
	fs := flag.NewFlagSet("disks", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	fs.Parse(args)

	vols, err := disks.ListExternal()
	die(err)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		die(enc.Encode(vols))
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tMOUNT\tFREE\tTOTAL")
	for _, v := range vols {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", v.Name, v.MountPoint, humanBytes(v.FreeBytes), humanBytes(v.TotalBytes))
	}
	w.Flush()
}

func cmdRecover(args []string) {
	switch {
	case len(args) == 2 && args[0] == "--apply":
		phase, err := mover.Recover(args[1])
		die(err)
		fmt.Printf("%s: %s. No recovery copies were deleted.\n", args[1], phase)
	case len(args) == 0 || (len(args) == 1 && args[0] == "--json"):
		txs, err := mover.Transactions()
		die(err)
		if len(args) == 1 {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			die(enc.Encode(txs))
		} else if len(txs) == 0 {
			fmt.Println("No recorded transactions.")
		} else {
			for _, t := range txs {
				fmt.Printf("%s %s %s: %q -> %q\n", t.ID, t.Kind, t.Phase, t.Entry.Source, t.Entry.ExternalPath)
				fmt.Printf("  staging: %q; original backup: %q\n", t.Staged, t.Entry.RecoveryPath)
			}
		}
	default:
		die(fmt.Errorf("usage: extmover recover [--json | --apply transaction-id]"))
	}
}

// Go's flag parser stops at the first positional argument. Keep the
// documented path-first form working alongside flags-first and --.
func sourceLast(args []string) []string {
	if len(args) > 1 && !strings.HasPrefix(args[0], "-") {
		return append(append([]string{}, args[1:]...), args[0])
	}
	return args
}

func cmdDoctor(args []string) {
	reg, err := registry.Load()
	die(err)
	vols, _ := disks.ListExternal()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "STATUS\tSOURCE\tEXTERNAL")
	for _, e := range reg.Entries {
		fi, err := os.Lstat(e.Source)
		isLink := err == nil && fi.Mode()&os.ModeSymlink != 0
		targetMatches := false
		if isLink {
			target, err := os.Readlink(e.Source)
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(e.Source), target)
			}
			targetMatches = err == nil && filepath.Clean(target) == filepath.Clean(e.ExternalPath)
		}
		_, extErr := os.Stat(e.ExternalPath)
		extOK := extErr == nil

		status := "OK"
		switch {
		case !isLink && fi != nil:
			status = "SOURCE-REPLACED"
		case !isLink && !extOK:
			status = "BROKEN"
		case !isLink:
			status = "BROKEN-SYMLINK"
		case !targetMatches:
			status = "UNEXPECTED-TARGET"
		case !extOK:
			diskMounted := false
			for _, v := range vols {
				if v.UUID == e.DiskUUID {
					diskMounted = true
					break
				}
			}
			if diskMounted {
				status = "BROKEN-EXT"
			} else {
				status = "OFFLINE"
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", status, e.Source, e.ExternalPath)
	}
	w.Flush()
}

func cmdService(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover service install|uninstall")
		os.Exit(1)
	}
	switch args[0] {
	case "install":
		die(installFinderService())
	case "uninstall":
		die(uninstallFinderService())
	default:
		fmt.Fprintf(os.Stderr, "unknown service command: %s\n", args[0])
		os.Exit(1)
	}
}

func installFinderService() error {
	home, _ := os.UserHomeDir()
	servicesDir := filepath.Join(home, "Library", "Services")
	wf := filepath.Join(servicesDir, "Move to External.workflow")
	contents := filepath.Join(wf, "Contents")

	if err := os.MkdirAll(contents, 0o755); err != nil {
		return err
	}

	binary, _ := os.Executable()

	infoPlist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>NSServices</key>
    <array>
        <dict>
            <key>NSMenuItem</key>
            <dict>
                <key>default</key>
                <string>Move to External</string>
            </dict>
            <key>NSMessage</key>
            <string>runWorkflowAsService</string>
        </dict>
    </array>
</dict>
</plist>`

	docWflow := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>AMApplicationBuild</key><string>521.1</string>
    <key>AMApplicationVersion</key><string>2.10</string>
    <key>AMDocumentSpecificationVersion</key><integer>2</integer>
    <key>actions</key>
    <array>
        <dict>
            <key>action</key>
            <dict>
                <key>ActionBundlePath</key>
                <string>/System/Library/Automator/Run Shell Script.action</string>
                <key>ActionName</key><string>Run Shell Script</string>
                <key>ActionParameters</key>
                <dict>
                    <key>COMMAND_STRING</key>
                    <string>for f in "$@"; do
    if ! %s move -- "$f"; then
        osascript -e 'display notification "Move stopped. Open extmover recover in Terminal." with title "extmover"'
        exit 1
    fi
done
osascript -e 'display notification "Move complete. Originals retained." with title "extmover"'</string>
                    <key>CheckedForUserDefaultShell</key><true/>
                    <key>inputMethod</key><integer>1</integer>
                    <key>shell</key><string>/bin/zsh</string>
                    <key>source</key><string></string>
                </dict>
                <key>AMAccepts</key>
                <dict>
                    <key>Container</key><string>List</string>
                    <key>Optional</key><true/>
                    <key>Types</key>
                    <array><string>com.apple.cocoa.path</string></array>
                </dict>
            </dict>
        </dict>
    </array>
    <key>workflowMetaData</key>
    <dict>
        <key>serviceInputTypeIdentifier</key>
        <string>com.apple.Automator.fileSystemObject</string>
        <key>serviceOutputTypeIdentifier</key>
        <string>com.apple.Automator.nothing</string>
        <key>serviceProcessesInput</key><integer>0</integer>
        <key>NSMenuItem</key>
        <dict><key>default</key><string>Move to External</string></dict>
    </dict>
</dict>
</plist>`, xmlText(shellQuote(binary)))

	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(infoPlist), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(contents, "document.wflow"), []byte(docWflow), 0o644); err != nil {
		return err
	}
	fmt.Printf("Installed: %s\n", wf)
	fmt.Println("Reload Finder to activate: killall Finder")
	return nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func xmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func uninstallFinderService() error {
	home, _ := os.UserHomeDir()
	wf := filepath.Join(home, "Library", "Services", "Move to External.workflow")
	if err := os.RemoveAll(wf); err != nil {
		return err
	}
	fmt.Println("Uninstalled Finder Quick Action.")
	return nil
}

func printUsage() {
	fmt.Print(`extmover — track files moved to external disks via symlinks

Usage:
  extmover                    open TUI
  extmover list [--json]      list tracked entries
  extmover move <src> [--to <disk>]  move to external
  extmover restore <src> [--keep]    restore to original
  extmover repair <src>       fix broken symlink
  extmover import [<root>...] scan for existing symlinks
  extmover disks [--json]     list external disks
  extmover doctor             verify all entries
  extmover recover [--json | --apply ID]  inspect or reconcile transactions
  extmover service install|uninstall  manage Finder Quick Action
`)
}

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%cB", float64(b)/float64(div), "KMGTPE"[exp])
}
