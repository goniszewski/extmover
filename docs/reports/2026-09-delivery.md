# extmover — September 2026 delivery report

## Scope and evidence basis

- **Reporting window:** 2026-09-01 through 2026-09-30, Europe/Warsaw. Work first landed in October is listed separately and is **not** counted as September delivery.
- **Repository / HEAD at time of writing:** `scripts/extmover`, branch `develop`, HEAD `25f5266005172e10233ab4b50b9f8880870f12bd` (commit dated 2026-10-03 02:14 +0200). This commit train had already been pushed to `origin/develop` before this report was written; the dated push chronology is recorded below.
- **Evidence cutoff:** 2026-10-03. Sources used, all read-only: local Git history (complete from the initial 2026-06-29 commit), the per-packet report files recorded in central shift evidence under the dated directories `2026-09-07` … `2026-09-30`, the central in-review adjudication follow-ups file for extmover (2026-09-16), and the repository README at HEAD. No app was launched and no tests were run for this report.
- **Acceptance caveat:** a commit date proves that work landed, not that it was accepted. Several September packets state explicitly in their reports that supervisor acceptance is a remaining owner gate ("nothing here is self-accepted"). Where a review verdict is recorded centrally it is cited as such; otherwise the packet is reported as *implemented and committed, acceptance pending*. The 2026-09-16 in-review adjudication is the only dated central review record consulted that issued verdicts (`promote` for `feature-extmover-finder-actions` and `EXT-F08-verify-command`; `owner_gate` for `2026-09-09-extmover-app-06-native-readonly-shell`).
- **Uncommitted baseline:** at HEAD, 8 files are modified and unstaged (`README.md`, `internal/mover/drift_test.go`, `manifest.go`, `manifest_test.go`, `mover.go`, `undo_test.go`, `verify.go`, `xattr_darwin.go`). They pre-date this report (they are recorded as pre-existing in the 2026-09-30 packet reports), were preserved untouched, and are **not** part of the September delivery described here.
- **Scope of projects:** this report covers extmover only, per this packet's narrowed scope. It makes no claims about the window's other projects. In particular, nothing is claimed about Space Energy here: it was not inspected in this packet, and the packet records that it has no Git history — any September statement about it must come from its own evidence, which this report does not have.

## Product and implementation stack

extmover moves files and directories to an external disk, replaces them with symlinks, and tracks every move in a persistent registry with repair, restore, verify and history tooling. Three runtimes shipped or advanced in September:

- **Go CLI** (`cmd/extmover`) — the complete lifecycle: `move`, `undo`, `restore`, `repair` (repair center), `verify`, `plan`, `import`, `status`, `history`, `disks`, `doctor`, `service`. Go 1.22 (pinned in `go.mod`), versioned v1 JSON envelopes with an additive-tolerance contract (`internal/contract`).
- **Go TUI** (`internal/ui`) — Bubble Tea v1.3.4 / Lip Gloss v1.1.0: list, move/restore flows, disks panel, filter, help. Inspect-and-act surface; it has no plan view for repair yet (see unresolved items).
- **Native macOS app** (`macos/`) — AppKit + SwiftUI menu-bar status item with popover, Manager window, Settings; strictly read-only over the bundled CLI's JSON read models (the CLI child is the only registry writer). Built with `make -C macos all`; local ad-hoc packaging. This report did not install or launch the app. A local Applications bundle exists at the October review; its historical installation date/build remains unverified here (see below).

The Finder Quick Action (`finder-service/`) predates September (initial commit `dde64dd`); September work put it on the same shared preflight and classifier as every other entry point.

## What September delivered

Commits are grouped by theme; all are on `develop` with commit dates in the window.

### Core hardening and lifecycle completion (early in the month)

- **2026-09-03:** TUI guards against an unloaded registry, false `OK` status fixed, exec bit fix (`e479333`); free-space pre-flight, internal-volume filter, and the `doctor` exit-code gate (`3b40cfb`), with doctor's exit code documented and a stale "size sane" claim dropped (`ca0a7bd`).
- **2026-09-10:** `move` accepts flags after the source path (`e69dd57`).
- These landed directly on `develop` before the per-packet commit rule existed (introduced 2026-09-18).

### Core subsystems batch (implemented 09-09…09-15, landed as one sweep)

`937afe8` (2026-09-18, "sweep uncommitted pre-2026-09-18 work") committed the tree left by shift workers whose briefs predate the per-packet commit rule. Its own message records that provenance. Contents, traceable to dated central packets:

