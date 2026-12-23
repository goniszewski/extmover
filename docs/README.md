# Documentation

Welcome to the Extmover documentation. For the project overview and
screenshots, start with the [README](../README.md).

## Guides

| Document | Description |
| --- | --- |
| [CLI Reference](cli-reference.md) | Every command, the JSON output contract, status/repair read models, and safety mechanics |
| [Man Page](extmover.1) | Traditional Unix man page (`man ./docs/extmover.1`) |

## Architecture

Architecture Decision Records (ADRs) live in [`adr/`](adr/). Significant
decisions are numbered `NNNN-short-slug.md` with Context / Decision /
Consequences.

| ADR | Title |
| --- | --- |
| [0001](adr/0001-cancellation.md) | Cancellation |
| [0002](adr/0002-hash-algorithm-evaluation.md) | Hash algorithm evaluation |
| [0003](adr/0003-structured-progress.md) | Structured progress |
| [0004](adr/0004-filesystem-limits.md) | Filesystem limits |
| [0005](adr/0005-preset-discovery.md) | Preset discovery |
| [0006](adr/0006-declarative-profiles.md) | Declarative profiles |
| [0007](adr/0007-backup-safety-warnings.md) | Backup safety warnings |
| [0008](adr/0008-monitoring-self-healing.md) | Monitoring & self-healing |
| [0009](adr/0009-release-engineering.md) | Release engineering |
| [0010](adr/0010-swiftui-gui-write-operations.md) | SwiftUI GUI write operations |
| [0011](adr/0011-fsevents-real-time-monitoring.md) | FSEvents real-time monitoring |
| [0012](adr/0012-opt-in-conflict-auto-resolution.md) | Opt-in conflict auto-resolution |
| [0013](adr/0013-parallel-profile-apply.md) | Parallel profile apply |
| [0014](adr/0014-transfer-view-modes-match-cli.md) | Transfer view modes match CLI |
| [0015](adr/0015-automated-formula-updates.md) | Automated Homebrew formula updates |

## Security

- [Security Policy](../SECURITY.md) — trust model, reporting, known limits
- [Security Review](security-review-2026-10-09.md) — October 2026 review

## Development

- [Contributing Guide](../CONTRIBUTING.md) — setup, ground rules, workflow
- [Agent Instructions](../AGENTS.md) — CI policy and safety rules for AI agents
- [Changelog](../CHANGELOG.md) — release history

## Assets

Screenshots and fixtures used in the README live in [`assets/`](assets/).
They regenerate from synthetic demo data (fictional user `demo`, disk
"Samsung T7") — see `docs/assets/fixtures/` and the app's DEBUG capture mode
(`macos/App/DebugCapture.swift`).
