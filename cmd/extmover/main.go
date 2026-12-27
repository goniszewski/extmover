package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"path/filepath"
	"runtime"
	"sort"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"extmover/internal/contract"
	"extmover/internal/disks"
	"extmover/internal/journal"
	"extmover/internal/monitor"
	"extmover/internal/mover"
	"extmover/internal/planner"
	"extmover/internal/presets"
	"extmover/internal/profiles"
	"extmover/internal/registry"
	"extmover/internal/repair"
	"extmover/internal/scanner"
	"extmover/internal/status"
	"extmover/internal/ui"
)

// Build metadata, stamped by the Makefile via
// -ldflags "-X main.cliVersion=... -X main.buildCommit=...". Hand builds
// keep truthful development values instead of pretending to be released.
var (
	cliVersion  = "dev"
	buildCommit = "unknown"
)

// listExternal is a seam so tests can pin the mounted-volume list.
var listExternal = disks.ListExternal

// Mover entry-point seams, replaceable in tests to capture the options each
// command passes (notably the cancellation context) without running a real
// operation.
var (
	moverMove    = mover.Move
	moverRestore = mover.Restore
	moverUndo    = mover.Undo
)

// interruptContext mirrors the plan command's SIGINT handling for the
// mutating commands: the first SIGINT (Ctrl-C) or SIGTERM cancels the
// context — the engine stops at the next safe phase boundary and cleans
// up its staging — and default signal handling is restored so a second
// signal kills the process outright. SIGTERM matters because the macOS
// app terminates CLI children with SIGTERM on cancel/timeout: without
// handling it, Go's default action kills the process mid-copy with no
// cleanup, bypassing the entire safe-boundary machinery. ADR-0001
// intended exactly this wiring; without it Ctrl-C hard killed the
// process mid-copy and stranded staging with no cleanup.
func interruptContext() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// interrupted reports a SIGINT-cancelled operation and returns 130, the
// conventional SIGINT exit code (matching the plan command). In JSON mode
// it emits an error-member envelope so machine consumers see the
// interruption too. The envelope carries admissible: false because the
// strict write-contract decoders require that member — without it the
// macOS app failed to decode the envelope at all and reported a
// confusing "no envelope" error instead of the interruption (fresh-review
// finding F21). The engine only honors cancellation before publishing,
// so an interrupted operation never left a half-published state.
func interrupted(w io.Writer, cmd string, asJSON bool, err error) int {
	if asJSON {
		payload := map[string]any{
			"error":      "interrupted: " + err.Error(),
			"admissible": false,
		}
		if writeErr := contract.Write(w, cmd, payload); writeErr != nil {
			fmt.Fprintln(os.Stderr, "error:", writeErr)
		}
	} else {
		fmt.Fprintf(os.Stderr, "%s: interrupted — stopped at a safe boundary before publishing; partial copies were cleaned up\n", cmd)
	}
	return 130
}

// internalVolume is a seam so tests can pin the internal-storage read.
var internalVolume = disks.Internal

// Monitor constructor seams so tests can pin the backend selection.
var (
	monitorNew     = monitor.New
	monitorNewAuto = monitor.NewAuto
)

// journalEvent appends a lifecycle record to the journal after the
// operation it describes has already completed. It delegates to
// journal.Event, the single enforcement point of the journal failure
// contract shared by the CLI, the TUI, and the Finder Quick Action: a
// journal failure is never the operation's failure — the command still
// exits with its normal code, and the loss of the record is reported on
// stderr only.
func journalEvent(rec journal.Record) {
	journal.Event(rec)
}

