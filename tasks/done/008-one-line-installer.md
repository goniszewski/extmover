# One-line `curl | sh` installer

Popular tools (rustup, Homebrew) offer a one-line install; extmover had only
manual download or build-from-source.

**Proposed change**
- `install.sh` at repo root: download the release CLI + SHA256SUMS, verify
  the checksum BEFORE installing, install to ~/bin (INSTALL_DIR override),
  no sudo/eval, clear failure messages, VERSION/BASE_URL/GITHUB_TOKEN
  env overrides
- Upload as a release asset so `releases/latest/download/install.sh` works
- README quickstart leads with the one-liner

## Resolution — DONE (verified 2026-12-22)

Implemented and tested: happy path (local BASE_URL mirror) installs after
checksum verification; tampered binary refused with nothing installed;
missing assets and 404s fail with clear messages; the script runs correctly
piped via stdin (`cat install.sh | sh`). Uploaded to the v0.1.0 draft
release as an asset. README quickstart leads with the one-liner, written
for the public-repo state (repo going public; the script's GITHUB_TOKEN
support remains for private mirrors). Trust model documented honestly in
the script header and README: checksums guard corruption/tampering, the
HTTPS connection to GitHub is the trust root.

Go-live note: the one-liner's asset downloads resolve via
`releases/latest/download/...`, which requires the release to be PUBLISHED
(draft assets 404 even for authenticated owners — verified). Publishing the
draft also creates the v0.1.0 tag on develop.
