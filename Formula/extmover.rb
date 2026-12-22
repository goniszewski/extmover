# Homebrew formula for extmover
# Install: brew install --formula ./Formula/extmover.rb
# Or tap:  brew tap goniszewski/extmover && brew install extmover

class Extmover < Formula
  desc "Relocate files and directories to external storage via symlinks"
  homepage "https://github.com/goniszewski/extmover"
  url "https://github.com/goniszewski/extmover/archive/refs/tags/v0.1.0.tar.gz"
  sha256 "PLACEHOLDER_REPLACE_WITH_ACTUAL_SHA256_ON_RELEASE"
  license "MIT"
  version "0.1.0"

  depends_on :macos  # macOS-only utility (uses ditto, diskutil, tmutil)

  def install
    # Build from source.
    system "go", "build", "-ldflags",
           "-X main.cliVersion=#{version} -X main.buildCommit=homebrew",
           "-o", bin/"extmover", "./cmd/extmover"
  end

  def caveats
    <<~EOS
      extmover relocates data to external drives via symlinks.

      Getting started:
        extmover disks              # list external drives
        extmover presets            # see safe-to-relocate locations
        extmover move <path>        # relocate something

      Important: a symlink is NOT a backup. Ensure your external
      drive is backed up independently. Run 'extmover monitor'
      periodically to check symlink health.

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
    # Verify presets are available.
    assert_match "xcode-derived-data", shell_output("#{bin}/extmover presets")
  end
end
