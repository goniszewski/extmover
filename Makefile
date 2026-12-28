GO := go
BIN := bin/extmover
INSTALL_DIR := $(HOME)/bin
DIST_DIR := dist

UNAME_S := $(shell uname -s)

# macOS deployment target for cgo builds, pinned to Go's own darwin floor.
# Without the pin, cgo builds inherit the Xcode SDK's default minimum
# (Xcode 27.3 defaults to macOS 27.0), silently raising the shipped
# binary's requirement far above what Go itself supports — non-cgo builds
# get minos 13.0 from Go. Overridable for maintainers who deliberately
# target a newer floor.
MACOS_MIN_VERSION ?= 13.0

# cgo environment for darwin builds. CGO_ENABLED=1 is explicit so a build
# can never silently fall back to the non-cgo FSEvents stub (which is what
# a cross-compiled GOARCH=amd64 slice got by default: Go disables cgo when
# cross-compiling, so the universal binary's Intel slice silently lost
# FSEvents). The -mmacosx-version-min pin keeps the SDK default from
# leaking into the binary's minimum-OS requirement.
ifeq ($(UNAME_S),Darwin)
CGO_ENV := CGO_ENABLED=1 CGO_CFLAGS="-mmacosx-version-min=$(MACOS_MIN_VERSION)" CGO_LDFLAGS="-mmacosx-version-min=$(MACOS_MIN_VERSION)"
else
CGO_ENV :=
endif

# Build metadata reported by `extmover version` / `version --json`.
# Overridable; without git the fallbacks stay truthful ("dev", "unknown").
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.cliVersion=$(VERSION) -X main.buildCommit=$(COMMIT)

# Release artifact names carry the version WITHOUT a leading "v" (the formula
# URL's asset name interpolates the normalized version the same way), while
# the git tag keeps the "v" prefix. Without this, `make dist VERSION=1.2.3`
# produced extmover-1.2.3-... while the formula URL asked for
# extmover-v1.2.3-... and every brew install 404ed (fresh-review finding
# F20); scripts/formula.sh now also refuses a tarball whose name does not
# match the formula URL's asset name.
TARBALL_VERSION := $(patsubst v%,%,$(VERSION))

.PHONY: build install test clean service-install \
        build-universal dist checksums release \
        formula formula-check \
        clean-dist uninstall

build:
	mkdir -p bin
	$(CGO_ENV) $(GO) build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/extmover
ifeq ($(UNAME_S),Darwin)
	@files=$$($(CGO_ENV) $(GO) list -f '{{.GoFiles}}' ./internal/fsevents); \
	case "$$files" in \
	*fsevents_darwin.go*) ;; \
	*) echo "ERROR: this build would ship WITHOUT FSEvents (stub selected: $$files)." >&2; \
	   echo "FSEvents needs a cgo-enabled darwin build; install the Xcode command line tools." >&2; \
	   exit 1;; \
	esac; \
	minos=$$(otool -l $(BIN) | awk '/minos/{print $$2; exit}'); \
	norm() { case "$$1" in *.*) echo "$$1" ;; *) echo "$$1.0" ;; esac; }; \
	if [ "$$(norm "$$minos")" != "$$(norm "$(MACOS_MIN_VERSION)")" ]; then \
		echo "ERROR: built binary has minos $$minos, expected $(MACOS_MIN_VERSION) — the deployment-target pin did not take effect (or the toolchain clamped it to its own floor)." >&2; \
		exit 1; \
	fi; \
	echo "FSEvents: enabled (min macOS $$minos)"
endif

install: build
	mkdir -p $(INSTALL_DIR)
	install -m 755 $(BIN) $(INSTALL_DIR)/extmover
	@if [ -f docs/extmover.1 ]; then \
		mkdir -p $(HOME)/.local/share/man/man1 && \
		install -m 644 docs/extmover.1 $(HOME)/.local/share/man/man1/extmover.1 && \
		echo "Installed man page to $(HOME)/.local/share/man/man1/extmover.1"; \
		echo "Note: macOS does not search ~/.local/share/man by default"; \
		echo "(manpath lists /usr/share/man, /usr/local/share/man, ...). To read it:"; \
		echo "  man -M $(HOME)/.local/share/man extmover"; \
		echo "or add this to your shell profile for plain 'man extmover':"; \
		echo "  export MANPATH=\"$(HOME)/.local/share/man:\$$MANPATH\""; \
	fi
	@echo "Installed to $(INSTALL_DIR)/extmover"