func main() {
	if len(os.Args) < 2 {
		runTUI()
		return
	}
	// Uniform per-command help: `extmover <command> --help` prints that
	// command's usage line and exits 0, as the README promises. Without
	// this intercept each command's own parser treated --help differently
	// (unknown option, flag-package defaults, or exit 2).
	if usage, ok := helpFlag(os.Args[1], os.Args[2:]); ok {
		fmt.Println(usage)
		return
	}
	switch os.Args[1] {
	case "list":
		cmdList(os.Args[2:])
	case "status":
		os.Exit(runStatus(os.Stdout, os.Args[2:]))
	case "move":
		os.Exit(runMove(os.Stdout, os.Args[2:]))
	case "plan":
		os.Exit(runPlan(os.Stdout, os.Args[2:]))
	case "undo":
		os.Exit(runUndo(os.Stdout, os.Args[2:]))
	case "verify":
		os.Exit(runVerify(os.Stdout, os.Args[2:]))
	case "history":
		os.Exit(runHistory(os.Stdout, os.Args[2:]))
	case "restore":
		os.Exit(runRestore(os.Stdout, os.Args[2:]))
	case "repair":
		os.Exit(runRepair(os.Stdout, os.Args[2:]))
	case "import":
		os.Exit(runImport(os.Stdout, os.Args[2:]))
	case "disks":
		cmdDisks(os.Args[2:])
	case "presets":
		os.Exit(runPresets(os.Stdout, os.Args[2:]))
	case "analyze":
		os.Exit(runAnalyze(os.Stdout, os.Args[2:]))
	case "profile":
		os.Exit(runProfile(os.Stdout, os.Args[2:]))
	case "completion":
		os.Exit(runCompletion(os.Stdout, os.Args[2:]))
	case "monitor":
		os.Exit(runMonitor(os.Stdout, os.Args[2:]))
	case "doctor":
		cmdDoctor(os.Args[2:])
	case "version":
		cmdVersion(os.Args[2:])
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
	p := tea.NewProgram(app, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// listPayload is the "list" command's part of the v1 JSON contract. The
// entry objects keep the registry's snake_case keys unchanged.
type listPayload struct {
	Entries []*registry.Entry `json:"entries"`
}

// disksPayload is the "disks" command's part of the v1 JSON contract.
// Internal is additive: the Mac's internal storage (never a move target),
// omitted by older CLIs and ignored by older consumers.
type disksPayload struct {
	Disks    []disks.Volume `json:"disks"`
	Internal *disks.Volume  `json:"internal,omitempty"`
}

// versionPayload is the "version" command's part of the v1 JSON contract;
// the contract version itself travels in the envelope's "v" field.
type versionPayload struct {
	CLIVersion  string `json:"cli_version"`
	GoVersion   string `json:"go_version"`
	Arch        string `json:"arch"`
	BuildCommit string `json:"build_commit"`
}

// statusPayload is the "status" command's part of the v1 JSON contract: the
// shared live read model (internal/status) plus per-status counts.
type statusPayload struct {
	Entries []status.Entry `json:"entries"`
	Summary status.Summary `json:"summary"`
}

// movePayload is the "move" command's part of the v1 JSON contract. With
// --dry-run it carries the side-effect-free plan; after an actual move it
// records what was moved. Error carries a plan refusal or resolution
// failure (unknown disk, no disks mounted); Admissible mirrors whether the
// move may proceed / did proceed.
type movePayload struct {
	DryRun         bool          `json:"dry_run"`
	Admissible     bool          `json:"admissible"`
	Error          string        `json:"error,omitempty"`
	Source         string        `json:"source,omitempty"`
	Destination    string        `json:"destination,omitempty"`
	Disk           *disks.Volume `json:"disk,omitempty"`
	Plan           *mover.Plan   `json:"plan,omitempty"`
	ReclaimWarning string        `json:"reclaim_warning,omitempty"`
}

// undoPayload is the "undo" command's part of the v1 JSON contract. It
// mirrors movePayload: with --dry-run it carries the side-effect-free
// reverse plan; after an actual undo it records what was reversed. Error
// carries a plan refusal, a commit-time refusal (a newer move registered
// while the copy ran, a target that changed mid-flight), or a resolution
// failure.
type undoPayload struct {
	DryRun      bool            `json:"dry_run"`
	Admissible  bool            `json:"admissible"`
	Error       string          `json:"error,omitempty"`
	EntryID     string          `json:"entry_id,omitempty"`
	Source      string          `json:"source,omitempty"`
	Destination string          `json:"destination,omitempty"`
	Plan        *mover.UndoPlan `json:"plan,omitempty"`
	// KeptCopy, set on a completed undo, reports whether the external
	// copy was actually retained (drift detected or removal failed)
	// rather than deleted — the outcome, not a request echo (undo has
	// no --keep flag, so a retained copy used to be invisible to
	// envelope consumers entirely).
	KeptCopy *bool `json:"kept_copy,omitempty"`
	// Warnings carries the engine's non-fatal warnings (a retained
	// external copy, a skipped cleanup) that used to go only to stderr.
	Warnings []string `json:"warnings,omitempty"`
}

func cmdList(args []string) {
	os.Exit(runList(os.Stdout, args))
}

// cliStatusLabel maps the shared classifier's five states to the labels the
// CLI prints. list and doctor both print through it, so the two commands
// cannot disagree about what an entry is called.
func cliStatusLabel(s status.Status) string {
	switch s {
	case status.StatusOK:
		return "OK"
	case status.StatusOffline:
		return "OFFLINE"
	case status.StatusBrokenSymlink:
		return "BROKEN-SYMLINK"
	case status.StatusBrokenExterna:
		return "BROKEN-EXT"
	case status.StatusBrokenBoth:
		return "BROKEN"
	default:
		return "BROKEN"
	}
}

func cliRecoveryLabel(base string, recovery *status.MoveRecovery) string {
	if recovery != nil {
		return recovery.Label() + " (link: " + base + ")"
	}
	return base
}

func runList(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover list [--json]")
		return 1
	}

	reg, err := registry.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if *asJSON {
		if err := contract.Write(w, "list", listPayload{Entries: reg.Entries}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	vols, _ := listExternal()
	entries, _ := status.EvaluateAll(reg, vols)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tDISK\tSIZE\tSTATUS")
	for _, e := range entries {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Source, e.DiskName, humanBytes(e.RecordedSizeBytes), cliRecoveryLabel(cliStatusLabel(e.Status), e.MoveRecovery))
	}
	tw.Flush()
	return 0
}

// runStatus prints the shared live read model for every registry entry and
// always exits 0 (unlike doctor, it is a read model, not a gate): the
// per-entry status and summary carry the verdict.
func runStatus(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover status [--json]")
		return 1
	}

	reg, err := registry.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	vols, _ := listExternal()
	entries, summary := status.EvaluateAll(reg, vols)

	if *asJSON {
		if err := contract.Write(w, "status", statusPayload{Entries: entries, Summary: summary}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tSOURCE\tDISK\tMOUNTED")
	for _, e := range entries {
		mounted := "no"
		if e.DiskMounted {
			mounted = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cliRecoveryLabel(cliStatusLabel(e.Status), e.MoveRecovery), e.Source, e.DiskName, mounted)
		for _, warning := range e.Warnings {
			fmt.Fprintf(tw, "  ! %s\n", warning)
		}
	}
	tw.Flush()
	return 0
}

// moveFlags carries the parsed `move` command line.
type moveFlags struct {
	source       string
	toDisk       string
	dryRun       bool
	asJSON       bool
	progressJSON bool
}

// runMove performs the move command and returns the process exit code.
// Dry-run never writes: it resolves the destination exactly as the actual
// move would and reports the shared preflight's verdict.
func runMove(w io.Writer, args []string) int {
	mf, err := parseMoveArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover move <source> [--to <disk>] [--dry-run] [--json] [--progress-json]")
		return 1
	}

	src := expandHome(mf.source)
	abs, err := filepath.Abs(src)
	if err != nil {
		return moveError(w, &mf, err)
	}

	vols, err := listExternal()
	if err != nil {
		return moveError(w, &mf, err)
	}
	if len(vols) == 0 {
		return moveError(w, &mf, fmt.Errorf("no external disks mounted"))
	}

	vol, err := selectMoveVolume(vols, mf.toDisk)
	if err != nil {
		return moveError(w, &mf, err)
	}

	dst := filepath.Join(vol.MountPoint, "extmover", filepath.Base(abs))

	if mf.dryRun {
		return runMoveDryRun(w, mf, abs, dst, vol)
	}

	if !mf.asJSON {
		fmt.Fprintf(w, "Moving %s → %s\n", abs, dst)
	}

	// Destination low-space warning: informational only. It is emitted from
	// the shared preflight plan right before the first write, on stderr so
	// the JSON envelope on stdout stays parseable. The move itself is
	// unaffected; the hard capacity refusal lives in the plan.
	reg, _ := registry.Load()
	warnVol := vol
	ctx, stop := interruptContext()
	defer stop()
	entry, err := moverMove(mover.MoveOptions{
		Context:     ctx,
		Source:      abs,
		Destination: dst,
		DiskUUID:    vol.UUID,
		DiskName:    vol.Name,
		ProgressFn: func(line string) {
			if !mf.asJSON {
				fmt.Fprintln(w, line)
			}
		},
		ProgressCallback: func(ev mover.ProgressEvent) {
			if mf.progressJSON {
				// Emit NDJSON progress event to stderr so stdout stays
				// clean for the final JSON envelope.
				if b, err := json.Marshal(ev); err == nil {
					fmt.Fprintln(os.Stderr, string(b))
				}
			}
		},
		OnPlan: func(plan mover.Plan) {
			if line, warn := lowSpaceMoveWarning(reg, &warnVol, plan); warn {
				fmt.Fprintln(os.Stderr, "warning: "+line)
			}
		},
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return interrupted(w, "move", mf.asJSON, err)
		}
		return moveError(w, &mf, err)
	}

	journalEvent(journal.Record{
		Event:        journal.Move,
		EntryID:      entry.ID,
		Source:       entry.Source,
		ExternalPath: entry.ExternalPath,
	})

	if mf.asJSON {
		v := vol
		if err := contract.Write(w, "move", movePayload{
			DryRun:         false,
			Admissible:     true,
			Source:         entry.Source,
			Destination:    entry.ExternalPath,
			ReclaimWarning: entry.ReclaimWarning,
			Disk:           &v,
		}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	if entry.ReclaimWarning != "" {
		fmt.Fprintln(os.Stderr, "warning:", entry.ReclaimWarning)
	}
	fmt.Fprintln(w, "Done. Registry updated.")
	return 0
}

// lowSpaceMoveWarning renders the CLI's pre-move low-space warning: the
// projected free space after this move, against the destination volume's
// configured threshold. Disabled volumes and healthy projections produce no
// warning. The warning is informational — it never refuses the move; the
// plan's own volume_capacity check is the refusal path.
func lowSpaceMoveWarning(reg *registry.Registry, vol *disks.Volume, plan mover.Plan) (string, bool) {
	if vol == nil {
		return "", false
	}
	t := reg.EffectiveLowSpace(vol.UUID)
	if t.Disabled {
		return "", false
	}
	projected := disks.ProjectedFree(vol, plan.LogicalBytes)
	if projected >= t.Bytes {
		return "", false
	}
	return fmt.Sprintf("low space on %s: ~%s free after this move, below the %s warning threshold",
		vol.Name, humanBytes(projected), humanBytes(t.Bytes)), true
}

// runMoveDryRun plans the move without performing any part of it and
// returns 1 when the plan is inadmissible (the JSON envelope is still
// written first, so callers always get the full verdict).
func runMoveDryRun(w io.Writer, mf moveFlags, abs, dst string, vol disks.Volume) int {
	plan := mover.PlanMove(mover.PlanOptions{Source: abs, Destination: dst, Volume: vol})
	v := vol
	payload := movePayload{
		DryRun:      true,
		Admissible:  plan.Admissible,
		Source:      abs,
		Destination: dst,
		Disk:        &v,
		Plan:        &plan,
	}
	if mf.asJSON {
		if err := contract.Write(w, "move", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		writeMovePlanText(w, payload)
	}
	if !plan.Admissible {
		fmt.Fprintln(os.Stderr, "move: plan is not admissible")
		return 1
	}
	return 0
}

// moveError reports a move failure and returns exit code 1: as an
// error-member envelope in JSON mode, or the historic "error:" line on
// stderr otherwise. A preflight refusal carries the full failed plan in the
// envelope.
func moveError(w io.Writer, mf *moveFlags, err error) int {
	if mf.asJSON {
		payload := movePayload{
			DryRun:     mf.dryRun,
			Admissible: false,
			Error:      err.Error(),
			Source:     mf.source,
		}
		var pe *mover.PlanError
		if errors.As(err, &pe) {
			plan := pe.Plan
			payload.Source = plan.Source
			payload.Destination = plan.Destination
			payload.Plan = &plan
		}
		if writeErr := contract.Write(w, "move", payload); writeErr != nil {
			fmt.Fprintln(os.Stderr, "error:", writeErr)
		}
		return 1
	}
	fmt.Fprintln(os.Stderr, "error:", err)
	return 1
}

func writeMovePlanText(w io.Writer, p movePayload) {
	fmt.Fprintf(w, "Move plan (dry run, nothing written)\n")
	fmt.Fprintf(w, "  source:       %s\n", p.Source)
	fmt.Fprintf(w, "  destination:  %s\n", p.Destination)
	fmt.Fprintf(w, "  disk:         %s (%s)\n", p.Disk.Name, p.Disk.MountPoint)
	fmt.Fprintf(w, "  logical size: %s in %d files, %d dirs, %d symlinks\n",
		humanBytes(p.Plan.LogicalBytes), p.Plan.FileCount, p.Plan.DirCount, p.Plan.SymlinkCount)
	fmt.Fprintf(w, "  admissible:   %v\n", p.Plan.Admissible)
	for _, c := range p.Plan.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		line := fmt.Sprintf("  [%s] %s", mark, c.Name)
		if c.Detail != "" {
			line += ": " + c.Detail
		}
		fmt.Fprintln(w, line)
	}
	for _, warning := range p.Plan.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", warning)
	}
}

// selectMoveVolume resolves the destination volume: an explicit --to (name
// or UUID, case-insensitive name), else the registry default, else the
// first mounted external.
func selectMoveVolume(vols []disks.Volume, toDisk string) (disks.Volume, error) {
	if toDisk != "" {
		for _, v := range vols {
			if strings.EqualFold(v.Name, toDisk) || v.UUID == toDisk {
				return v, nil
			}
		}
		return disks.Volume{}, fmt.Errorf("disk %q not found", toDisk)
	}
	reg, _ := registry.Load()
	if reg.DefaultDiskUUID != "" {
		for _, v := range vols {
			if v.UUID == reg.DefaultDiskUUID {
				return v, nil
			}
		}
	}
	return vols[0], nil
}

func parseMoveArgs(args []string) (moveFlags, error) {
	var mf moveFlags
	fs := flag.NewFlagSet("move", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&mf.toDisk, "to", "", "disk name or UUID")
	fs.BoolVar(&mf.dryRun, "dry-run", false, "plan the move without performing it")
	fs.BoolVar(&mf.asJSON, "json", false, "output JSON")
	fs.BoolVar(&mf.progressJSON, "progress-json", false, "emit NDJSON progress events to stderr")

	// The standard flag package stops at the first positional argument.
	// Extract the supported flags so both `move --to Disk source` and the
	// documented `move source --to Disk` form work.
	var flagArgs, positionals []string
	seen := map[string]bool{}
	seenFlag := func(name string) error {
		if seen[name] {
			return fmt.Errorf("option --%s specified more than once", name)
		}
		seen[name] = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--to" || arg == "-to":
			if err := seenFlag("to"); err != nil {
				return mf, err
			}
			if i+1 >= len(args) {
				return mf, fmt.Errorf("missing value for %s", arg)
			}
			flagArgs = append(flagArgs, arg, args[i+1])
			i++
		case strings.HasPrefix(arg, "--to=") || strings.HasPrefix(arg, "-to="):
			if err := seenFlag("to"); err != nil {
				return mf, err
			}
			flagArgs = append(flagArgs, arg)
		case arg == "--dry-run" || arg == "-dry-run" || arg == "--json" || arg == "-json" ||
			arg == "--progress-json" || arg == "-progress-json" ||
			strings.HasPrefix(arg, "--dry-run=") || strings.HasPrefix(arg, "-dry-run=") ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json=") ||
			strings.HasPrefix(arg, "--progress-json=") || strings.HasPrefix(arg, "-progress-json="):
			name := strings.TrimLeft(arg, "-")
			if err := seenFlag(name); err != nil {
				return mf, err
			}
			flagArgs = append(flagArgs, "--"+name)
		case strings.HasPrefix(arg, "-"):
			return mf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return mf, err
	}
	if len(positionals) == 0 {
		return mf, fmt.Errorf("missing source")
	}
	if len(positionals) > 1 {
		return mf, fmt.Errorf("expected one source, got %d", len(positionals))
	}
	mf.source = positionals[0]
	return mf, nil
}

// undoFlags carries the parsed `undo` command line. Undo takes no path
// argument: it always targets the single latest move in the registry.
type undoFlags struct {
	dryRun       bool
	apply        bool
	asJSON       bool
	progressJSON bool
}

// runUndo reverses the most recent completed move and returns the process
// exit code. --dry-run plans without writing; --apply (or no flag, matching
// move/restore) performs it.
func runUndo(w io.Writer, args []string) int {
	uf, err := parseUndoArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover undo [--dry-run|--apply] [--json] [--progress-json]")
		return 1
	}

	reg, err := registry.Load()
	if err != nil {
		return undoError(w, &uf, nil, err)
	}

	e := reg.Latest()
	if e == nil {
		if uf.asJSON {
			if err := contract.Write(w, "undo", undoPayload{DryRun: uf.dryRun, Admissible: false,
				Error: "no tracked moves to undo"}); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			// Consistent with every other refusal in this CLI: the
			// request cannot be fulfilled, so the exit code is non-zero
			// (it used to be 0, which scripts gating on exit codes read
			// as success while the envelope carried an error).
			return 1
		}
		fmt.Fprintln(w, "Nothing to undo: the registry has no tracked moves.")
		return 1
	}

	plan := mover.PlanUndo(reg, e)
	if uf.dryRun {
		return runUndoDryRun(w, uf, e, plan)
	}
	if !plan.Admissible {
		return undoError(w, &uf, e, &mover.UndoPlanError{Plan: plan})
	}

	if !uf.asJSON {
		fmt.Fprintf(w, "Undoing move %s ← %s\n", e.Source, e.ExternalPath)
	}

	ctx, stop := interruptContext()
	defer stop()
	var warnings []string
	var outcome mover.OperationOutcome
	if err := moverUndo(mover.UndoOptions{
		Context: ctx,
		Entry:   e,
		ProgressFn: func(line string) {
			if !uf.asJSON {
				fmt.Fprintln(w, line)
			}
		},
		ProgressCallback: func(ev mover.ProgressEvent) {
			if uf.progressJSON {
				// Emit NDJSON progress event to stderr so stdout stays
				// clean for the final JSON envelope.
				if b, err := json.Marshal(ev); err == nil {
					fmt.Fprintln(os.Stderr, string(b))
				}
			}
		},
		// Engine warnings (a retained external copy, a skipped cleanup)
		// used to go only to stderr — invisible to envelope consumers.
		WarningFn: func(s string) { warnings = append(warnings, s) },
		Outcome:   &outcome,
	}); err != nil {
		if errors.Is(err, context.Canceled) {
			return interrupted(w, "undo", uf.asJSON, err)
		}
		return undoError(w, &uf, e, err)
	}

	journalEvent(journal.Record{
		Event:        journal.Undo,
		EntryID:      e.ID,
		Source:       e.Source,
		ExternalPath: e.ExternalPath,
	})

	if uf.asJSON {
		kept := outcome.ExternalRetained
		if err := contract.Write(w, "undo", undoPayload{
			DryRun:      false,
			Admissible:  true,
			EntryID:     e.ID,
			Source:      e.Source,
			Destination: e.ExternalPath,
			KeptCopy:    &kept,
			Warnings:    warnings,
		}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(w, "Undone. Registry updated.")
	return 0
}

// runUndoDryRun prints the reverse plan without performing any part of the
// undo; an inadmissible plan exits 1 (the envelope is still written first,
// so callers always get the full verdict).
func runUndoDryRun(w io.Writer, uf undoFlags, e *registry.Entry, plan mover.UndoPlan) int {
	payload := undoPayload{
		DryRun:      true,
		Admissible:  plan.Admissible,
		EntryID:     e.ID,
		Source:      plan.Source,
		Destination: plan.Destination,
		Plan:        &plan,
	}
	if uf.asJSON {
		if err := contract.Write(w, "undo", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		writeUndoPlanText(w, payload)
	}
	if !plan.Admissible {
		fmt.Fprintln(os.Stderr, "undo: plan is not admissible")
		return 1
	}
	return 0
}

// undoError reports an undo failure and returns exit code 1: as an
// error-member envelope in JSON mode, or the historic "error:" line on
// stderr otherwise. A preflight refusal carries the full reverse plan in
// the envelope.
func undoError(w io.Writer, uf *undoFlags, e *registry.Entry, err error) int {
	if uf.asJSON {
		payload := undoPayload{
			DryRun:     uf.dryRun,
			Admissible: false,
			Error:      err.Error(),
		}
		if e != nil {
			payload.EntryID = e.ID
			payload.Source = e.Source
			payload.Destination = e.ExternalPath
		}
		var pe *mover.UndoPlanError
		if errors.As(err, &pe) {
			plan := pe.Plan
			payload.Source = plan.Source
			payload.Destination = plan.Destination
			payload.Plan = &plan
		}
		if writeErr := contract.Write(w, "undo", payload); writeErr != nil {
			fmt.Fprintln(os.Stderr, "error:", writeErr)
		}
		return 1
	}
	fmt.Fprintln(os.Stderr, "error:", err)
	return 1
}

func writeUndoPlanText(w io.Writer, p undoPayload) {
	fmt.Fprintf(w, "Undo plan (dry run, nothing written)\n")
	fmt.Fprintf(w, "  original:     %s\n", p.Source)
	fmt.Fprintf(w, "  external:     %s\n", p.Destination)
	fmt.Fprintf(w, "  logical size: %s in %d files, %d dirs, %d symlinks\n",
		humanBytes(p.Plan.LogicalBytes), p.Plan.FileCount, p.Plan.DirCount, p.Plan.SymlinkCount)
	fmt.Fprintf(w, "  admissible:   %v\n", p.Plan.Admissible)
	for _, c := range p.Plan.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		line := fmt.Sprintf("  [%s] %s", mark, c.Name)
		if c.Detail != "" {
			line += ": " + c.Detail
		}
		fmt.Fprintln(w, line)
	}
	for _, warning := range p.Plan.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", warning)
	}
}

func parseUndoArgs(args []string) (undoFlags, error) {
	var uf undoFlags
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&uf.dryRun, "dry-run", false, "plan the undo without performing it")
	fs.BoolVar(&uf.apply, "apply", false, "perform the undo (the default without --dry-run)")
	fs.BoolVar(&uf.asJSON, "json", false, "output JSON")
	fs.BoolVar(&uf.progressJSON, "progress-json", false, "emit NDJSON progress events to stderr")
	if err := fs.Parse(args); err != nil {
		return uf, err
	}
	if fs.NArg() > 0 {
		return uf, fmt.Errorf("undo takes no path argument: it always reverses the latest move")
	}
	if uf.dryRun && uf.apply {
		return uf, fmt.Errorf("--dry-run and --apply are mutually exclusive")
	}
	return uf, nil
}

// planFlags carries the parsed `plan` command line.
type planFlags struct {
	toDisk string
	asJSON bool
	roots  []string
}

// planPayload is the "plan" command's part of the v1 JSON contract: the
// reclaimable-space planner's read model for the requested roots. complete
// is false when any path was unreadable or the scan was interrupted — the
// totals then undercount what is on disk. The command never moves, writes,
// or offers to start a move.
type planPayload struct {
	Complete    bool                  `json:"complete"`
	Roots       []string              `json:"roots"`
	Refused     []planner.RefusedRoot `json:"refused,omitempty"`
	Excluded    []planner.Exclusion   `json:"excluded,omitempty"`
	Unreadable  []planner.Unreadable  `json:"unreadable,omitempty"`
	Candidates  []planner.Candidate   `json:"candidates"`
	Destination *disks.Volume         `json:"destination,omitempty"`
	Totals      planner.Totals        `json:"totals"`
	Error       string                `json:"error,omitempty"`
}

// runPlan performs the plan command and returns the process exit code.
// The scan is strictly read-only; SIGINT stops it promptly and reports the
// partial results marked incomplete with exit code 130.
func runPlan(w io.Writer, args []string) int {
	pf, err := parsePlanArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover plan <root>... [--to <disk>] [--json]")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// The first SIGINT cancels the scan; stop() afterwards restores default
	// handling, so a second SIGINT kills the process outright.
	go func() {
		<-ctx.Done()
		stop()
	}()
	return runPlanContext(w, os.Stderr, pf, ctx)
}

// runPlanContext is the plan command's core: resolve the destination the
// same way move does, scan the roots through the planner, and report the
// read model — 130 when the scan was interrupted, 0 otherwise (per-root
// refusals and unreadable paths are itemized in the payload, not fatal).
func runPlanContext(w, errw io.Writer, pf planFlags, ctx context.Context) int {
	roots := make([]string, 0, len(pf.roots))
	for _, r := range pf.roots {
		roots = append(roots, expandHome(r))
	}

	vols, err := listExternal()
	if err != nil {
		return planError(w, errw, pf, err)
	}
	if len(vols) == 0 {
		return planError(w, errw, pf, fmt.Errorf("no external disks mounted"))
	}
	vol, err := selectMoveVolume(vols, pf.toDisk)
	if err != nil {
		return planError(w, errw, pf, err)
	}
	reg, err := registry.Load()
	if err != nil {
		return planError(w, errw, pf, err)
	}

	res, scanErr := planner.Scan(ctx, roots, planner.Options{
		Registry:    reg,
		Volumes:     vols,
		Destination: vol,
	})

	v := vol
	payload := planPayload{
		Complete:    res.Complete,
		Roots:       res.Roots,
		Refused:     res.Refused,
		Excluded:    res.Excluded,
		Unreadable:  res.Unreadable,
		Candidates:  res.Candidates,
		Destination: &v,
		Totals:      res.Totals,
	}
	if pf.asJSON {
		if err := contract.Write(w, "plan", payload); err != nil {
			fmt.Fprintln(errw, "error:", err)
			return 1
		}
	} else {
		writePlanText(w, payload)
	}
	if scanErr != nil {
		fmt.Fprintln(errw, "plan: interrupted — the scan stopped early and the results are partial")
		return 130
	}
	return 0
}

// planError reports a plan failure and returns exit code 1: as an
// error-member envelope in JSON mode, or the historic "error:" line on
// stderr otherwise.
func planError(w, errw io.Writer, pf planFlags, err error) int {
	if pf.asJSON {
		payload := planPayload{Complete: false, Error: err.Error()}
		if writeErr := contract.Write(w, "plan", payload); writeErr != nil {
			fmt.Fprintln(errw, "error:", writeErr)
		}
		return 1
	}
	fmt.Fprintln(errw, "error:", err)
	return 1
}

// writePlanText renders the plan for a human: one row per candidate with
// its sizes and move verdict, then exclusions, refusals, unreadable paths,
// and the totals over the selected set.
func writePlanText(w io.Writer, p planPayload) {
	fmt.Fprintln(w, "Reclaimable-space plan (read-only, nothing moved):")
	if p.Destination != nil {
		fmt.Fprintf(w, "  destination:  %s (%s), %s free\n",
			p.Destination.Name, p.Destination.MountPoint, humanBytes(p.Destination.FreeBytes))
	}
	if len(p.Candidates) == 0 {
		fmt.Fprintln(w, "  no candidates found.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  PATH\tLOGICAL\tRECLAIM\tFILES\tDIRS\tLINKS\tMOVE PLAN")
		for _, c := range p.Candidates {
			verdict := ""
			if c.Plan != nil {
				verdict = "admissible"
				if !c.Plan.Admissible {
					var failed []string
					for _, chk := range c.Plan.Checks {
						if !chk.OK {
							failed = append(failed, chk.Name)
						}
					}
					verdict = "refused: " + strings.Join(failed, ", ")
				}
			}
			note := ""
			if c.Incomplete {
				note = " (incomplete)"
			}
			fmt.Fprintf(tw, "  %s%s\t%s\t%s\t%d\t%d\t%d\t%s\n",
				c.Path, note, humanBytes(c.LogicalBytes), humanBytes(c.ReclaimedBytes),
				c.FileCount, c.DirCount, c.SymlinkCount, verdict)
		}
		tw.Flush()
	}
	for _, x := range p.Excluded {
		if x.Detail != "" {
			fmt.Fprintf(w, "  excluded (%s: %s): %s\n", x.Reason, x.Detail, x.Path)
		} else {
			fmt.Fprintf(w, "  excluded (%s): %s\n", x.Reason, x.Path)
		}
	}
	for _, r := range p.Refused {
		line := fmt.Sprintf("  refused (%s): %s", r.Reason, r.Path)
		if r.Detail != "" {
			line += ": " + r.Detail
		}
		fmt.Fprintln(w, line)
	}
	for _, u := range p.Unreadable {
		fmt.Fprintf(w, "  unreadable: %s (%s)\n", u.Path, u.Error)
	}
	if !p.Complete {
		fmt.Fprintf(w, "  ! totals are incomplete: %d unreadable path(s) are missing from them\n", len(p.Unreadable))
	}
	fmt.Fprintf(w, "  selected: %d candidate(s), %s logical, ~%s reclaimable\n",
		p.Totals.SelectedCount, humanBytes(p.Totals.LogicalBytes), humanBytes(p.Totals.ReclaimedBytes))
}

// parsePlanArgs accepts --to/--json before or after the root paths,
// mirroring the move command's flag handling.
func parsePlanArgs(args []string) (planFlags, error) {
	var pf planFlags
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&pf.toDisk, "to", "", "disk name or UUID")
	fs.BoolVar(&pf.asJSON, "json", false, "output JSON")

	var flagArgs, positionals []string
	seen := map[string]bool{}
	seenFlag := func(name string) error {
		if seen[name] {
			return fmt.Errorf("option --%s specified more than once", name)
		}
		seen[name] = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--to" || arg == "-to":
			if err := seenFlag("to"); err != nil {
				return pf, err
			}
			if i+1 >= len(args) {
				return pf, fmt.Errorf("missing value for %s", arg)
			}
			flagArgs = append(flagArgs, arg, args[i+1])
			i++
		case strings.HasPrefix(arg, "--to=") || strings.HasPrefix(arg, "-to="):
			if err := seenFlag("to"); err != nil {
				return pf, err
			}
			flagArgs = append(flagArgs, arg)
		case arg == "--json" || arg == "-json" ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json="):
			name := strings.TrimLeft(arg, "-")
			if err := seenFlag(name); err != nil {
				return pf, err
			}
			flagArgs = append(flagArgs, "--"+name)
		case strings.HasPrefix(arg, "-"):
			return pf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return pf, err
	}
	if len(positionals) == 0 {
		return pf, fmt.Errorf("missing root: give at least one folder to scan")
	}
	pf.roots = positionals
	return pf, nil
}

// verifyFlags carries the parsed `verify` command line.
type verifyFlags struct {
	source   string
	baseline bool
	asJSON   bool
}

// verifyPayload is the `verify` command's part of the v1 JSON contract. It
// embeds the shared verify result (internal/mover) plus command-level
// fields. `verifiable` is false when no manifest comparison happened at
// all — an entry with no stored manifest, or a source that is not tracked —
// and such envelopes always carry ok=false and a non-zero exit.
type verifyPayload struct {
	mover.VerifyResult
	BaselineWritten bool   `json:"baseline_written,omitempty"`
	FilesHashed     int    `json:"files_hashed,omitempty"`
	Error           string `json:"error,omitempty"`
}

// runVerify compares an entry's external copy against the manifest persisted
// at move time and returns the process exit code: 0 only when every node
// matches. --baseline writes the external copy's current state as the
// entry's manifest (the documented way to give pre-manifest entries a
// baseline); it never reports on integrity.
func runVerify(w io.Writer, args []string) int {
	vf, err := parseVerifyArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover verify <source> [--baseline] [--json]")
		return 1
	}

	src := expandHome(vf.source)
	abs, err := filepath.Abs(src)
	if err != nil {
		return verifyError(w, vf, newVerifyErrorPayload(err, vf.source, ""))
	}

	reg, err := registry.Load()
	if err != nil {
		return verifyError(w, vf, newVerifyErrorPayload(err, abs, ""))
	}
	e := reg.FindBySource(abs)
	if e == nil {
		return verifyError(w, vf, newVerifyErrorPayload(
			fmt.Errorf("no registry entry for %s", abs), abs, ""))
	}

	if vf.baseline {
		return runVerifyBaseline(w, vf, e)
	}

	res, err := mover.VerifyEntry(e)
	if err != nil {
		if errors.Is(err, mover.ErrNoStoredManifest) {
			// Unverifiable — reported as a failure, never as a pass. The
			// error string already carries the --baseline hint.
			payload := verifyPayload{Error: err.Error()}
			payload.VerifyResult = mover.VerifyResult{
				OK:           false,
				Verifiable:   false,
				Source:       e.Source,
				ExternalPath: e.ExternalPath,
			}
			if vf.asJSON {
				if writeErr := contract.Write(w, "verify", payload); writeErr != nil {
					fmt.Fprintln(os.Stderr, "error:", writeErr)
				}
				return 1
			}
			fmt.Fprintf(w, "UNVERIFIABLE %s\n", e.Source)
			fmt.Fprintf(w, "  external: %s\n", e.ExternalPath)
			fmt.Fprintf(w, "  %v\n", err)
			return 1
		}
		payload := verifyPayload{Error: err.Error()}
		payload.VerifyResult = res
		return verifyError(w, vf, payload)
	}

	if vf.asJSON {
		if err := contract.Write(w, "verify", verifyPayload{VerifyResult: res}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		writeVerifyText(w, res)
	}
	if !res.OK {
		fmt.Fprintf(os.Stderr, "verify: external copy does not match its manifest (%d changed, %d missing, %d unexpected)\n",
			len(res.Changed), len(res.Missing), len(res.Unexpected))
		return 1
	}
	return 0
}

// runVerifyBaseline writes a manifest of the external copy as it stands now
// and reports the baseline, not an integrity verdict.
func runVerifyBaseline(w io.Writer, vf verifyFlags, e *registry.Entry) int {
	stored, err := mover.WriteBaselineManifest(e)
	if err != nil {
		return verifyError(w, vf, newVerifyErrorPayload(err, e.Source, e.ExternalPath))
	}
	if vf.asJSON {
		payload := verifyPayload{
			BaselineWritten: true,
			FilesHashed:     countStoredFiles(stored),
		}
		payload.VerifyResult = mover.VerifyResult{
			OK:           true,
			Verifiable:   true,
			Source:       stored.Source,
			ExternalPath: stored.ExternalPath,
			ManifestPath: mover.ManifestPath(stored.EntryID),
			ManifestAt:   &stored.CreatedAt,
		}
		if err := contract.Write(w, "verify", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(w, "Baseline written: %s\n", mover.ManifestPath(stored.EntryID))
	n := countStoredFiles(stored)
	fmt.Fprintf(w, "  hashed %d file%s from %s\n", n, plural(n), stored.ExternalPath)
	fmt.Fprintln(w, "Future `extmover verify <source>` runs compare against this baseline.")
	return 0
}

// plural returns the plural suffix for a count of files.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// countStoredFiles counts the regular-file entries of a stored manifest.
func countStoredFiles(stored mover.StoredManifest) int {
	n := 0
	for _, me := range stored.Entries {
		if me.Kind == "file" {
			n++
		}
	}
	return n
}

// newVerifyErrorPayload builds the payload for a verify that failed before
// any comparison could happen.
func newVerifyErrorPayload(err error, source, externalPath string) verifyPayload {
	p := verifyPayload{Error: err.Error()}
	p.VerifyResult = mover.VerifyResult{OK: false, Source: source, ExternalPath: externalPath}
	return p
}

// verifyError reports a verify failure and returns exit code 1: as an
// error-member envelope in JSON mode, or the historic "error:" line on
// stderr otherwise.
func verifyError(w io.Writer, vf verifyFlags, payload verifyPayload) int {
	if payload.Error == "" {
		payload.Error = "verify failed"
	}
	payload.OK = false
	if vf.asJSON {
		if writeErr := contract.Write(w, "verify", payload); writeErr != nil {
			fmt.Fprintln(os.Stderr, "error:", writeErr)
		}
		return 1
	}
	fmt.Fprintln(os.Stderr, "error:", payload.Error)
	return 1
}

// writeVerifyText renders the per-file verdict: every changed, missing and
// unexpected path is named, not just a total.
func writeVerifyText(w io.Writer, res mover.VerifyResult) {
	fmt.Fprintf(w, "Verify %s\n", res.Source)
	fmt.Fprintf(w, "  external: %s\n", res.ExternalPath)
	if res.ManifestAt != nil {
		fmt.Fprintf(w, "  manifest: %s (written %s)\n", res.ManifestPath, res.ManifestAt.UTC().Format("2006-01-02 15:04:05 MST"))
	}
	for _, d := range res.Changed {
		fmt.Fprintf(w, "CHANGED %s\n", d.Path)
		for _, detail := range d.Details {
			fmt.Fprintf(w, "    %s\n", detail)
		}
	}
	for _, p := range res.Missing {
		fmt.Fprintf(w, "MISSING %s\n", p)
	}
	for _, p := range res.Unexpected {
		fmt.Fprintf(w, "UNEXPECTED %s\n", p)
	}
	if res.OK {
		fmt.Fprintf(w, "OK: %d files match the manifest\n", res.FilesMatched)
		return
	}
	fmt.Fprintf(w, "FAILED: %d files match; %d changed, %d missing, %d unexpected\n",
		res.FilesMatched, len(res.Changed), len(res.Missing), len(res.Unexpected))
}

// parseVerifyArgs accepts --json/--baseline before or after the source
// path, mirroring the move command's flag handling.
func parseVerifyArgs(args []string) (verifyFlags, error) {
	var vf verifyFlags
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&vf.baseline, "baseline", false, "record the external copy's current state as this entry's manifest")
	fs.BoolVar(&vf.asJSON, "json", false, "output JSON")

	// The standard flag package stops at the first positional argument;
	// extract the supported flags so `verify --json <src>` and the
	// documented `verify <src> --json` form both work.
	var flagArgs, positionals []string
	seen := map[string]bool{}
	seenFlag := func(name string) error {
		if seen[name] {
			return fmt.Errorf("option --%s specified more than once", name)
		}
		seen[name] = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--baseline" || arg == "-baseline" || arg == "--json" || arg == "-json" ||
			strings.HasPrefix(arg, "--baseline=") || strings.HasPrefix(arg, "-baseline=") ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json="):
			name := strings.TrimLeft(arg, "-")
			if err := seenFlag(name); err != nil {
				return vf, err
			}
			flagArgs = append(flagArgs, "--"+name)
		case strings.HasPrefix(arg, "-"):
			return vf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return vf, err
	}
	if len(positionals) == 0 {
		return vf, fmt.Errorf("missing source")
	}
	if len(positionals) > 1 {
		return vf, fmt.Errorf("expected one source, got %d", len(positionals))
	}
	vf.source = positionals[0]
	return vf, nil
}

// historyPayload is the "history" command's part of the v1 JSON contract:
// the journal records, oldest first.
type historyPayload struct {
	Events []journal.Record `json:"events"`
}

// historyFlags carries the parsed `history` command line.
type historyFlags struct {
	source string
	asJSON bool
}

// runHistory prints the lifecycle journal, optionally filtered to one
// source path. Like status it is a read model: it exits 0 even when the
// journal has no matching records, and 1 only when the journal itself
// cannot be read.
func runHistory(w io.Writer, args []string) int {
	hf, err := parseHistoryArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover history [<source>] [--json]")
		return 1
	}

	recs, err := journal.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if hf.source != "" {
		abs, err := filepath.Abs(expandHome(hf.source))
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		filtered := make([]journal.Record, 0, len(recs))
		for _, rec := range recs {
			if rec.Source == abs {
				filtered = append(filtered, rec)
			}
		}
		recs = filtered
	}

	if hf.asJSON {
		if recs == nil {
			recs = []journal.Record{}
		}
		if err := contract.Write(w, "history", historyPayload{Events: recs}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	if len(recs) == 0 {
		fmt.Fprintln(w, "No history: the journal has no matching records.")
		return 0
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TIME\tEVENT\tENTRY\tSOURCE\tDESTINATION")
	for _, rec := range recs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
			rec.At.Local().Format("2006-01-02 15:04:05"),
			rec.Event, rec.EntryID, rec.Source, rec.ExternalPath)
	}
	tw.Flush()
	return 0
}

// parseHistoryArgs accepts --json before or after the optional source path,
// mirroring the verify command's flag handling.
func parseHistoryArgs(args []string) (historyFlags, error) {
	var hf historyFlags
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&hf.asJSON, "json", false, "output JSON")

	// The standard flag package stops at the first positional argument;
	// extract the supported flags so `history --json <src>` and the
	// documented `history <src> --json` form both work.
	var flagArgs, positionals []string
	seen := map[string]bool{}
	seenFlag := func(name string) error {
		if seen[name] {
			return fmt.Errorf("option --%s specified more than once", name)
		}
		seen[name] = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--json" || arg == "-json" ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json="):
			if err := seenFlag("json"); err != nil {
				return hf, err
			}
			flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
		case strings.HasPrefix(arg, "-"):
			return hf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return hf, err
	}
	if len(positionals) > 1 {
		return hf, fmt.Errorf("expected at most one source path, got %d", len(positionals))
	}
	if len(positionals) == 1 {
		hf.source = positionals[0]
	}
	return hf, nil
}

// restoreFlags carries the parsed `restore` command line.
type restoreFlags struct {
	keep         bool
	source       string
	asJSON       bool
	progressJSON bool
}

// parseRestoreArgs accepts --keep before or after the source, the way
// parseMoveArgs has since e69dd57: the standard flag package stops at the
// first positional, but the documented form is `extmover restore <src>
// [--keep]`. Unknown options and extra positionals are refused.
func parseRestoreArgs(args []string) (restoreFlags, error) {
	var rf restoreFlags
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&rf.keep, "keep", false, "keep external copy after restore")
	fs.BoolVar(&rf.asJSON, "json", false, "output JSON")
	fs.BoolVar(&rf.progressJSON, "progress-json", false, "emit NDJSON progress events to stderr")

	var flagArgs, positionals []string
	seen := false
	seenKeep := func(arg string) error {
		if seen {
			return fmt.Errorf("option --keep specified more than once (%s)", arg)
		}
		seen = true
		return nil
	}
	seenJSON := false
	seenJSONFlag := func(arg string) error {
		if seenJSON {
			return fmt.Errorf("option --json specified more than once (%s)", arg)
		}
		seenJSON = true
		return nil
	}
	seenProgress := false
	seenProgressFlag := func(arg string) error {
		if seenProgress {
			return fmt.Errorf("option --progress-json specified more than once (%s)", arg)
		}
		seenProgress = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--keep" || arg == "-keep":
			if err := seenKeep(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--keep")
		case arg == "--json" || arg == "-json":
			if err := seenJSONFlag(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--json")
		case arg == "--progress-json" || arg == "-progress-json":
			if err := seenProgressFlag(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--progress-json")
		case strings.HasPrefix(arg, "--keep=") || strings.HasPrefix(arg, "-keep="):
			if err := seenKeep(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
		case strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json="):
			if err := seenJSONFlag(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
		case strings.HasPrefix(arg, "--progress-json=") || strings.HasPrefix(arg, "-progress-json="):
			if err := seenProgressFlag(arg); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
		case strings.HasPrefix(arg, "-"):
			return rf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return rf, err
	}
	if len(positionals) == 0 {
		return rf, fmt.Errorf("missing source")
	}
	if len(positionals) > 1 {
		return rf, fmt.Errorf("expected one source, got %d", len(positionals))
	}
	rf.source = positionals[0]
	return rf, nil
}

// restorePayload is the "restore" command's part of the v1 JSON contract.
// Additive tolerance applies: new fields may appear without bumping v.
type restorePayload struct {
	Admissible   bool     `json:"admissible"`
	Error        string   `json:"error,omitempty"`
	EntryID      string   `json:"entry_id,omitempty"`
	Source       string   `json:"source,omitempty"`
	ExternalPath string   `json:"external_path,omitempty"`
	KeptCopy     bool     `json:"kept_copy"`
	// Warnings carries the engine's non-fatal warnings (a retained
	// external copy, a skipped cleanup) that used to go only to stderr.
	Warnings []string `json:"warnings,omitempty"`
}

// runRestore copies the external copy back and untracks the entry, then
// records the restore in the journal — which is why the path's history
// outlives its registry entry.
func runRestore(w io.Writer, args []string) int {
	rf, err := parseRestoreArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover restore <source> [--keep] [--json] [--progress-json]")
		return 1
	}
	src := expandHome(rf.source)
	abs, _ := filepath.Abs(src)

	reg, err := registry.Load()
	if err != nil {
		if rf.asJSON {
			writeRestoreJSON(w, restorePayload{Admissible: false, Error: err.Error()})
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	e := reg.FindBySource(abs)
	if e == nil {
		err := fmt.Errorf("no registry entry for %s", abs)
		if rf.asJSON {
			writeRestoreJSON(w, restorePayload{Admissible: false, Error: err.Error()})
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	ctx, stop := interruptContext()
	defer stop()
	var warnings []string
	var outcome mover.OperationOutcome
	if err := moverRestore(mover.RestoreOptions{
		Context:  ctx,
		Entry:    e,
		KeepCopy: rf.keep,
		Untrack:  true,
		ProgressFn: func(line string) {
			if !rf.asJSON {
				fmt.Fprintln(w, line)
			}
		},
		ProgressCallback: func(ev mover.ProgressEvent) {
			if rf.progressJSON {
				// Emit NDJSON progress event to stderr so stdout stays
				// clean for the final JSON envelope.
				if b, err := json.Marshal(ev); err == nil {
					fmt.Fprintln(os.Stderr, string(b))
				}
			}
		},
		// Engine warnings (a retained external copy, a skipped cleanup)
		// used to go only to stderr — invisible to envelope consumers.
		WarningFn: func(s string) { warnings = append(warnings, s) },
		Outcome:   &outcome,
	}); err != nil {
		if errors.Is(err, context.Canceled) {
			return interrupted(w, "restore", rf.asJSON, err)
		}
		if rf.asJSON {
			writeRestoreJSON(w, restorePayload{Admissible: false, Error: err.Error()})
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	// The entry removal happened inside mover.Restore's own registry
	// transaction (RestoreOptions.Untrack), before the external copy was
	// deleted; a failure there rolled the swap back, so reaching this
	// point means the restore and the untrack both committed.
	journalEvent(journal.Record{
		Event:        journal.Restore,
		EntryID:      e.ID,
		Source:       e.Source,
		ExternalPath: e.ExternalPath,
	})

	if rf.asJSON {
		writeRestoreJSON(w, restorePayload{
			Admissible:   true,
			EntryID:      e.ID,
			Source:       e.Source,
			ExternalPath: e.ExternalPath,
			// The outcome, not the request: drift or a failed removal
			// retains the copy even without --keep, and the envelope
			// used to echo the flag while the copy silently stayed.
			KeptCopy:  outcome.ExternalRetained,
			Warnings: warnings,
		})
		return 0
	}

	fmt.Fprintln(w, "Restored.")
	return 0
}

// writeRestoreJSON writes a restore payload as a v1 contract envelope.
func writeRestoreJSON(w io.Writer, p restorePayload) {
	if err := contract.Write(w, "restore", p); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
	}
}

// repairPlanPayload is the `repair --plan` part of the v1 JSON contract:
// the repair-center read model for every tracked entry (or the one filtered
// source). Additive fields on a "repair" envelope; dry_run marks it as the
// read-only form of the command.
type repairPlanPayload struct {
	DryRun              bool                          `json:"dry_run"`
	Entries             []status.RepairPlanEntry      `json:"entries"`
	PendingMoves        []mover.PendingMoveInspection `json:"pending_moves,omitempty"`
	PendingMoveWarnings []string                      `json:"pending_move_warnings,omitempty"`
	// Error is set when the registry or journal could not be read: the
	// plan below is then empty not because the state is healthy but
	// because it could not be loaded. Machine consumers must not mistake
	// that for a healthy empty registry (the exit code is 1 either way,
	// but the envelope now says why).
	Error string `json:"error,omitempty"`
}

// repairFlags carries the parsed `repair` command line.
type repairFlags struct {
	plan   bool
	asJSON bool
	source string
}

// runRepair dispatches the repair command. --plan prints the read-only
// repair-center plan; without it, the source is relinked — after a fresh
// preflight re-evaluates the entry inside the registry transaction.
func runRepair(w io.Writer, args []string) int {
	rf, err := parseRepairArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover repair [--plan] [<source>] [--json]")
		return 1
	}
	if rf.plan {
		return runRepairPlan(w, rf)
	}
	if rf.source == "" {
		fmt.Fprintln(os.Stderr, "repair: missing source")
		fmt.Fprintln(os.Stderr, "usage: extmover repair [--plan] [<source>] [--json]")
		return 1
	}
	return runRepairApply(w, rf.source, rf.asJSON)
}

// runRepairPlan prints the repair-center read model: for every tracked
// entry (or one filtered source) the repair-center state, the offered
// actions with exact paths and byte counts, residue of interrupted
// operations, and the entry's most recent journal event. It writes nothing:
// the registry, journal, manifests and tracked trees are only ever read.
// It exits 0 when the read model is complete and 1 when any part of the
// state could not be read — in that case the plan is incomplete and both
// output modes say so (JSON via the error member, text via an explicit
// unavailability notice) rather than presenting an empty plan as a
// healthy empty registry.
func runRepairPlan(w io.Writer, rf repairFlags) int {
	vols, _ := listExternal()
	pending, warnings := mover.InspectPendingMoves(vols)
	var stateErrs []string
	reg, err := registry.LoadReadOnly()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error reading registry:", err)
		stateErrs = append(stateErrs, "registry: "+err.Error())
	}
	recs, journalErr := journal.Load()
	if journalErr != nil {
		fmt.Fprintln(os.Stderr, "error reading history:", journalErr)
		stateErrs = append(stateErrs, "history: "+journalErr.Error())
	}
	// Pending intent is independent of the registry/history, so neither
	// being unreadable is allowed to hide an interrupted move.
	invalidState := err != nil || journalErr != nil
	plan := []status.RepairPlanEntry{}
	if reg != nil && !invalidState {
		plan = status.BuildRepairPlan(reg, vols, recs)
	}
	if rf.source != "" {
		abs, err := filepath.Abs(expandHome(rf.source))
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		plan = slices.DeleteFunc(plan, func(p status.RepairPlanEntry) bool { return p.Source != abs })
		pending = slices.DeleteFunc(pending, func(p mover.PendingMoveInspection) bool { return p.Source != abs })
		if !invalidState && len(plan) == 0 && len(pending) == 0 && len(warnings) == 0 {
			fmt.Fprintln(os.Stderr, "error:", fmt.Errorf("no registry entry for %s and no pending move", abs))
			return 1
		}
	}
	// Do not recommend mutation while the same source has an unresolved
	// move, even if a separate registry row looks healthy.
	for i := range plan {
		for _, p := range pending {
			if p.Source == plan[i].Source {
				plan[i].Actions = slices.DeleteFunc(plan[i].Actions, func(a status.RepairAction) bool {
					return a.Action == status.ActionRecreateLink || a.Action == status.ActionRestoreSource
				})
				break
			}
		}
	}
	if rf.asJSON {
		payload := repairPlanPayload{
			DryRun: true, Entries: plan, PendingMoves: pending, PendingMoveWarnings: warnings,
		}
		if invalidState {
			payload.Error = strings.Join(stateErrs, "; ")
		}
		if err := contract.Write(w, "repair", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		if invalidState {
			// Text mode must not present an empty plan as "the registry
			// has no tracked entries" when the registry or history could
			// not be read — that is a lie to the human exactly where the
			// JSON envelope already carries the error member.
			fmt.Fprintln(w, "Repair plan unavailable — some state could not be read:")
			for _, stateErr := range stateErrs {
				fmt.Fprintf(w, "  ! %s\n", stateErr)
			}
		} else {
			writeRepairPlanText(w, plan)
		}
		for _, p := range pending {
			fmt.Fprintf(w, "Pending move %s (inspect only; do not delete either copy):\n", p.ID)
			fmt.Fprintf(w, "  source: %q\n  original: %q (%s)\n  destination: %q (%s)\n  staging: %q\n",
				p.Source, p.Original, p.OriginalState, p.ExternalPath, p.DestinationState, p.StagedPath)
			fmt.Fprintf(w, "  expected volume UUID: %q (%s)\n", p.DiskUUID, p.VolumeState)
			if p.CurrentMount != "" {
				fmt.Fprintf(w, "  current mount: %q\n", p.CurrentMount)
			}
		}
		for _, warning := range warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
	if invalidState {
		return 1
	}
	return 0
}

// writeRepairPlanText renders the plan for a human: one block per entry
// with its state, offered actions, interrupted-operation residue, and last
// journal event.
func writeRepairPlanText(w io.Writer, entries []status.RepairPlanEntry) {
	if len(entries) == 0 {
		fmt.Fprintln(w, "Repair plan: the registry has no tracked entries.")
		return
	}
	fmt.Fprintln(w, "Repair plan (read-only, nothing written):")
	for _, p := range entries {
		fmt.Fprintf(w, "%s  %s\n", cliRecoveryLabel(string(p.State), p.MoveRecovery), p.Source)
		if p.MoveRecovery != nil && p.MoveRecovery.OriginalPath != "" {
			fmt.Fprintf(w, "  original: %q\n  external: %q\n", p.MoveRecovery.OriginalPath, p.ExternalPath)
		}
		fmt.Fprintf(w, "  status %s, disk %s, mounted: %v\n", p.Status, displayDiskName(p), p.DiskMounted)
		for _, a := range p.Actions {
			switch a.Action {
			case status.ActionRecreateLink:
				if a.Available {
					fmt.Fprintf(w, "  recreate-link: %s -> %s\n", a.Paths[0], a.Paths[1])
					if a.Note != "" {
						fmt.Fprintf(w, "    %s\n", a.Note)
					}
				} else {
					fmt.Fprintf(w, "  recreate-link: unavailable (%s)\n", a.Reason)
				}
			case status.ActionRestoreSource:
				fmt.Fprintf(w, "  restore-source: %s -> %s (%s to copy back)\n",
					a.Paths[0], a.Paths[1], humanBytes(a.Bytes))
			case status.ActionReveal:
				fmt.Fprintf(w, "  reveal: source %s", a.Paths[0])
				if len(a.Paths) == 3 {
					fmt.Fprintf(w, ", link -> %s", a.Paths[1])
				}
				fmt.Fprintf(w, ", external %s\n", a.Paths[len(a.Paths)-1])
			case status.ActionForgetEntry:
				fmt.Fprintf(w, "  forget-entry: unavailable (%s)\n", a.Reason)
			}
		}
		for _, r := range p.Residue {
			fmt.Fprintf(w, "  residue %s: %s (%s)\n", r.Kind, r.Path, humanBytes(r.Bytes))
			if r.Note != "" {
				fmt.Fprintf(w, "    %s\n", r.Note)
			}
		}
		if p.LastEvent != nil {
			fmt.Fprintf(w, "  last event: %s %s -> %s\n",
				p.LastEvent.At.Local().Format("2006-01-02 15:04:05"), p.LastEvent.Event, p.LastEvent.ExternalPath)
		}
		for _, warning := range p.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
}

// displayDiskName falls back to the recorded UUID when an entry has no
// disk name (imported entries can lack one).
func displayDiskName(p status.RepairPlanEntry) string {
	if p.DiskName != "" {
		return p.DiskName
	}
	return p.DiskUUID
}

// parseRepairArgs accepts --plan/--json before or after the optional source
// path, mirroring the verify and history commands' flag handling.
func parseRepairArgs(args []string) (repairFlags, error) {
	var rf repairFlags
	fs := flag.NewFlagSet("repair", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&rf.plan, "plan", false, "print the read-only repair plan for every tracked entry")
	fs.BoolVar(&rf.asJSON, "json", false, "output JSON")

	// The standard flag package stops at the first positional argument;
	// extract the supported flags so `repair --plan <src>` and the
	// documented `repair <src> --plan` form both work.
	var flagArgs, positionals []string
	seen := map[string]bool{}
	seenFlag := func(name string) error {
		if seen[name] {
			return fmt.Errorf("option --%s specified more than once", name)
		}
		seen[name] = true
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "--plan" || arg == "-plan" || arg == "--json" || arg == "-json" ||
			strings.HasPrefix(arg, "--plan=") || strings.HasPrefix(arg, "-plan=") ||
			strings.HasPrefix(arg, "--json=") || strings.HasPrefix(arg, "-json="):
			name := strings.TrimLeft(arg, "-")
			if err := seenFlag(name); err != nil {
				return rf, err
			}
			flagArgs = append(flagArgs, "--"+name)
		case strings.HasPrefix(arg, "-"):
			return rf, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return rf, err
	}
	if len(positionals) > 1 {
		return rf, fmt.Errorf("expected at most one source path, got %d", len(positionals))
	}
	if len(positionals) == 1 {
		rf.source = positionals[0]
	}
	return rf, nil
}

// repairApplyPayload is the mutating "repair" command's v1 JSON contract.
// Distinct from repairPlanPayload (the read-only --plan form): this carries
// the result of an actual relink.
type repairApplyPayload struct {
	Admissible   bool   `json:"admissible"`
	Error        string `json:"error,omitempty"`
	EntryID      string `json:"entry_id,omitempty"`
	Source       string `json:"source,omitempty"`
	ExternalPath string `json:"external_path,omitempty"`
}

// runRepairApply relinks a broken or stale symlink, then records the repair
// in the journal with the external path the link now points at. The guarded
// relink itself lives in internal/repair so the manual command and the
// monitor's opt-in automatic resolution share one preflight and one set of
// refusals; the live state is re-evaluated inside the registry transaction,
// so a plan that has gone stale cannot be acted on.
func runRepairApply(w io.Writer, source string, asJSON bool) int {
	abs, _ := filepath.Abs(expandHome(source))
	vols, _ := listExternal()
	repaired, err := repair.Apply(abs, vols)
	if err != nil {
		if asJSON {
			writeRepairApplyJSON(w, repairApplyPayload{Admissible: false, Error: err.Error()})
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	journalEvent(journal.Record{
		Event:        journal.Repair,
		EntryID:      repaired.ID,
		Source:       repaired.Source,
		ExternalPath: repaired.ExternalPath,
	})

	if asJSON {
		writeRepairApplyJSON(w, repairApplyPayload{
			Admissible:   true,
			EntryID:      repaired.ID,
			Source:       repaired.Source,
			ExternalPath: repaired.ExternalPath,
		})
		return 0
	}

	fmt.Fprintln(w, "Repaired.")
	return 0
}

// writeRepairApplyJSON writes a repair-apply payload as a v1 envelope.
func writeRepairApplyJSON(w io.Writer, p repairApplyPayload) {
	if err := contract.Write(w, "repair", p); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
	}
}

// runImport registers untracked external symlinks and journals one record
// per entry actually added; sources already in the registry are skipped by
// AddIfNew and record nothing. Arguments that begin with `-` are refused
// with the usage line — `import --help` must not walk a root named --help.
func runImport(w io.Writer, args []string) int {
	// A bare -- ends option processing, so roots whose names begin with
	// a dash can still be passed (import -- ./-weird); it used to be
	// refused like any other option (fresh-review finding F21).
	var roots []string
	noMoreFlags := false
	for _, arg := range args {
		if !noMoreFlags && arg == "--" {
			noMoreFlags = true
			continue
		}
		if !noMoreFlags && strings.HasPrefix(arg, "-") {
			fmt.Fprintf(os.Stderr, "error: import takes roots, not options: %s\n", arg)
			fmt.Fprintln(os.Stderr, "usage: extmover import [<root>...]")
			return 1
		}
		roots = append(roots, arg)
	}
	if len(roots) == 0 {
		roots = scanner.DefaultRoots()
	}
	vols, err := listExternal()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	reg, err := registry.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	candidates, err := scanner.Scan(roots, vols, reg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if len(candidates) == 0 {
		fmt.Fprintln(w, "No unregistered external symlinks found.")
		return 0
	}
	var added []*registry.Entry
	_, err = registry.Mutate(func(r *registry.Registry) error {
		for _, c := range candidates {
			e := &registry.Entry{
				Source:       c.Source,
				ExternalPath: c.ExternalPath,
				DiskUUID:     c.DiskUUID,
				DiskName:     c.DiskName,
				Imported:     true,
				SizeBytes:    measurePathSize(c.ExternalPath),
			}
			if r.AddIfNew(e) {
				added = append(added, e)
			}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	for _, e := range added {
		journalEvent(journal.Record{
			Event:        journal.Import,
			EntryID:      e.ID,
			Source:       e.Source,
			ExternalPath: e.ExternalPath,
		})
		fmt.Fprintf(w, "Imported: %s\n", e.Source)
	}
	fmt.Fprintf(w, "Imported %d entries.\n", len(added))
	return 0
}

// measurePathSize returns the logical size in bytes of the file or directory
// tree at path. Used when importing pre-existing symlinks (backlog 003) and
// when doctor refreshes stale size_bytes (backlog 004). Returns 0 on any
// error — a missing or unreadable path simply means "size unknown."
func measurePathSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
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

func cmdDisks(args []string) {
	os.Exit(runDisks(os.Stdout, args))
}

func runDisks(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("disks", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover disks [--json]")
		return 1
	}

	vols, err := listExternal()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if *asJSON {
		internal := internalVolume()
		if err := contract.Write(w, "disks", disksPayload{Disks: vols, Internal: &internal}); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tMOUNT\tFREE\tTOTAL")
	for _, v := range vols {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", v.Name, v.MountPoint, humanBytes(v.FreeBytes), humanBytes(v.TotalBytes))
	}
	tw.Flush()
	return 0
}

// presetsPayload is the "presets" command's part of the v1 JSON contract.
type presetsPayload struct {
	Presets  []presets.Preset         `json:"presets"`
	Detected []presets.DetectedPreset `json:"detected,omitempty"`
}

// runPresets lists known safe-to-relocate data locations. With --detected,
// only presets found on the local system are shown, including the detected
// path. Output is either a tabular text report or a JSON contract envelope.
func runPresets(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("presets", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	detectedOnly := fs.Bool("detected", false, "show only presets detected on this Mac")
	sizes := fs.Bool("sizes", false, "measure detected presets' disk usage (slow on large caches)")
	progressJSON := fs.Bool("progress-json", false, "emit NDJSON progress events to stderr while measuring")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "usage: extmover presets [--json] [--detected] [--sizes] [--progress-json]")
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover presets [--json] [--detected] [--sizes] [--progress-json]")
		return 1
	}
	// No silent no-ops: --progress-json only means something while
	// measuring, which only --sizes starts.
	if *progressJSON && !*sizes {
		fmt.Fprintln(os.Stderr, "error: --progress-json requires --sizes (there is no measurement to report progress for)")
		return 1
	}

	all := presets.All()
	detected := presets.Detect()
	if *sizes {
		// Per-candidate progress for GUI consumers: one NDJSON event per
		// measured preset on stderr, so stdout stays clean for the final
		// envelope. FilesDone/FilesTotal carry candidate counts — the only
		// honest granularity here, since a candidate's byte total is unknown
		// until its walk finishes.
		emitProgress := func(ev mover.ProgressEvent) {
			if !*progressJSON {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				fmt.Fprintln(os.Stderr, string(b))
			}
		}
		total := len(detected)
		emitProgress(mover.ProgressEvent{Phase: mover.PhaseMeasuring, FilesTotal: int64(total)})
		for i := range detected {
			emitProgress(mover.ProgressEvent{
				Phase:       mover.PhaseMeasuring,
				FilesDone:   int64(i),
				FilesTotal:  int64(total),
				CurrentFile: detected[i].FoundPath,
				Message:     detected[i].Name,
			})
			detected[i].SizeBytes = mover.LogicalSize(detected[i].FoundPath)
		}
		emitProgress(mover.ProgressEvent{
			Phase:      mover.PhaseCompleted,
			FilesDone:  int64(total),
			FilesTotal: int64(total),
		})
	}
	detectedIDs := make(map[string]presets.DetectedPreset, len(detected))
	for _, d := range detected {
		detectedIDs[d.ID] = d
	}

	if *asJSON {
		payload := presetsPayload{Presets: all}
		if *detectedOnly || *sizes {
			payload.Presets = nil
			payload.Detected = detected
		}
		if err := contract.Write(w, "presets", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	if *detectedOnly || *sizes {
		if len(detected) == 0 {
			fmt.Fprintln(w, "No known relocation candidates detected on this Mac.")
			return 0
		}
		for _, d := range detected {
			fmt.Fprintf(w, "%s  (%s)\n", d.Name, d.Category)
			fmt.Fprintf(w, "  Path:   %s\n", d.FoundPath)
			if *sizes {
				fmt.Fprintf(w, "  Size:   %s\n", humanBytes(d.SizeBytes))
			}
			fmt.Fprintf(w, "  Method: %s\n", d.Method)
			if d.Regenerable {
				fmt.Fprintf(w, "  Safe:   regenerable — can be recreated by the tool\n")
			}
			if d.NativeConfigHint != "" {
				fmt.Fprintf(w, "  Config: %s\n", d.NativeConfigHint)
			}
			if d.Warning != "" {
				fmt.Fprintf(w, "  Warning: %s\n", d.Warning)
			}
			fmt.Fprintln(w)
		}
		return 0
	}

	// Show all presets with detection status.
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tCATEGORY\tMETHOD\tDETECTED")
	for _, p := range all {
		status := "—"
		if _, ok := detectedIDs[p.ID]; ok {
			status = "yes"
		}
		method := string(p.Method)
		if p.Regenerable {
			method += " (regen)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Category, method, status)
	}
	tw.Flush()
	return 0
}

// analyzePayload is the "analyze" command's part of the v1 JSON contract:
// a structured, size-annotated directory tree (like du, but machine-
// readable) for the "what's taking space?" views.
type analyzePayload struct {
	Path         string          `json:"path"`
	LogicalBytes int64           `json:"logical_bytes"`
	FileCount    int64           `json:"file_count"`
	DirCount     int64           `json:"dir_count"`
	SymlinkCount int64           `json:"symlink_count"`
	Truncated    bool            `json:"truncated,omitempty"`
	Errs         []string        `json:"errs,omitempty"`
	Tree         *mover.TreeNode `json:"tree"`
}

// analyzeFlags is the parsed form of `extmover analyze` arguments.
type analyzeFlags struct {
	asJSON   bool
	depth    int
	maxNodes int
	path     string
}

// parseAnalyzeArgs extracts the supported flags so both
// `analyze --json <path>` and the documented `analyze <path> --json` form
// work (the standard flag package stops at the first positional), following
// the same pattern as parseVerifyArgs.
func parseAnalyzeArgs(args []string) (analyzeFlags, error) {
	af := analyzeFlags{depth: 3, maxNodes: 50000}
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&af.asJSON, "json", false, "output JSON")
	fs.IntVar(&af.depth, "depth", 3, "levels below the root to record as nodes")
	fs.IntVar(&af.maxNodes, "max-nodes", 50000, "cap on recorded nodes")

	var flagArgs, positionals []string
	seen := map[string]bool{}
	takesValue := map[string]bool{"depth": true, "max-nodes": true}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
		known := name == "json" || name == "depth" || name == "max-nodes"
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case known && (arg == "--"+name || arg == "-"+name || strings.HasPrefix(arg, "--"+name+"=") || strings.HasPrefix(arg, "-"+name+"=")):
			if seen[name] {
				return af, fmt.Errorf("option --%s specified more than once", name)
			}
			seen[name] = true
			if takesValue[name] && !strings.Contains(arg, "=") {
				if i+1 >= len(args) {
					return af, fmt.Errorf("option --%s requires a value", name)
				}
				i++
				flagArgs = append(flagArgs, "--"+name, args[i])
			} else {
				flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
			}
		case strings.HasPrefix(arg, "-"):
			return af, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return af, err
	}
	if len(positionals) == 0 {
		return af, fmt.Errorf("missing path")
	}
	if len(positionals) > 1 {
		return af, fmt.Errorf("expected one path, got %d", len(positionals))
	}
	if af.depth < 1 {
		return af, fmt.Errorf("--depth must be at least 1")
	}
	if af.maxNodes < 1 {
		return af, fmt.Errorf("--max-nodes must be at least 1")
	}
	af.path = positionals[0]
	return af, nil
}

// runAnalyze surveys a directory tree's disk usage. It is strictly
// read-only: no files, symlinks, or registry entries are modified.
func runAnalyze(w io.Writer, args []string) int {
	af, err := parseAnalyzeArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: extmover analyze <path> [--json] [--depth N] [--max-nodes N]")
		return 1
	}
	root, err := filepath.Abs(expandHome(af.path))
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	res, err := mover.Survey(root, mover.SurveyOptions{MaxDepth: af.depth, MaxNodes: af.maxNodes})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if af.asJSON {
		payload := analyzePayload{
			Path:         root,
			LogicalBytes: res.LogicalBytes,
			FileCount:    res.FileCount,
			DirCount:     res.DirCount,
			SymlinkCount: res.SymlinkCount,
			Truncated:    res.Truncated,
			Errs:         res.Errs,
			Tree:         res.Root,
		}
		if err := contract.Write(w, "analyze", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	printAnalyzeNode(w, res.Root, 0)
	fmt.Fprintf(w, "\nTotal: %s — %d files, %d directories, %d symlinks\n",
		humanBytes(res.LogicalBytes), res.FileCount, res.DirCount, res.SymlinkCount)
	if res.Truncated {
		fmt.Fprintln(w, "(some entries aggregated into \"more items\"; raise --depth or --max-nodes to expand)")
	}
	for _, e := range res.Errs {
		fmt.Fprintf(w, "warning: %s\n", e)
	}
	return 0
}

// printAnalyzeNode renders one survey node and its recorded children as an
// indented du-style tree.
func printAnalyzeNode(w io.Writer, n *mover.TreeNode, depth int) {
	indent := strings.Repeat("  ", depth)
	fmt.Fprintf(w, "%s%s  %s\n", indent, humanBytes(n.SizeBytes), n.Path)
	for _, c := range n.Children {
		printAnalyzeNode(w, c, depth+1)
	}
	if n.OtherCount > 0 {
		fmt.Fprintf(w, "%s  %s  … %d more items (raise --depth/--max-nodes)\n",
			indent, humanBytes(n.OtherBytes), n.OtherCount)
	}
}

func cmdVersion(args []string) {
	os.Exit(runVersion(os.Stdout, args))
}

func runVersion(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover version [--json]")
		return 1
	}

	p := versionPayload{
		CLIVersion:  cliVersion,
		GoVersion:   runtime.Version(),
		Arch:        runtime.GOARCH,
		BuildCommit: buildCommit,
	}
	if *asJSON {
		if err := contract.Write(w, "version", p); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(w, "extmover %s (contract v%d)\n", p.CLIVersion, contract.Version)
	fmt.Fprintf(w, "  commit: %s\n", p.BuildCommit)
	fmt.Fprintf(w, "  go:     %s\n", p.GoVersion)
	fmt.Fprintf(w, "  arch:   %s\n", p.Arch)
	return 0
}

// newMonitorForBackend validates the --backend value and constructs the
// monitor with the matching constructor. The returned backend is the one
// actually running (auto resolves FSEvents availability at construction).
// Extracted so the selection logic is unit-testable without entering the
// blocking watch loop.
func newMonitorForBackend(backendFlag string, interval time.Duration) (*monitor.Monitor, monitor.Backend, error) {
	// Refuse a non-positive interval here, at the single construction
	// chokepoint, instead of letting it reach time.NewTicker in the
	// polling loop, where it panics with a goroutine stack trace and
	// exit 2 (fresh-review finding: monitor --interval 0s).
	if interval <= 0 {
		return nil, "", fmt.Errorf("interval must be positive (got %s)", interval)
	}
	switch backendFlag {
	case "auto":
		m, backend := monitorNewAuto(monitor.WithInterval(interval))
		return m, backend, nil
	case "polling":
		return monitorNew(monitor.WithInterval(interval)), monitor.BackendPolling, nil
	case "fsevents":
		m, backend := monitorNewAuto(monitor.WithInterval(interval))
		if backend != monitor.BackendFSEvents {
			return nil, "", fmt.Errorf("FSEvents backend is not available on this platform (needs macOS and a cgo-enabled build)")
		}
		return m, backend, nil
	default:
		return nil, "", fmt.Errorf("unknown backend %q: expected auto, polling, or fsevents", backendFlag)
	}
}

// runMonitor scans registered entries for symlink conflicts. With --watch,
// watches continuously until interrupted — via FSEvents when available
// (--backend auto, the default), or via polling. All output is read-only;
// the monitor never modifies files or the registry.
func runMonitor(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("monitor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	watch := fs.Bool("watch", false, "watch continuously")
	interval := fs.Duration("interval", 30*time.Second, "polling interval (with --watch, polling backend)")
	backendFlag := fs.String("backend", "auto", "watch backend: auto|polling|fsevents")
	autoResolve := fs.Bool("auto-resolve", false, "automatically resolve simple conflicts (symlink-missing) via the guarded repair path; all other conflicts are only reported")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "usage: extmover monitor [--json] [--watch] [--interval <dur>] [--backend auto|polling|fsevents] [--auto-resolve]")
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover monitor [--json] [--watch] [--interval <dur>] [--backend auto|polling|fsevents] [--auto-resolve]")
		return 1
	}
	// Validate the backend name first so a typo gets the precise error
	// rather than the watch-only refusal below.
	switch *backendFlag {
	case "auto", "polling", "fsevents":
	default:
		fmt.Fprintf(os.Stderr, "unknown backend %q: expected auto, polling, or fsevents\n", *backendFlag)
		return 1
	}
	// No silent no-ops: the watch backend and polling interval only affect
	// continuous watching, so refuse them for a one-shot scan instead of
	// accepting and ignoring them.
	if !*watch {
		var watchOnly []string
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "interval" || f.Name == "backend" {
				watchOnly = append(watchOnly, "--"+f.Name)
			}
		})
		if len(watchOnly) > 0 {
			fmt.Fprintf(os.Stderr, "error: %s requires --watch (a one-shot scan does not use a watch backend)\n", strings.Join(watchOnly, " and "))
			return 1
		}
	}

	m, _, err := newMonitorForBackend(*backendFlag, *interval)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if !*watch {
		conflicts, err := m.ScanOnce()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if *autoResolve {
			conflicts = resolveSimpleConflicts(w, conflicts, *asJSON)
		}
		return writeMonitorConflicts(w, conflicts, *asJSON)
	}

	// Watch mode: watch until interrupted.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	ch := m.Start(ctx)
	// Start resolves a runtime fallback to polling synchronously, so the
	// backend reported here is the one actually running. Human-oriented
	// lines go to stderr in JSON mode so stdout stays a clean sequence of
	// contract envelopes (same rule as noticeW).
	fmt.Fprintf(noticeW(w, *asJSON), "Monitoring registered entries (backend: %s). Press Ctrl-C to stop.\n", m.Backend())
	for conflicts := range ch {
		if len(conflicts) > 0 {
			fmt.Fprintf(noticeW(w, *asJSON), "\n--- %s ---\n", time.Now().Format("15:04:05"))
			if *autoResolve {
				conflicts = resolveSimpleConflicts(w, conflicts, *asJSON)
			}
			writeMonitorConflicts(w, conflicts, *asJSON)
		}
	}
	return 0
}

// resolveSimpleConflicts applies the opt-in automatic resolution to one
// batch of detected conflicts and returns the conflicts that remain. The
// seams are injected by resolveSimpleConflictsWith for tests.
func resolveSimpleConflicts(w io.Writer, conflicts []monitor.Conflict, asJSON bool) []monitor.Conflict {
	vols, _ := listExternal()
	return resolveSimpleConflictsWith(w, conflicts, asJSON, vols, repair.Apply, journalEvent)
}

// resolveSimpleConflictsWith is resolveSimpleConflicts with injectable
// seams. Only symlink-missing is simple enough to resolve without a human:
// recreating the link overwrites nothing, and the guarded repair path
// re-verifies the live state inside the registry transaction before
// touching the filesystem. Every other conflict type — replaced,
// retargeted, external-missing, external-drift — is reported and left for
// manual resolution, as is any symlink-missing the guarded path refuses.
// Each successful resolution is journaled like a manual repair.
func resolveSimpleConflictsWith(w io.Writer, conflicts []monitor.Conflict, asJSON bool, vols []disks.Volume, apply func(string, []disks.Volume) (*registry.Entry, error), record func(journal.Record)) []monitor.Conflict {
	var remained []monitor.Conflict
	for _, c := range conflicts {
		if c.Type != monitor.ConflictSymlinkMissing {
			remained = append(remained, c)
			continue
		}
		entry, err := apply(c.Entry.Source, vols)
		if err != nil {
			fmt.Fprintf(noticeW(w, asJSON), "auto-resolve refused for %s: %v\n", c.Entry.Source, err)
			remained = append(remained, c)
			continue
		}
		record(journal.Record{
			Event:        journal.Repair,
			EntryID:      entry.ID,
			Source:       entry.Source,
			ExternalPath: entry.ExternalPath,
		})
		fmt.Fprintf(noticeW(w, asJSON), "auto-resolved %s: symlink recreated -> %s\n", entry.Source, entry.ExternalPath)
	}
	return remained
}

// noticeW returns where human-oriented auto-resolution notices go: the
// output writer in human mode, stderr in JSON mode so the stdout stream
// stays a clean sequence of contract envelopes.
func noticeW(w io.Writer, asJSON bool) io.Writer {
	if asJSON {
		return os.Stderr
	}
	return w
}

func writeMonitorConflicts(w io.Writer, conflicts []monitor.Conflict, asJSON bool) int {
	if asJSON {
		payload := map[string]any{
			"conflicts": conflicts,
			"count":     len(conflicts),
		}
		if err := contract.Write(w, "monitor", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		if len(conflicts) == 0 {
			fmt.Fprintln(w, "No conflicts detected. All entries are healthy.")
			return 0
		}
		fmt.Fprintf(w, "Found %d conflict(s):\n\n", len(conflicts))
		for _, c := range conflicts {
			fmt.Fprintf(w, "[%s] %s\n", c.Type, c.Entry.Source)
			fmt.Fprintf(w, "  Source:   %s\n", c.SourceState)
			fmt.Fprintf(w, "  External: %s\n", c.ExternalState)
			if c.Detail != "" {
				fmt.Fprintf(w, "  Detail:   %s\n", c.Detail)
			}
			plan := monitor.PlanResolution(c)
			fmt.Fprintln(w, "  Resolution:")
			for _, step := range plan.Steps {
				fmt.Fprintf(w, "    %s\n", step)
			}
			if plan.Command != "" {
				fmt.Fprintf(w, "  Command:  %s\n", plan.Command)
			}
			fmt.Fprintln(w)
		}
	}
	if len(conflicts) > 0 {
		return 1
	}
	return 0
}

// runProfile dispatches profile subcommands: validate, plan, apply, export, diff.
func runProfile(w io.Writer, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile <validate|plan|apply|export|diff> ...")
		return 1
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "validate":
		return runProfileValidate(w, rest)
	case "plan":
		return runProfilePlan(w, rest)
	case "apply":
		return runProfileApply(w, rest)
	case "export":
		return runProfileExport(w, rest)
	case "diff":
		return runProfileDiff(w, rest)
	default:
		fmt.Fprintf(os.Stderr, "unknown profile subcommand: %s\n", sub)
		fmt.Fprintln(os.Stderr, "usage: extmover profile <validate|plan|apply|export|diff> ...")
		return 1
	}
}

// splitInterspersed separates flag arguments from positionals so flags may
// appear before OR after positional arguments — the standard flag package
// stops parsing at the first positional, which made the documented
// `<file> --json` form fail for the profile subcommands. known maps flag
// names (without dashes) to whether the flag takes a value. Unknown
// dash-prefixed arguments are an error, so no flag is ever silently
// ignored. A bare "--" ends flag parsing.
func splitInterspersed(args []string, known map[string]bool) (flagArgs, positionals []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
		takesValue, ok := known[name]
		switch {
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			return flagArgs, positionals, nil
		case ok && (arg == "--"+name || arg == "-"+name || strings.HasPrefix(arg, "--"+name+"=") || strings.HasPrefix(arg, "-"+name+"=")):
			if strings.Contains(arg, "=") {
				flagArgs = append(flagArgs, "--"+strings.TrimLeft(arg, "-"))
			} else if takesValue {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("option --%s requires a value", name)
				}
				i++
				flagArgs = append(flagArgs, "--"+name, args[i])
			} else {
				flagArgs = append(flagArgs, "--"+name)
			}
		case strings.HasPrefix(arg, "-") && arg != "-":
			return nil, nil, fmt.Errorf("unknown option %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}
	return flagArgs, positionals, nil
}

func runProfileValidate(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("profile validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{"json": false})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover profile validate <file> [--json]")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile validate <file> [--json]")
		return 1
	}

	p, err := profiles.Load(positionals[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	errs := profiles.Validate(p)
	if *asJSON {
		payload := map[string]any{
			"valid":  len(errs) == 0,
			"errors": errs,
		}
		if err := contract.Write(w, "profile-validate", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		if len(errs) == 0 {
			fmt.Fprintf(w, "Profile %q is valid (%d entries).\n", p.Name, len(p.Entries))
		} else {
			fmt.Fprintf(w, "Profile %q has %d error(s):\n", p.Name, len(errs))
			for _, e := range errs {
				fmt.Fprintf(w, "  %s: %s\n", e.Field, e.Message)
			}
		}
	}
	if len(errs) > 0 {
		return 1
	}
	return 0
}

func runProfilePlan(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("profile plan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{"json": false})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover profile plan <file> [--json]")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile plan <file> [--json]")
		return 1
	}

	p, err := profiles.Load(positionals[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if errs := profiles.Validate(p); len(errs) > 0 {
		fmt.Fprintln(os.Stderr, "profile is invalid:")
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "  %s: %s\n", e.Field, e.Message)
		}
		return 1
	}

	vols, err := listExternal()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	resolved, err := profiles.Resolve(p, vols)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	if *asJSON {
		payload := map[string]any{
			"profile": p.Name,
			"volume":  resolved[0].VolumeName,
			"entries": resolved,
		}
		if err := contract.Write(w, "profile-plan", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(w, "Profile: %s\n", p.Name)
	fmt.Fprintf(w, "Volume:  %s (%s)\n", resolved[0].VolumeName, resolved[0].VolumeUUID)
	fmt.Fprintf(w, "Entries: %d\n\n", len(resolved))
	for _, r := range resolved {
		fmt.Fprintf(w, "  %s\n", r.ExpandedSource)
		fmt.Fprintf(w, "    -> %s\n", r.ResolvedDest)
		if r.PresetInfo != nil {
			fmt.Fprintf(w, "    preset: %s (%s)\n", r.PresetInfo.Name, r.PresetInfo.Method)
			if r.PresetInfo.NativeConfigHint != "" {
				fmt.Fprintf(w, "    config: %s\n", r.PresetInfo.NativeConfigHint)
			}
		}
		if r.PresetInfo != nil && r.PresetInfo.Warning != "" {
			fmt.Fprintf(w, "    warning: %s\n", r.PresetInfo.Warning)
		}
		fmt.Fprintln(w)
	}
	return 0
}

func runProfileApply(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("profile apply", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	dryRun := fs.Bool("dry-run", false, "plan only, do not execute")
	parallel := fs.Int("parallel", 1, "max concurrent moves; independent entries run concurrently, nested sources always move descendants first")
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{"json": false, "dry-run": false, "parallel": true})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover profile apply <file> [--dry-run] [--json] [--parallel <n>]")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 1 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile apply <file> [--dry-run] [--json] [--parallel <n>]")
		return 1
	}
	if *parallel < 1 {
		fmt.Fprintln(os.Stderr, "error: --parallel must be at least 1")
		return 1
	}

	if *dryRun {
		// Delegate to plan with only the flags plan understands, rebuilt
		// from the parsed values, so both `apply <file> --dry-run` and
		// `apply --dry-run <file>` (and --json in either position) work.
		// --parallel is refused rather than silently dropped: a plan runs
		// no moves, so the flag would be accepted and ignored (fresh-review
		// finding F21) — the same no-silent-no-op rule monitor applies to
		// its watch-only flags.
		parallelSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "parallel" {
				parallelSet = true
			}
		})
		if parallelSet {
			fmt.Fprintln(os.Stderr, "error: --parallel requires an actual apply (a --dry-run plan runs no moves)")
			return 1
		}
		planArgs := []string{positionals[0]}
		if *asJSON {
			planArgs = append(planArgs, "--json")
		}
		return runProfilePlan(w, planArgs)
	}

	p, err := profiles.Load(positionals[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if errs := profiles.Validate(p); len(errs) > 0 {
		fmt.Fprintln(os.Stderr, "profile is invalid:")
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "  %s: %s\n", e.Field, e.Message)
		}
		return 1
	}

	vols, err := listExternal()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	resolved, err := profiles.Resolve(p, vols)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	ctx, stop := interruptContext()
	defer stop()
	// Cancel attribution travels with the error itself (cancelFailure),
	// so applyResolved can propagate it through dependency skips: an
	// entry that was never attempted because its dependency was
	// interrupted is part of the interruption, not a real error.
	results, failures := applyResolved(resolved, *parallel, func(r profiles.ResolvedEntry) error {
		if ctx.Err() != nil {
			return &cancelFailure{ctx.Err()}
		}
		entry, err := moverMove(mover.MoveOptions{
			Context:     ctx,
			Source:      r.ExpandedSource,
			Destination: r.ResolvedDest,
			DiskUUID:    r.VolumeUUID,
			DiskName:    r.VolumeName,
		})
		if err == nil && entry != nil {
			// Journal each completed move — the journal contract is one
			// record per completed lifecycle operation, whichever entry
			// point performed it (previously profile apply journaled
			// nothing at all).
			journalEvent(journal.Record{
				Event:        journal.Move,
				EntryID:      entry.ID,
				Source:       entry.Source,
				ExternalPath: entry.ExternalPath,
			})
		}
		if errors.Is(err, context.Canceled) {
			return &cancelFailure{err}
		}
		return err
	})

	// Classify the non-OK results: a failure is either a real error or
	// attributed to the interrupt — directly, or through a dependency
	// skip whose cascade root was interrupted (fresh-review finding: a
	// nested profile interrupted at the child used to count the
	// parent's dependency skip as a real error, exiting 1 with a false
	// "the failures above are real errors" instead of 130).
	realFailures, interruptedFailures := 0, 0
	for _, r := range results {
		if r.OK {
			continue
		}
		if r.Interrupted {
			interruptedFailures++
		} else {
			realFailures++
		}
	}

	// When every non-OK result is attributed to the SIGINT, report the
	// interruption with the conventional exit code — but keep the results
	// visible: entries that completed before the cancel are registered,
	// and machine consumers must be able to tell what completed. Mixed
	// real+cancel failures and success-despite-cancel are reported
	// honestly below.
	if failures > 0 && interruptedFailures == failures && ctx.Err() != nil {
		if *asJSON {
			payload := map[string]any{
				"profile":  p.Name,
				"results":  results,
				"failures": failures,
				"error":    "interrupted: " + ctx.Err().Error(),
			}
			if err := contract.Write(w, "profile-apply", payload); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
		} else {
			fmt.Fprintf(os.Stderr, "profile apply: interrupted — %d/%d moves completed before the interrupt; stopped at a safe boundary\n", len(results)-failures, len(results))
		}
		return 130
	}

	if *asJSON {
		payload := map[string]any{
			"profile":  p.Name,
			"results":  results,
			"failures": failures,
		}
		if err := contract.Write(w, "profile-apply", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else {
		for _, r := range results {
			if r.OK {
				fmt.Fprintf(w, "OK    %s -> %s\n", r.Source, r.Dest)
			} else {
				fmt.Fprintf(w, "FAIL  %s: %s\n", r.Source, r.Error)
			}
		}
		fmt.Fprintf(w, "\n%d/%d moves succeeded.\n", len(results)-failures, len(results))
	}
	if failures > 0 {
		switch {
		case realFailures > 0 && interruptedFailures > 0:
			fmt.Fprintf(os.Stderr, "profile apply: %d entries did not complete because of real errors (including dependency skips they caused); %d were skipped because of the SIGINT (directly or through a dependency)\n", realFailures, interruptedFailures)
		case interruptedFailures > 0:
			// Unreachable in practice (attribution requires the cancel,
			// which the 130 branch above handles), but never claim real
			// errors that did not occur.
			fmt.Fprintf(os.Stderr, "profile apply: %d entries were skipped because of the SIGINT (directly or through a dependency)\n", interruptedFailures)
		}
		return 1
	}
	if ctx.Err() != nil {
		// Every move completed despite the SIGINT (it arrived after the
		// last one finished) — say so honestly instead of claiming an
		// interruption that lost no work.
		fmt.Fprintln(os.Stderr, "profile apply: SIGINT received, but every move had already completed — nothing was left half-done")
	}
	return 0
}

// applyResult is the outcome of one profile entry's move.
type applyResult struct {
	Source string `json:"source"`
	Dest   string `json:"destination"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	// Skipped marks an entry that was never attempted because a
	// dependency did not complete.
	Skipped bool `json:"skipped,omitempty"`
	// Interrupted marks a non-OK result attributed to the interrupt,
	// directly or through a dependency skip whose cascade root was
	// interrupted.
	Interrupted bool `json:"interrupted,omitempty"`
}

// cancelFailure wraps a move error attributed to the interrupt, so
// applyResolved can propagate the attribution through dependency skips.
// A real error that merely coincides with the cancel is NOT wrapped —
// attributeCopyError keeps its cause — and stays a real failure.
type cancelFailure struct{ err error }

func (e *cancelFailure) Error() string { return e.err.Error() }
func (e *cancelFailure) Unwrap() error { return e.err }

// applyResolved executes resolved profile entries in dependency order:
// levels run sequentially, entries within a level run concurrently up to
// parallel workers. An entry whose dependency did not complete is skipped
// rather than moved — relocating the ancestor would carry the child's
// unmoved data inside the parent's move and strand the child's registry
// entry. Results are returned in input order regardless of execution
// order. With parallel == 1 entries run inline in schedule order, which
// for non-nested profiles is exactly the previous sequential behavior.
// The move function is injectable for tests; production passes mover.Move.
//
// Concurrency safety: mover.Move's shared-state touchpoints serialize
// themselves — registry mutations take exclusive flock locks (briefly
// blocking concurrent movers at the register step, never clobbering),
// pending-move records and manifests are per-operation ULID files, and
// the backup caches are mutex-guarded. Journal appends happen in the
// caller's move closure (runProfileApply), serialized the same way.
func applyResolved(resolved []profiles.ResolvedEntry, parallel int, move func(profiles.ResolvedEntry) error) (results []applyResult, failures int) {
	if parallel < 1 {
		parallel = 1
	}
	sched := profiles.PlanSchedule(resolved)
	results = make([]applyResult, len(resolved))
	for i, r := range resolved {
		results[i] = applyResult{Source: r.ExpandedSource, Dest: r.ResolvedDest}
	}
	sem := make(chan struct{}, parallel)
	for _, level := range sched.Levels {
		var wg sync.WaitGroup
		for _, i := range level {
			blocked := ""
			blockedBy := -1
			for _, d := range sched.Deps[i] {
				if !results[d].OK {
					blocked = fmt.Sprintf("dependency %s did not complete; skipping to avoid moving a nested tree", resolved[d].ExpandedSource)
					blockedBy = d
					break
				}
			}
			if blocked != "" {
				results[i].Error = blocked
				results[i].Skipped = true
				// A skip inherits the interruption attribution of the
				// dependency that blocked it (levels run in dependency
				// order, so that result is final): the cascade root is
				// what the user interrupted, and the skip is part of the
				// interruption rather than a real error.
				if blockedBy >= 0 && results[blockedBy].Interrupted {
					results[i].Interrupted = true
				}
				continue
			}
			run := func(i int) {
				if err := move(resolved[i]); err != nil {
					results[i].Error = err.Error()
					var cf *cancelFailure
					if errors.As(err, &cf) {
						results[i].Interrupted = true
					}
				} else {
					results[i].OK = true
				}
			}
			if parallel == 1 {
				run(i)
				continue
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				run(i)
			}(i)
		}
		wg.Wait()
	}
	for _, r := range results {
		if !r.OK {
			failures++
		}
	}
	return results, failures
}

func runProfileExport(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("profile export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	name := fs.String("name", "exported", "profile name")
	out := fs.String("out", "", "output file (default: stdout)")
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{"json": false, "name": true, "out": true})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover profile export [--name <name>] [--out <file>] [--json]")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile export [--name <name>] [--out <file>] [--json]")
		return 1
	}

	reg, err := registry.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	p := &profiles.Profile{
		Version: profiles.CurrentVersion,
		Name:    *name,
	}
	// Group entries by volume UUID.
	volMap := make(map[string]*disks.Volume)
	vols, _ := listExternal()
	for i := range vols {
		volMap[vols[i].UUID] = &vols[i]
	}

	// A profile carries a single volume reference, and Resolve applies it
	// to every entry without an explicit destination. Exporting a registry
	// that spans several disks would silently retarget all entries to the
	// first entry's disk on apply — refuse loudly instead of producing a
	// lossy profile (ADR-0006's round-trip claim only holds per volume).
	volumeIDs := map[string]string{} // uuid -> display name
	for _, e := range reg.Entries {
		volumeIDs[e.DiskUUID] = e.DiskName
	}
	if len(volumeIDs) > 1 {
		var names []string
		for uuid, name := range volumeIDs {
			names = append(names, name+" ("+uuid+")")
		}
		sort.Strings(names)
		fmt.Fprintf(os.Stderr, "error: the registry spans %d volumes (%s); a profile carries a single volume, so exporting would retarget every entry to one disk on apply — export per volume instead\n",
			len(volumeIDs), strings.Join(names, ", "))
		return 1
	}

	for _, e := range reg.Entries {
		p.Entries = append(p.Entries, profiles.Entry{
			Source: e.Source,
		})
		// Use the first entry's volume as the profile volume.
		if p.Volume.UUID == "" && e.DiskUUID != "" {
			p.Volume = profiles.VolumeRef{UUID: e.DiskUUID, Name: e.DiskName}
		}
	}

	if *asJSON {
		if err := contract.Write(w, "profile-export", p); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}

	if *out != "" {
		if err := profiles.Save(p, *out); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		fmt.Fprintf(w, "Exported %d entries to %s\n", len(p.Entries), *out)
	} else {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		fmt.Fprintln(w, string(data))
	}
	return 0
}

func runProfileDiff(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("profile diff", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover profile diff <file-a> <file-b>")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 2 {
		fmt.Fprintln(os.Stderr, "usage: extmover profile diff <file-a> <file-b>")
		return 1
	}

	a, err := profiles.Load(positionals[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	b, err := profiles.Load(positionals[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	diffs := profiles.Diff(a, b)
	if len(diffs) == 0 {
		fmt.Fprintln(w, "Profiles are identical.")
		return 0
	}
	fmt.Fprintf(w, "Differences (%d):\n", len(diffs))
	for _, d := range diffs {
		fmt.Fprintf(w, "  %s\n", d)
	}
	return 1 // differences found
}

func cmdDoctor(args []string) {
	os.Exit(runDoctor(os.Stdout, args))
}

// runDoctor classifies every entry with the shared status read model and
// exits 1 when any entry is not ok (offline counts as needing attention:
// the external copy cannot be verified until its disk mounts).
// doctorPayload is the `doctor --json` envelope body: the same shared
// read model the text table prints, plus the outcome of the size
// re-measurement pass.
type doctorPayload struct {
	Entries         []status.Entry `json:"entries"`
	Problems        int            `json:"problems"`
	UpdatedSizes    int            `json:"updated_sizes"`
	SizeUpdateError string         `json:"size_update_error,omitempty"`
}

func runDoctor(w io.Writer, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, positionals, err := splitInterspersed(args, map[string]bool{"json": false})
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: extmover doctor [--json]")
		return 1
	}
	if err := fs.Parse(flagArgs); err != nil || len(positionals) != 0 {
		fmt.Fprintln(os.Stderr, "usage: extmover doctor [--json]")
		return 1
	}

	reg, err := registry.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	vols, _ := listExternal()
	entries, _ := status.EvaluateAll(reg, vols)
	problems := 0
	for _, e := range entries {
		if e.Status != status.StatusOK {
			problems++
		}
	}
	if !*asJSON {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "STATUS\tSOURCE\tEXTERNAL")
		for _, e := range entries {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", cliRecoveryLabel(cliStatusLabel(e.Status), e.MoveRecovery), e.Source, e.ExternalPath)
		}
		tw.Flush()
	}

	// Backlog 004: re-measure external copies and update stale size_bytes.
	// Only entries whose external path is reachable can be measured; offline
	// or broken entries keep their recorded size. A >5% drift triggers an
	// update so normal filesystem noise (block allocation, metadata) does
	// not cause spurious writes.
	updated := 0
	_, sizeErr := registry.Mutate(func(r *registry.Registry) error {
		for _, se := range entries {
			if se.Status != status.StatusOK {
				continue
			}
			measured := measurePathSize(se.ExternalPath)
			if measured <= 0 {
				continue
			}
			recorded := se.RecordedSizeBytes
			if recorded > 0 {
				drift := float64(measured-recorded) / float64(recorded)
				if drift < 0 {
					drift = -drift
				}
				if drift <= 0.05 {
					continue
				}
			}
			for _, re := range r.Entries {
				if re.ID == se.ID {
					re.SizeBytes = measured
					updated++
					break
				}
			}
		}
		return nil
	})
	if sizeErr != nil {
		// The read model above is still valid; only the size refresh
		// failed. Report it loudly instead of swallowing it.
		fmt.Fprintf(os.Stderr, "doctor: warning: could not update size_bytes: %v\n", sizeErr)
	}
	if *asJSON {
		payload := doctorPayload{Entries: entries, Problems: problems, UpdatedSizes: updated}
		if sizeErr != nil {
			payload.SizeUpdateError = sizeErr.Error()
		}
		if err := contract.Write(w, "doctor", payload); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
	} else if updated > 0 {
		fmt.Fprintf(w, "doctor: updated size_bytes for %d entries.\n", updated)
	}

	if problems > 0 {
		fmt.Fprintf(os.Stderr, "doctor: %d entries need attention\n", problems)
		return 1
	}
	return 0
}

func cmdService(args []string) {
	if len(args) != 1 {
		// Exactly one subcommand, nothing else: extra arguments used to be
		// silently ignored (service install --json bogus installed anyway).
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
    %s move "$f"
done
osascript -e 'display notification "Move complete" with title "extmover"'</string>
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
</plist>`, binary)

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

func uninstallFinderService() error {
	home, _ := os.UserHomeDir()
	wf := filepath.Join(home, "Library", "Services", "Move to External.workflow")
	if err := os.RemoveAll(wf); err != nil {
		return err
	}
	fmt.Println("Uninstalled Finder Quick Action.")
	return nil
}

// usageText is the `help` output. It is a variable-shaped constant so tests
// can pin that every command is listed.
const usageText = `extmover — track files moved to external disks via symlinks

Usage:
  extmover                    open TUI
  extmover list [--json]      list tracked entries
  extmover status [--json]    live state of every entry (ok/offline/broken_*)
  extmover move <src> [--to <disk>] [--dry-run] [--json] [--progress-json]
                              plan (--dry-run) or perform a move
  extmover plan <root>... [--to <disk>] [--json]
                              show what could be moved out of the chosen
                              folders and what it would reclaim (strictly
                              read-only; SIGINT reports the partial scan,
                              exit 130)
  extmover undo [--dry-run|--apply] [--json] [--progress-json]
                              reverse the most recent move (no path: it
                              always targets the single latest move)
  extmover verify <src> [--baseline] [--json]
                              compare the external copy with its SHA-256
                              manifest (non-zero exit on any difference);
                              --baseline records the copy as it stands now
  extmover history [<src>] [--json]
                              show the append-only lifecycle journal (move,
                              undo, restore, repair, import), optionally
                              filtered to one source path
  extmover restore <src> [--keep] [--json] [--progress-json]
                              restore to original
  extmover repair [--plan] [<source>] [--json]
                              repair center: --plan shows every entry's
                              repair-center state, the bounded actions it
                              offers, and residue of interrupted operations
                              (read-only); without --plan, relink one source
                              after a fresh preflight re-check
  extmover import [<root>...] scan for existing symlinks
  extmover disks [--json]     list external disks
  extmover presets [--json] [--detected] [--sizes] [--progress-json]
                              list known safe-to-relocate data locations
                              (Xcode, Homebrew, npm, Docker, etc.);
                              --detected shows only those present on this Mac;
                              --sizes measures their disk usage (slow on
                              large caches); --progress-json emits NDJSON
                              per-candidate progress events to stderr
  extmover analyze <path> [--json] [--depth N] [--max-nodes N]
                              survey a directory tree's disk usage
                              (structured du; read-only)
  extmover profile validate <file> [--json]
                              validate a declarative profile
  extmover profile plan <file> [--json]
                              resolve a profile against mounted volumes
                              (dry-run; shows what would be moved)
  extmover profile apply <file> [--dry-run] [--json] [--parallel <n>]
                              execute all moves in a profile ("--dry-run"
                              prints the plan without moving anything)
  extmover profile export [--name <name>] [--out <file>] [--json]
                              export current registry as a profile
  extmover profile diff <file-a> <file-b>
                              show differences between two profiles
  extmover completion <bash|zsh|fish>
                              generate shell completion script
  extmover monitor [--json] [--watch] [--interval <dur>] [--backend auto|polling|fsevents] [--auto-resolve]
                              scan for symlink conflicts (replaced,
                              retargeted, missing); --watch detects changes
                              via FSEvents when available (auto), else polls
  extmover doctor [--json]    verify all entries (and re-measure stale
                              recorded sizes)
  extmover version [--json]   show build and JSON contract version
  extmover service install|uninstall  manage Finder Quick Action
`

// commandUsage maps each command to the one-line usage printed by
// `extmover <command> --help`. TestCommandUsageCoversDispatchedCommands
// pins this map against the commands main actually dispatches, so a new
// command cannot ship without a help line.
var commandUsage = map[string]string{
	"list":       "usage: extmover list [--json]",
	"status":     "usage: extmover status [--json]",
	"move":       "usage: extmover move <src> [--to <disk>] [--dry-run] [--json] [--progress-json]",
	"plan":       "usage: extmover plan <root>... [--to <disk>] [--json]",
	"undo":       "usage: extmover undo [--dry-run|--apply] [--json] [--progress-json]",
	"verify":     "usage: extmover verify <src> [--baseline] [--json]",
	"history":    "usage: extmover history [<src>] [--json]",
	"restore":    "usage: extmover restore <src> [--keep] [--json] [--progress-json]",
	"repair":     "usage: extmover repair [--plan] [<source>] [--json]",
	"import":     "usage: extmover import [<root>...]",
	"disks":      "usage: extmover disks [--json]",
	"presets":    "usage: extmover presets [--json] [--detected] [--sizes] [--progress-json]",
	"analyze":    "usage: extmover analyze <path> [--json] [--depth N] [--max-nodes N]",
	"profile":    "usage: extmover profile <validate|plan|apply|export|diff> ...",
	"completion": "usage: extmover completion <bash|zsh|fish>",
	"monitor":    "usage: extmover monitor [--json] [--watch] [--interval <dur>] [--backend auto|polling|fsevents] [--auto-resolve]",
	"doctor":     "usage: extmover doctor [--json]",
	"version":    "usage: extmover version [--json]",
	"service":    "usage: extmover service install|uninstall",
}

// helpFlag returns the command's usage line when args contain -h or
// --help, so main can answer `extmover <command> --help` uniformly before
// the command's own parser sees the flag. An arg that follows another
// flag is skipped: it may be that flag's VALUE (`profile export --name
// --help` sets the name, it does not ask for help), and main must not
// hijack flag values the command's own parser would consume (fresh-review
// finding F21). This mirrors what the command parser would do with the
// same args.
func helpFlag(command string, args []string) (string, bool) {
	prevFlag := false
	for _, arg := range args {
		if (arg == "--help" || arg == "-h") && !prevFlag {
			usage, ok := commandUsage[command]
			return usage, ok
		}
		prevFlag = strings.HasPrefix(arg, "-") && arg != "--help" && arg != "-h"
	}
	return "", false
}

func printUsage() {
	fmt.Print(usageText)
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
