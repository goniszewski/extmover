#!/bin/sh
# scripts/formula.sh — Homebrew formula release automation for extmover.
#
# The formula's `version` and `sha256` fields must always describe a real,
# published release artifact — never a placeholder stub. This script is the
# single writer of those fields:
#
#   update VERSION TARBALL [FORMULA]  Rewrite version + sha256 from the built
#                                     release tarball (idempotent).
#   check  VERSION TARBALL [FORMULA]  Verify the formula matches the tarball;
#                                     exit 1 on mismatch. Never modifies.
#   lint   [FORMULA]                  Fail on placeholder stubs or malformed
#                                     version/sha256 fields.
#
# VERSION accepts v1.2.3 or 1.2.3; dirty git-describe strings are rejected.
# FORMULA defaults to Formula/extmover.rb at the repository root.
#
# At release time the maintainer runs `update` locally against the exact
# tarball being published and commits the result, so the tap always serves
# the real SHA-256 of the published artifact (builds differ between
# machines — Go toolchain and build paths are embedded — so the checksum
# must come from the exact published tarball). No hosted workflow writes
# the formula. `make formula` runs the same update; `make formula-check`
# runs `lint` in CI on pull requests and locally before pushing.

set -eu

ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
FORMULA_DEFAULT="$ROOT/Formula/extmover.rb"
PLACEHOLDER='PLACEHOLDER_REPLACE_WITH_ACTUAL_SHA256_ON_RELEASE'

fail() { echo "formula.sh: error: $*" >&2; exit 1; }
info() { echo "formula.sh: $*"; }

abspath() {
  case "$1" in
    /*) echo "$1" ;;
    *)  echo "$PWD/$1" ;;
  esac
}

# normalize_version VERSION -> prints X.Y.Z (leading "v" stripped).
normalize_version() {
  case "$1" in
    *dirty*) fail "refusing dirty git-describe version '$1' (pass a clean tag, e.g. v1.2.3)" ;;
  esac
  if echo "$1" | grep -Eq -e '-[0-9]+-g[0-9a-f]+$'; then
    fail "version '$1' looks like git-describe output, not a release tag"
  fi
  echo "$1" | grep -Eq -e '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' \
    || fail "version '$1' is not a release tag (expected v?X.Y.Z)"
  echo "${1#v}"
}

file_sha256() {
  shasum -a 256 "$1" | awk '{print $1}'
}

# check_asset_name VERSION TARBALL FORMULA -> fails unless the tarball's
# file name equals the asset name the formula URL will request for that
# version. Without this, a tarball named differently from the URL asset
# (e.g. extmover-1.2.3-... vs extmover-v1.2.3-...) updates the formula
# greenly while every brew install 404s (fresh-review finding F20). The
# expected name is derived from the formula's own url line with #{version}
# interpolated, so the check follows the formula rather than duplicating
# its naming pattern.
check_asset_name() {
  ver=$1; tarball=$2; formula=$3
  url_line=$(grep -E '^[[:space:]]*url "' "$formula" | head -1)
  [ -n "$url_line" ] || fail "no url line found in $formula"
  case "$url_line" in
    *'#{version}'*) ;;
    *) fail "url line in $formula does not interpolate #{version}; cannot verify the asset name" ;;
  esac
  expected_url=$(echo "$url_line" | sed "s/#{version}/$ver/g")
  expected_asset=${expected_url##*/}
  expected_asset=${expected_asset%\"}
  actual_asset=$(basename "$tarball")
  [ "$actual_asset" = "$expected_asset" ] \
    || fail "tarball name '$actual_asset' does not match the formula URL asset '$expected_asset' — brew install would 404; rename the tarball or fix the url line"
}

formula_version() { sed -n 's/^  version "\(.*\)"$/\1/p' "$1"; }
formula_sha256()  { sed -n 's/^    sha256 "\(.*\)"$/\1/p' "$1"; }