test:
	$(GO) test ./...

clean:
	rm -rf bin $(DIST_DIR)

service-install: install
	./finder-service/install.sh

# --- Release engineering (P2) ---

# Build universal binary (arm64 + amd64) using Go's native cross-compilation
# and lipo to merge. Requires Xcode command line tools for lipo and clang.
# Both slices are built with cgo explicitly enabled and the deployment
# target pinned (see CGO_ENV above): a cross-compiled slice defaults to
# CGO_ENABLED=0, which silently compiled the FSEvents stub into the Intel
# slice. Each slice is verified afterwards — the build fails closed rather
# than shipping a degraded binary.
build-universal:
	mkdir -p $(DIST_DIR)
	$(CGO_ENV) GOARCH=arm64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST_DIR)/extmover-arm64 ./cmd/extmover
	$(CGO_ENV) GOARCH=amd64 $(GO) build -ldflags '$(LDFLAGS)' -o $(DIST_DIR)/extmover-amd64 ./cmd/extmover
	@for arch in arm64 amd64; do \
		files=$$($(CGO_ENV) GOARCH=$$arch $(GO) list -f '{{.GoFiles}}' ./internal/fsevents); \
		case "$$files" in \
		*fsevents_darwin.go*) ;; \
		*) echo "ERROR: $$arch slice would ship WITHOUT FSEvents (stub selected: $$files) — refusing to build a silently degraded universal binary." >&2; \
		   exit 1;; \
		esac; \
		minos=$$(otool -l $(DIST_DIR)/extmover-$$arch | awk '/minos/{print $$2; exit}'); \
		norm() { case "$$1" in *.*) echo "$$1" ;; *) echo "$$1.0" ;; esac; }; \
		if [ "$$(norm "$$minos")" != "$$(norm "$(MACOS_MIN_VERSION)")" ]; then \
			echo "ERROR: $$arch slice has minos $$minos, expected $(MACOS_MIN_VERSION) — the deployment-target pin did not take effect (or the toolchain clamped it to its own floor)." >&2; \
			exit 1; \
		fi; \
		echo "$$arch slice: FSEvents enabled, min macOS $$minos"; \
	done
	lipo -create -output $(DIST_DIR)/extmover $(DIST_DIR)/extmover-arm64 $(DIST_DIR)/extmover-amd64
	rm $(DIST_DIR)/extmover-arm64 $(DIST_DIR)/extmover-amd64
	@echo "Universal binary: $(DIST_DIR)/extmover"
	@file $(DIST_DIR)/extmover

# Generate SHA-256 checksums for every regular file in dist/. SHA256SUMS
# itself is excluded: a self-referential line would fail
# `shasum -a 256 -c SHA256SUMS`. Fails closed: a missing dist/, any
# non-regular entry in dist/ (stale directory, symlink, ...), or an
# empty dist/ aborts the target with a non-zero exit, and SHA256SUMS is
# only replaced on success (built in a temp file and mv'd into place),
# so a failed run never leaves a truncated, valid-looking SHA256SUMS.
# Filenames are passed to shasum via find -exec (no word-splitting), so
# names with spaces are checksummed correctly.
checksums:
	@echo "Generating SHA-256 checksums..."
	@set -e; \
	cd $(DIST_DIR); \
	bad=$$(find . -maxdepth 1 -mindepth 1 ! -type f -print); \
	if [ -n "$$bad" ]; then \
		echo "checksums: error: non-regular entries in $(DIST_DIR)/; refusing to generate SHA256SUMS:" >&2; \
		printf '%s\n' "$$bad" >&2; \
		exit 1; \
	fi; \
	tmp=$$(mktemp "$${TMPDIR:-/tmp}/extmover-sha256sums.XXXXXX"); \
	trap 'rm -f "$$tmp" "$$tmp.stripped"' EXIT; \
	find . -maxdepth 1 -mindepth 1 -type f ! -name SHA256SUMS -exec shasum -a 256 {} + > "$$tmp"; \
	if [ ! -s "$$tmp" ]; then \
		echo "checksums: error: no files in $(DIST_DIR)/ to checksum" >&2; \
		exit 1; \
	fi; \
	sed 's|  \./|  |' "$$tmp" > "$$tmp.stripped"; \
	mv "$$tmp.stripped" SHA256SUMS; \
	rm -f "$$tmp"; \
	trap - EXIT; \
	echo "Wrote $(DIST_DIR)/SHA256SUMS:"
	@cat $(DIST_DIR)/SHA256SUMS