- Registry locked atomic transactions, contract v1, repair source safety, content fidelity, status/dry-run read models, native read-only app shell — packets `2026-09-09-extmover-app-01` … `-06` (evidence dated 2026-09-09/10, plus the 2026-09-10 registry-repair integration audit).
- `undo` (`internal/mover/undo.go`) — packet `EXT-F07-undo-last-move` (2026-09-13).
- `verify` with SHA-256 manifests beside the registry and `--baseline` — packet `EXT-F08-verify-command` (2026-09-14, work dated 09-15); **verdict `promote`** in the 2026-09-16 adjudication.
- The append-only lifecycle journal and `history` — packet `EXT-F09-move-journal` (2026-09-14).
- Low-space warning (global + per-volume thresholds, additive `low_space` registry key), the shared five-state classifier (`internal/status`), TUI actions, and the first `macos/` app sources.

### Repair center, planner, and drift safety (2026-09-26…09-27)

- **Repair center:** `repair --plan` read model (per-entry repair states, bounded offered actions with exact paths/byte counts, interrupted-operation residue, registry-only crash-window completion) plus the fresh in-transaction preflight that refuses stale plans — `dbe8e61`, packet `feature-extmover-repair-center`.
- **Reclaimable-space planner:** read-only `plan <root>...` with physical/logical byte accounting (hard-link-aware), structural denylist and registry-managed/external-link exclusions, per-root refusals, SIGINT partial results — `5617c9f`, packet `feature-extmover-reclaimable-space-planner`.
- **Restore/undo refuse stored-manifest drift before promoting external bytes; late `--keep` honoured** — `2288e07`, packet `EXT-0924-B01-restore-undo-refuse-manifest-drift`. This also closed the long-standing "restore `--keep` silently deletes the external copy" finding from the 2026-09-10 audit (its F1).
- **Registry refuses writes when the target path or parent is swapped to a symlink** (identity-pinned save) — `50473f7`, packet `EXT-0927-registry-symlink-swap-refusal`.
- **Stored-manifest reads bounded** (Stat gate, size limit, single-JSON-document requirement) — `c2ec5c1`, packet `EXT-0927-manifest-stream-bounds`.
- **Import refuses volume-root links and relative sources; restore refuses mount-point external paths** — `e6b9c4a`, packet `EXT-0924-B02-import-refuses-volume-root-and-relative-sources`.

### TUI and classifier convergence (2026-09-20…09-28)

- Lifecycle history recorded for every entry point via one journaling path (`fecb838`, 09-20); TUI switched to `journal.Event` so TUI moves journal exactly like CLI moves (`9c9c7b4`, 09-21).
- Table cell padding reserved when sizing the list source column — fixes the Status column truncation raised by the 2026-09-16 adjudication follow-up (`a82ba14`, 09-21).
- Shared status classifier: `list`, `doctor` and the TUI list route through `internal/status.Evaluate`, so the surfaces cannot disagree (`59eeabe`, packet `EXT-0924-B03`).
- TUI keeps a running move/restore on screen and streams progress (`df21724`, `EXT-0924-T1`); filter owns `q` and Loading ends on both startup loads (`a5e98e5`, `EXT-0924-T2`); list cursor re-anchors by entry ID and paths truncate by display width (`dff7e75`, `EXT-0924-T3`).
- Sleeping-disk misclassification fixed: an intact imported relative link classifies `offline`, not `broken_symlink`, while its disk sleeps, backed by a mount-storm negative control (`67a2b1b`, packet `Q28-EXT-boundary-hunt-1`, with a reproduced→fixed chain and adversarial controls).
- Preview→mutation TOCTOU closed for `move`: a lapse of source/destination between preflight and first write now refuses as a typed `*PlanError` before any write (`4a9c3dc`, packet `Q28-EXT-boundary-hunt-2`).
- README rewritten for truthfulness against the implemented CLI (native app section, test entry point) (`7b3622e`, packet `Q28-EXT-readme-truth-and-runbook`, 09-29).

### Native macOS app (2026-09-18…09-30)

