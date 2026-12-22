# Contributing to ExtMover

Thanks for helping improve ExtMover. This project moves real user data,
so correctness and data safety outrank feature velocity.

## Development setup

- **CLI (Go 1.22+):** `make build` → `bin/extmover`; `go vet ./...` and
  `go test ./...` must pass.
- **macOS app (Xcode):** `make -C macos test` runs the Swift tests and
  builds the app; `make -C macos dmg` produces the ad-hoc-signed DMG.
  If `xcodebuild` reports that only Command Line Tools are active, point
  it at a full Xcode:
  `DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer make -C macos test`.

## Ground rules

- **Never test against real data.** Use fixtures, `t.TempDir()`, and a
  disposable `HOME` (`t.Setenv("HOME", ...)`). Never touch the real
  registry/journal (`~/Library/Application Support/extmover/`) or real
  external volumes.
- **Refusals are the product.** When changing a move/restore/undo/repair
  path, add regression tests proving a refused operation leaves the
  filesystem and registry byte-identical.
- **No silent no-ops.** The UI must never offer a mode the CLI does not
  implement, and the CLI must never accept a flag it ignores. Keep the
  app's `WriteCommand` allowlist in lockstep with the CLI's real flags.
- **No new dependencies or hosted CI spending** without discussion;
  CI runs locally first (see [AGENTS.md](AGENTS.md)).

## Workflow

- Branch from `develop`; `main` is the release line. Keep commits small,
  coherent, and in the conventional style the history uses
  (`fix(mover): …`, `feat(macos): …`, `docs(adr): …`).
- Significant decisions get an ADR in [docs/adr/](docs/adr/) (numbered,
  `NNNN-short-slug.md`, with Context / Decision / Consequences).
- Task tracking lives on the Markdown board in [tasks/](tasks/)
  (`backlog/`, `todo/`, `in-progress/`, `blocked/`, `done/`).
- Update the docs you changed behavior in: `README.md`,
  `docs/cli-reference.md`, `docs/extmover.1`, and shell completions
  (`cmd/extmover/completion.go`) all describe the same CLI.

## Tests

- Go: table-driven tests beside the code (`*_test.go`); the mover tests
  substitute seams (`copyPath`, registry commit) to simulate corruption,
  cancellation, and mid-flight retargets — prefer that over slow real
  copies.
- Swift: XCTest under `macos/Tests/` with JSON fixtures in
  `macos/Tests/Fixtures/`; the project uses file-system-synchronized
  groups, so new files are picked up automatically.
- Some `CLIRunnerDualPipeTests` spawn real child processes and can hang
  in restricted environments; if a run stalls there, re-run — and say so
  in your PR rather than deleting the test.
