# Security policy

## Supported versions

The latest release on `main` is supported. Older tags receive fixes only
when they are cheap to backport.

## Reporting a vulnerability

Please report suspected vulnerabilities privately rather than in a public
issue: use [GitHub Security Advisories](https://github.com/goniszewski/extmover/security/advisories/new)
("Report a vulnerability") or contact the maintainer directly. Include the
version (`extmover version --json`), the steps to reproduce, and — for
data-safety issues — exactly which paths were involved. Do not attach real
user data; synthetic fixtures are enough.

## Trust model

ExtMover is a local tool with **no network surface**: it spawns no servers
and makes no outbound connections. Its security posture rests on these
properties:

- **The CLI is the only writer.** The macOS app and the TUI never touch
  the registry, journal, or relocated data directly; every mutation goes
  through the CLI child process, and the app can only express an
  allowlisted set of commands (`WriteCommand`), each behind an explicit
  user confirmation.
- **Nothing is overwritten.** Moves publish to a private staging
  directory and refuse if the destination appeared meanwhile; restores,
  undos, and repairs re-validate the source link immediately before every
  destructive step and refuse on any drift, retarget, or foreign file.
- **Copies are hash-verified.** Every copy is checked against a SHA-256
  manifest (content, size, mode, symlink targets, xattrs) before anything
  destructive happens; drift from the move-time manifest refuses
  restore/undo until re-baselined with `extmover verify <src> --baseline`.
- **Interrupted operations are discoverable, never auto-cleaned.** A
  pending-move record survives crashes; `repair --plan` lists it
  read-only and offers no automatic delete, overwrite, merge, or relink.
- **Argument arrays only.** Every subprocess spawn uses an argument
  array, never a shell.

## Known limits (by design)

- **A symlink is not a backup.** The external disk must be covered by
  Time Machine or another copy; if it dies, the links sleep with it.
- The macOS app is ad-hoc signed (no Apple Developer account); a
  downloaded copy prompts once — right-click → Open accepts it. Verify
  release artifacts against the release's `SHA256SUMS`.
- `install.sh` pipes from HTTPS to `sh`; the trust root is the TLS
  connection to GitHub, same as any `curl | sh` installer. The script is
  versioned in this repo for audit.
