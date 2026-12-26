#!/bin/sh
# extmover one-line installer — the `curl ... | sh` pattern.
#
# Downloads the release CLI binary, verifies its SHA-256 against the
# release's SHA256SUMS, and only then installs it. No sudo, no eval, no
# world-writable temp paths; a checksum mismatch refuses the install.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/goniszewski/extmover/main/install.sh | sh
#
# Environment overrides:
#   INSTALL_DIR   destination directory   (default: $HOME/bin)
#   VERSION       release tag             (default: latest)
#   GITHUB_TOKEN  Bearer token for the download (required while the
#                 repository is private — anonymous curl gets a 404)
#   BASE_URL      artifact base URL override (mirrors, local testing);
#                 when set, VERSION is ignored and assets are fetched
#                 from $BASE_URL/extmover and $BASE_URL/SHA256SUMS
#
# Trust model, stated honestly: the script itself arrives over the same
# HTTPS connection as the binary, so the trust root is github.com. The
# in-script checksum guards against corruption and casual tampering of
# the download, not against a compromised source. The script is versioned
# in the repository so it can be audited before piping it to sh.

set -eu

REPO="goniszewski/extmover"
VERSION="${VERSION:-latest}"
INSTALL_DIR="${INSTALL_DIR:-$HOME/bin}"

fail() {
    echo "install: error: $*" >&2
    exit 1
}

if [ -n "${BASE_URL:-}" ]; then
    ARTIFACT_BASE="$BASE_URL"
elif [ "$VERSION" = "latest" ]; then
    ARTIFACT_BASE="https://github.com/$REPO/releases/latest/download"
else
    ARTIFACT_BASE="https://github.com/$REPO/releases/download/$VERSION"
fi

# curl wrapper: optional Bearer token (private repo), clear failure message.
download() {
    url="$1"
    dest="$2"
    if [ -n "${GITHUB_TOKEN:-}" ]; then
        curl -fsSL -H "Authorization: Bearer $GITHUB_TOKEN" "$url" -o "$dest" \
            || fail "download failed: $url"
    else
        curl -fsSL "$url" -o "$dest" \
            || fail "download failed: $url
If the repository is private, anonymous downloads 404 — set GITHUB_TOKEN
or download the assets from the release page and run this script locally."
    fi
}

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/extmover-install.XXXXXX")
trap 'rm -rf "$TMP_DIR"' EXIT HUP INT TERM

echo "install: fetching extmover CLI from $ARTIFACT_BASE"
download "$ARTIFACT_BASE/extmover" "$TMP_DIR/extmover"
download "$ARTIFACT_BASE/SHA256SUMS" "$TMP_DIR/SHA256SUMS"

# Verify BEFORE installing: scope the sums file to the CLI line (it also
# lists the DMG, which may not be downloaded) and check from the temp dir.
SUM_LINE=$(grep ' extmover$' "$TMP_DIR/SHA256SUMS" || true)
[ -n "$SUM_LINE" ] || fail "SHA256SUMS contains no extmover line — refusing to install"
if ! (cd "$TMP_DIR" && echo "$SUM_LINE" | shasum -a 256 -c - >/dev/null); then
    fail "checksum mismatch for the downloaded binary — refusing to install"
fi
echo "install: checksum verified"

mkdir -p "$INSTALL_DIR" || fail "cannot create $INSTALL_DIR"
install -m 755 "$TMP_DIR/extmover" "$INSTALL_DIR/extmover" \
    || fail "cannot write $INSTALL_DIR/extmover"

cat <<EOF
install: extmover installed to $INSTALL_DIR/extmover

Next steps:
  extmover                                 # launch the TUI
  extmover service install && killall Finder   # Finder Quick Action

The macOS app is a separate local build, not an automatic release
asset: make -C macos dmg produces dist/Extmover-<version>.dmg
(drag Extmover to Applications; ad-hoc signed — right-click → Open on
first launch of a downloaded copy).
EOF