- App sources first landed in the 09-18 sweep; lifecycle history and menu-app refinement followed (`fecb838`, 09-20).
- App runs as a menu-bar agent with an AppKit-owned Manager window (`5834a6a`, packet `EXT-0924-app-09-menubar-only-status-item`, 09-24); the Dock and app menu were restored alongside the status item one review later (`1865db6`, 09-26) — the menu-bar-only direction was reversed within the month, and the README documents the final posture.
- A direct second launch hands off to the running instance via LaunchServices reopen and exits without installing a duplicate status item or watcher (`56727c8`, packet `EXT-0923-app-08-reopen-and-presence-recovery`, 09-30; its report records an Xcode-license incident that the owner resolved mid-shift, and two stale doc lines outside that packet's boundary).
- Diagnostic groundwork: verify/history v1 envelope decoding with golden fixtures (`9572f46`, packet `Q30F-EXT-diagnostic-contracts`) and a bounded diagnostic runner seam (`4f3ab91`, packet `Q30F-EXT-bounded-diagnostic-runner`), both 09-30.
- Manager filters by attention, disk and path (`6216eaa`, packet `Q30F-EXT-manager-filters`, 09-30 23:31 — inside the window; its report confirms the 8 pre-existing dirty files were not absorbed).

## Later work: October verification and repair (not September delivery)

The first days of October verified, repaired and extended the September features; they are listed here so September claims stay separable: Manager entry diagnostics view with on-demand verify + history (`6dce90d`, 10-01, continuing packet `Q30F-EXT-manager-diagnostics` opened 09-30), CLI path health in Settings (`1e0e6fb`), mount-watcher teardown delivery fix (`55adbcc`), stale-diagnostic rejection across entry lifetimes (`0833e51`), status-item ownership release in teardown (`a818ca5`), single-instance stale-owner refusal (`aab6f7c`), pinned manager-window lifecycle tests (`9a4213a`), and verify-outcome docs classifying unreadable registries as unverifiable (`25f5266`). The two long-standing hosted-XCTest popover-close failures on this host were reclassified in October central evidence as a locked-screen shield artifact, not a product defect.

## Acceptance and publication status

- **Pushed commits:** the local `origin/develop` reflog records `update by push` for `1865db6` on 2026-09-26 10:44:08, `2288e07` on 09-27 14:50:24, `a5e98e5` on 09-28 09:19:48 and `7b3622e` on 09-29 13:12:15 (all +0200). October pushes followed: `6216eaa` on 10-01 08:45:25, `b5e9b0f` on 10-01 09:12:53, `0833e51` on 10-02 11:19:55 and the report's baseline `25f5266` on 10-03 08:56:27, before the report start at 17:48:54. These are publication of Git commits, not proof of supervisor acceptance, a release or deployment. No release or merge receipt was established by this document.
- **Local installation:** read-only metadata on 2026-10-04 confirms an existing `/Applications/Extmover.app` with bundle identifier `dev.goniszewski.extmover.app`. Its Info.plist modification time is 2026-09-26 10:40:39 +0200; a file timestamp is **not** an installation receipt. The exact historical installation date/build and release provenance remain unverified. The former categorical "never installed" claim was unsupported and is withdrawn.
- Dated review verdicts found: `promote` for the Finder-actions packet and `EXT-F08-verify-command`, and `owner_gate` for `2026-09-09-extmover-app-06-native-readonly-shell` (removable-volumes TCC prompt and a live VoiceOver traversal remained owner-gated; no September evidence closes that gate) — all from the 2026-09-16 adjudication. Every later packet's own report states supervisor acceptance as a remaining gate.
- Of the five 2026-09-16 adjudication follow-up items: the Status-column truncation was fixed in-window (`a82ba14`); the `internal/ui/styles.go` formatting wart is gone at HEAD (verified by `gofmt -l` — clean); two are `/tmp` hygiene items outside the repository; the app-06 owner gate stands as above.

## Unresolved defects and gates (evidence-backed, open at HEAD unless noted)

1. **TUI repair bypasses the CLI's repair-preflight gate.** The TUI's `f` calls `mover.Repair` directly; the admissibility gate `repairPreflightRefusal` lives in package `main` (`cmd/extmover/main.go:1734`) and is unreachable from `internal/ui`. On a healthy row the TUI reports `✓ Repaired` and journals a repair that never happened — a direct divergence between acting surfaces and journal pollution. Recorded with runtime evidence in the 2026-09-29 workflow-complexity audit (candidate simplification S1); verified still open at HEAD by grep (gate exists only in `cmd/extmover`).
2. **No TUI plan step for repair.** `BuildRepairPlan` has no TUI surface; the one-keypress blind `f` is the opposite ceremony of the CLI's four-step informed journey (same audit, candidate S2).
3. **The macOS app cannot act.** `repair_safe`/`restore_safe` are published in the status read model for GUIs to gate buttons on, but no GUI consumes them; resolution always detours through the terminal (same audit, candidate S3 — explicitly an owner decision against the read-only app stance).
4. **Restore/repair in-engine TOCTOU class deferred.** `Q28-EXT-boundary-hunt-2` fixed the window for `Move` and recorded, as deliberately out of scope, that `Restore`'s late `os.Remove` and `Repair`'s blind `os.Rename` can still destroy a real file swapped in mid-operation; `undo`'s missing mount-point guard is the same family (also noted 2026-09-28).
5. **Three candidate defect proposals from the lifecycle bug hunt** (packet `2026-09-12-bughunt-extmover`, executed 2026-09-27, written centrally as `candidate`): move over an already-tracked source silently leaves the new data untracked; a registry transaction failure after restore's destructive phase strands a permanent phantom entry; `undo` reverses imported entries (deleting the external copy of pre-existing user data). No September commit claims these fixes; they await planner adjudication.
6. **Dead TUI volume-refresh plumbing.** `refreshVolsMsg` (`internal/ui/app.go`) has no production sender, so displayed status can go stale until an operation runs; actions stay safe because each re-derives state. Recorded 2026-09-29; still open at HEAD (verified by grep — only definition, handler and tests reference it).
7. **Owner gates:** supervisor acceptance where not established by dated independent review; the app-06 removable-volumes TCC prompt and live VoiceOver traversal; visual closeout selection (see below). Already-pushed commits do not close these gates.

## Next milestone

The natural next slice, directly from the September evidence: (1) adjudicate and land S1 — move the repair-admissibility gate out of package `main` so the TUI's `f` refuses like the CLI and stops journaling non-events (smallest, correctness-critical); (2) give the TUI the repair plan view reusing `BuildRepairPlan` (S2); (3) the Manager diagnostics journey continued into October (verify/history envelopes, runner seam and filters shipped 09-30 are its groundwork); (4) owner decisions: app action buttons vs. the read-only stance (S3), the bug-hunt proposals, and the app-06 TCC/VoiceOver gate; (5) an independent supervisor acceptance sweep where verdicts are missing. The existing push train is recorded above; publication and acceptance remain separate.

## Visuals

Pending — not applicable in-repo. The repository contains no tracked screenshots (none exist anywhere in the tree at HEAD), and adding image files is outside this report's write boundary; the 2026-09-30 central closeout selected no extmover captures (highlight budget), so no verified historical capture is available for reuse either. Suggested closeout scenes (current HEAD build, 1–3 assets, within the closeout window): (1) TUI list showing a mix of `OK/OFFLINE/BAD LINK/NO COPY/BROKEN` rows with the disks panel open; (2) `extmover repair --plan` text output for a link-broken entry showing offered actions and residue; (3) the menu-bar popover plus Manager window with a `StateChip` warning row and the new filters. Captions must state capture date and build; current-HEAD captures only.

## Validation record

- Current HEAD recorded: `25f5266` (full SHA above), branch `develop`, dirty baseline (8 files) and untracked (none) recorded before writing.
- `git diff --check` — clean (exit 0). `gofmt -l` on touched-adjacent packages — clean.
- All relative links in this report verified to resolve from `docs/reports/`: [../../README.md](../../README.md), [../../macos/README.md](../../macos/README.md), [../../LICENSE](../../LICENSE). Commit SHAs verified with `git log`/`git show`; packet trailers verified with `git log --format='%(trailers)'` for every commit cited by packet.
- **Review correction, 2026-10-04:** publication claims were checked with `git reflog show --date=iso refs/remotes/origin/develop -8`; all eight entries say `update by push`. The coordinator's read-only `git ls-remote origin refs/heads/develop` returned the report baseline `25f5266005172e10233ab4b50b9f8880870f12bd`. Live bundle metadata was read without launching, installing or changing it. Supplemental checks are recorded in central `reports/2026-10-04-promotion-recovery/native-repairs.json`.
- Evidence limits restated: original implementation claims use local Git history and central worker reports plus the one dated adjudication; the October correction additionally uses the dated remote-tracking reflog, read-only remote-head evidence and live local bundle metadata. Supervisor verdicts for most September packets were not established by this document. The original evidence cutoff remains 2026-10-03; the later correction does not turn current installation metadata into historical installation proof.
