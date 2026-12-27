# Native macOS status-item shell over the bundled extmover CLI.
# The app build never touches the root Makefile: the Go CLI is built from
# the same tree and embedded at <bundle>/Contents/Resources/cli/extmover.

GO ?= go
# No GOMODCACHE override: the default module cache is used so the build
# works on any machine (a host-specific cache path broke `make -C macos`
# everywhere else).

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.cliVersion=$(VERSION) -X main.buildCommit=$(COMMIT)

# Deployment target for the bundled CLI, pinned to the app's
# MACOSX_DEPLOYMENT_TARGET (13.0, see project.pbxproj) and Go's own
# darwin floor. Without the pin the cgo-built CLI inherits the Xcode SDK
# default (Xcode 27.3: macOS 27.0) — the app would launch on macOS 13–26
# but its CLI child would refuse to exec. CGO_ENABLED=1 is explicit so
# the build can never silently fall back to the non-cgo FSEvents stub.
# Mirrors the root Makefile (commit 748a4e5); overridable.
MACOS_MIN_VERSION ?= 13.0
CGO_ENV := CGO_ENABLED=1 CGO_CFLAGS="-mmacosx-version-min=$(MACOS_MIN_VERSION)" CGO_LDFLAGS="-mmacosx-version-min=$(MACOS_MIN_VERSION)"

XCODEBUILD ?= xcodebuild
PROJECT := Extmover.xcodeproj
# Overridable: `make test DERIVED=/tmp/...` keeps symbolication I/O off the
# external volume (CoreSymbolication can stall reading debug data from here).
DERIVED ?= build/DerivedData
# Debug for the dev loop; the dmg target builds Release for distribution.
CONFIG ?= Debug
CLI := CLI/extmover
APP := $(DERIVED)/Build/Products/$(CONFIG)/Extmover.app
DIST_DIR := ../dist
DMG := $(DIST_DIR)/Extmover-$(VERSION).dmg

.PHONY: cli build test all assemble dmg

# Builds the Go CLI for bundling (arm64, matching the app's own
# architectures; universal app+CLI is a follow-up). Verified fail-closed:
# the build refuses if the CLI would ship without FSEvents or with an
# unpinned deployment target.
cli:
	@(cd .. && $(CGO_ENV) $(GO) build -ldflags '$(LDFLAGS)' -o macos/$(CLI) ./cmd/extmover)
	@file $(CLI)
	@files=$$(cd .. && $(CGO_ENV) $(GO) list -f '{{.GoFiles}}' ./internal/fsevents); \
	case "$$files" in \
	*fsevents_darwin.go*) ;; \
	*) echo "ERROR: bundled CLI would ship WITHOUT FSEvents (stub selected: $$files)." >&2; \
	   echo "FSEvents needs a cgo-enabled darwin build; install the Xcode command line tools." >&2; \
	   exit 1;; \
	esac
	@minos=$$(otool -l $(CLI) | awk '/minos/{print $$2; exit}'); \
	norm() { case "$$1" in *.*) echo "$$1" ;; *) echo "$$1.0" ;; esac; }; \
	if [ "$$(norm "$$minos")" != "$$(norm "$(MACOS_MIN_VERSION)")" ]; then \
		echo "ERROR: bundled CLI has minos $$minos, expected $(MACOS_MIN_VERSION) — the deployment-target pin did not take effect (or the toolchain clamped it to its own floor)." >&2; \
		exit 1; \
	fi; \
	echo "bundled CLI: FSEvents enabled, min macOS $$minos"

build: cli
	$(XCODEBUILD) -project $(PROJECT) -scheme Extmover -configuration $(CONFIG) -derivedDataPath $(DERIVED) build
	$(MAKE) assemble CONFIG=$(CONFIG)

# Embeds the ad-hoc-signed CLI at <bundle>/Contents/Resources/cli/extmover
# and seals the bundle with a plain (non-deep) ad-hoc signature. Nested
# executables in Contents/MacOS hit a codesign quirk (bundle-rooted
# resolution stamps them with the app's identifier and an invalid plist
# slot), so the CLI ships as a signed resource instead.
# The recipe runs under `set -e`: chained with bare `;`, only the last
# command's status mattered, so a failed cp/codesign could still print
# "SIGNATURE OK" and exit 0 (fresh-review finding F20).
assemble:
	@set -e; \
	STAGE=$$(mktemp -d); \
	trap 'rm -rf "$$STAGE"' EXIT; \
	cp -f $(CLI) "$$STAGE/extmover"; \
	codesign --force --sign - "$$STAGE/extmover"; \
	mkdir -p "$(APP)/Contents/Resources/cli"; \
	mv -f "$$STAGE/extmover" "$(APP)/Contents/Resources/cli/extmover"; \
	cp -f App/Extmover.icns "$(APP)/Contents/Resources/Extmover.icns"; \
	codesign --force --sign - "$(APP)"; \
	codesign --verify --deep --strict "$(APP)" && echo "SIGNATURE OK: $(APP)"

test: cli
	$(XCODEBUILD) -project $(PROJECT) -scheme Extmover -configuration Debug -derivedDataPath $(DERIVED) test

all: test build
	@echo "App at $(APP)"

# Shippable disk image: Release build, ad-hoc signed (no Apple Developer
# account — see docs/adr/0009; Developer ID signing stays deferred), with an
# Applications symlink for drag-install. The DMG file itself is ad-hoc
# signed too, and dist/SHA256SUMS is refreshed so the artifact is
# verifiable. Gatekeeper note: a locally created DMG carries no quarantine
# flag, so it opens directly; a downloaded copy prompts once — right-click
# → Open (or `xattr -d com.apple.quarantine`) accepts the ad-hoc signature.
dmg:
	$(MAKE) build CONFIG=Release
	@mkdir -p $(DIST_DIR)
	@set -e; \
	STAGE=$$(mktemp -d); \
	trap 'rm -rf "$$STAGE"' EXIT; \
	cp -R "$(DERIVED)/Build/Products/Release/Extmover.app" "$$STAGE/Extmover.app"; \
	ln -s /Applications "$$STAGE/Applications"; \
	hdiutil create -volname "Extmover $(VERSION)" -srcfolder "$$STAGE" -ov -format UDZO "$(DMG)"; \
	codesign --force --sign - "$(DMG)"; \
	codesign --verify "$(DMG)" && echo "DMG SIGNATURE OK: $(DMG)"; \
	hdiutil verify "$(DMG)"
	@(cd .. && $(MAKE) checksums)
	@echo ""
	@echo "Ship: $(DMG)"
	@ls -la $(DMG)