# Remove previous release artifacts so `make dist` starts from an empty
# dist/. dist/ is gitignored (see .gitignore), so removing the whole
# directory is safe; without this, stale artifacts from previous
# releases get checksummed and match the release glob. A previously
# built DMG is removed too — said out loud, not silently, because it is
# the expensive artifact to rebuild (make -C macos dmg).
clean-dist:
	@if ls $(DIST_DIR)/*.dmg >/dev/null 2>&1; then \
		echo "NOTE: clean-dist removes the previous DMG(s) in $(DIST_DIR)/ — rebuild with 'make -C macos dmg' if still needed" >&2; \
	fi
	rm -rf $(DIST_DIR)

# Full release: universal binary + checksums + archive. The tarball name
# carries the normalized version (no leading "v") so it matches the
# formula URL's asset name.
dist: clean-dist build-universal
	cd $(DIST_DIR) && tar -czf extmover-$(TARBALL_VERSION)-darwin-universal.tar.gz extmover
	$(MAKE) checksums
	@echo ""
	@echo "Release artifacts in $(DIST_DIR)/:"
	@ls -la $(DIST_DIR)/

# Alias for dist.
release: dist
	@echo ""
	@echo "Next: run 'make formula VERSION=vX.Y.Z' to write the real SHA-256"
	@echo "into Formula/extmover.rb (it also verifies the tarball name matches"
	@echo "the formula URL), then commit, tag (git tag vX.Y.Z), push,"
	@echo "and upload the dist/ artifacts to the GitHub release by hand."
	@echo "Releases are cut locally — no hosted workflow builds or publishes them."

# Update Formula/extmover.rb from the release tarball in dist/, then verify
# the formula matches the tarball (version, sha256, and asset name — a
# mismatched asset name is a brew-install 404 waiting to happen).
# VERSION must be a clean tag, e.g. `make formula VERSION=v1.2.3`.
# Run by the maintainer at release time: this local update is the
# authoritative one (no hosted workflow writes the formula anymore) —
# commit the result together with the release.
formula:
	@./scripts/formula.sh update $(VERSION) $(DIST_DIR)/extmover-$(TARBALL_VERSION)-darwin-universal.tar.gz
	@./scripts/formula.sh check $(VERSION) $(DIST_DIR)/extmover-$(TARBALL_VERSION)-darwin-universal.tar.gz

# Guard: fail if the formula contains a placeholder stub or malformed
# version/sha256 fields. Runs in CI on pull requests (the sole hosted
# job) and locally before pushing.
formula-check:
	@./scripts/formula.sh lint

# Non-destructive uninstall: removes the binary and Finder service but
# NEVER touches the registry, journal, manifests, or any relocated data.
# The Finder Quick Action is removed through the CLI's own
# `service uninstall` (HOME passed explicitly) so the removed path can
# never drift from what `service install` creates
# (~/Library/Services/Move to External.workflow); when no built CLI is
# available, falls back to removing that exact path.
uninstall:
	@echo "Non-destructive uninstall of extmover..."
	@echo "This removes the binary and Finder service integration."
	@echo "Your registry, journal, manifests, and relocated data are NOT touched."
	@echo ""
	@if [ -f "$(INSTALL_DIR)/extmover" ]; then \
		rm -f "$(INSTALL_DIR)/extmover" && echo "Removed $(INSTALL_DIR)/extmover"; \
	else \
		echo "Binary not found at $(INSTALL_DIR)/extmover (already removed?)"; \
	fi
	@if [ -d "$(HOME)/Library/Services/Move to External.workflow" ]; then \
		if [ -x "$(BIN)" ]; then \
			HOME="$(HOME)" ./$(BIN) service uninstall || exit 1; \
		else \
			rm -rf "$(HOME)/Library/Services/Move to External.workflow" || exit 1; \
		fi; \
		echo "Removed Finder Quick Action"; \
	else \
		echo "Finder Quick Action not found (already removed?)"; \
	fi
	@echo ""
	@echo "Uninstall complete. Your data and registry are safe."
	@echo "To fully remove all extmover state, manually delete:"
	@echo "  ~/Library/Application Support/extmover/"
