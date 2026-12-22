# extmover — agent instructions

## CI policy

CI runs locally first: run lint, typecheck, tests and build on your own
machine before pushing (`go build ./...`, `go vet ./...`, `go test ./...`,
`make -C macos test`). Hosted GitHub Actions spending is limited — do not
add or re-enable hosted workflows unless they finish in about a minute,
and do not increase CI spending.

## Safety rules for agents

- Never run moves, restores, repairs, or imports against real user data,
  the real registry/journal (`~/Library/Application Support/extmover/`),
  or real external volumes. Use fixtures, temporary directories, and a
  disposable `HOME` (`t.Setenv("HOME", ...)` in Go tests).
- The move engine's refusal paths are the product: when changing them,
  add regression tests that prove refused operations leave the
  filesystem and registry byte-identical.
- The macOS app never writes the registry directly; only the CLI child
  process does, after explicit user confirmation. Keep the app's
  `WriteCommand` allowlist in lockstep with the CLI's actual flags.
