# Homebrew formula for extmover
# Install: brew install --formula ./Formula/extmover.rb
# Or tap:  brew tap goniszewski/extmover && brew install extmover
#
# The `version` and `sha256` fields below are written by
# scripts/formula.sh — never edit them by hand. At release time the
# maintainer runs `scripts/formula.sh update VERSION TARBALL` locally
# against the exact tarball being published and commits the result, so
# the tap always serves the real SHA-256 of the published artifact (no
# hosted workflow writes these fields). `make formula-check` (CI on pull
# requests, and locally before pushing) fails if a placeholder stub is
# ever present. See docs/adr/0015-automated-formula-updates.md
# (status update 2026-12-26).

class Extmover < Formula
  desc "Relocate files and directories to external storage via symlinks"
  homepage "https://github.com/goniszewski/extmover"
  version "0.1.0"

  on_macos do
    # The tag keeps the "v" prefix; the asset name does not — it matches
    # the tarball `make dist` produces (extmover-<version>-...), where the
    # version is normalized without the leading "v". scripts/formula.sh
    # refuses a tarball whose name does not match this URL's asset name.
    url "https://github.com/goniszewski/extmover/releases/download/v#{version}/extmover-#{version}-darwin-universal.tar.gz"
    sha256 "fe595b79ef353c7a0daf5a8a2a52656a5d9fa93f6aa20f957945db195a9177ee"
  end

  license "MIT"

  depends_on :macos # macOS-only utility (uses ditto, diskutil, tmutil)

  def install
    # Install the prebuilt universal binary (Apple Silicon + Intel).
    bin.install "extmover"
  end

  def caveats
    <<~EOS
      extmover relocates data to external drives via symlinks.

      Getting started:
        extmover disks              # list external drives
        extmover presets            # see safe-to-relocate locations
        extmover move <path>        # relocate something

      Important: a symlink is NOT a backup. Ensure your external
      drive is backed up independently.

      Shell completion:
        extmover completion bash  >> ~/.bash_completion
        extmover completion zsh   > ~/.zsh/completions/_extmover
        extmover completion fish  > ~/.config/fish/completions/extmover.fish
    EOS
  end

  test do
    # Verify the binary runs and reports its version.
    assert_match version.to_s, shell_output("#{bin}/extmover version")
    # Verify JSON contract is valid.
    assert_match '"v":1', shell_output("#{bin}/extmover version --json")
  end
end