cmd_update() {
  version_raw=$1; tarball=$(abspath "$2"); formula=$(abspath "${3:-$FORMULA_DEFAULT}")
  ver=$(normalize_version "$version_raw")
  [ -f "$tarball" ] || fail "tarball not found: $tarball"
  [ -f "$formula" ] || fail "formula not found: $formula"

  sha=$(file_sha256 "$tarball")
  echo "$sha" | grep -Eq -e '^[0-9a-f]{64}$' || fail "unexpected sha256 output: $sha"
  check_asset_name "$ver" "$tarball" "$formula"

  tmp="$formula.tmp.$$"
  trap 'rm -f "$tmp"' 0 1 2 3 15
  if ! awk -v ver="$ver" -v sha="$sha" '
    /^  version "/  { print "  version \"" ver "\""; nv++; next }
    /^    sha256 "/ { print "    sha256 \"" sha "\""; ns++; next }
    { print }
    END {
      if (nv != 1) { printf "expected exactly one version line, found %d\n", nv > "/dev/stderr"; exit 42 }
      if (ns != 1) { printf "expected exactly one sha256 line, found %d\n", ns > "/dev/stderr"; exit 42 }
    }
  ' "$formula" > "$tmp"; then
    fail "could not rewrite $formula (version/sha256 line anchors changed?)"
  fi

  if cmp -s "$tmp" "$formula"; then
    rm -f "$tmp"
    info "$formula already up to date (version $ver)."
    return 0
  fi
  mv "$tmp" "$formula"
  info "updated $formula"
  info "  version: $ver"
  info "  sha256:  $sha"
  cmd_lint "$formula"
}

cmd_check() {
  version_raw=$1; tarball=$(abspath "$2"); formula=$(abspath "${3:-$FORMULA_DEFAULT}")
  ver=$(normalize_version "$version_raw")
  [ -f "$tarball" ] || fail "tarball not found: $tarball"
  [ -f "$formula" ] || fail "formula not found: $formula"

  sha=$(file_sha256 "$tarball")
  check_asset_name "$ver" "$tarball" "$formula"
  fv=$(formula_version "$formula")
  fs=$(formula_sha256 "$formula")
  [ "$fv" = "$ver" ] || fail "formula version '$fv' != expected '$ver'"
  [ "$fs" = "$sha" ] || fail "formula sha256 '$fs' != tarball sha256 '$sha'"
  info "formula matches $ver (sha256 $sha)"
}

cmd_lint() {
  formula=$(abspath "${1:-$FORMULA_DEFAULT}")
  [ -f "$formula" ] || fail "formula not found: $formula"

  if grep -q -e "$PLACEHOLDER" "$formula"; then
    fail "$formula contains a placeholder stub; run: scripts/formula.sh update VERSION TARBALL"
  fi
  nv=$(formula_version "$formula" | wc -l | tr -d ' ')
  ns=$(formula_sha256 "$formula" | wc -l | tr -d ' ')
  [ "$nv" = "1" ] || fail "expected exactly one version line in $formula, found $nv"
  [ "$ns" = "1" ] || fail "expected exactly one sha256 line in $formula, found $ns"

  fv=$(formula_version "$formula")
  fs=$(formula_sha256 "$formula")
  echo "$fv" | grep -Eq -e '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' \
    || fail "malformed version '$fv' in $formula"
  echo "$fs" | grep -Eq -e '^[0-9a-f]{64}$' \
    || fail "malformed sha256 '$fs' in $formula"
  info "lint OK: $formula (version $fv)"
}

cmd=${1:-}
case "$cmd" in
  update)
    shift
    [ $# -ge 2 ] || fail "usage: formula.sh update VERSION TARBALL [FORMULA]"
    cmd_update "$@"
    ;;
  check)
    shift
    [ $# -ge 2 ] || fail "usage: formula.sh check VERSION TARBALL [FORMULA]"
    cmd_check "$@"
    ;;
  lint)
    shift
    cmd_lint "${1:-$FORMULA_DEFAULT}"
    ;;
  *)
    fail "usage: formula.sh {update VERSION TARBALL | check VERSION TARBALL | lint} [FORMULA]"
    ;;
esac
