# Native macOS status-item shell over the bundled extmover CLI.
# The app build never touches the root Makefile: the Go CLI is built from
# the same tree and embedded at <bundle>/Contents/Resources/cli/extmover.

GO ?= go
# This host's default module cache is corrupted for bubbles@v0.20.0; the
# override is the documented workaround (see repo memory / README).
GOMODCACHE ?= /tmp/extmover-shift-gomodcache

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.cliVersion=$(VERSION) -X main.buildCommit=$(COMMIT)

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

# Builds the Go CLI for bundling (arm64; universal is a follow-up).
cli:
	@(cd .. && GOMODCACHE=$(GOMODCACHE) $(GO) build -ldflags '$(LDFLAGS)' -o macos/$(CLI) ./cmd/extmover)
	@file $(CLI)

build: cli
	$(XCODEBUILD) -project $(PROJECT) -scheme Extmover -configuration $(CONFIG) -derivedDataPath $(DERIVED) build
	$(MAKE) assemble CONFIG=$(CONFIG)

# Embeds the ad-hoc-signed CLI at <bundle>/Contents/Resources/cli/extmover
# and seals the bundle with a plain (non-deep) ad-hoc signature. Nested
# executables in Contents/MacOS hit a codesign quirk (bundle-rooted
# resolution stamps them with the app's identifier and an invalid plist
# slot), so the CLI ships as a signed resource instead.
assemble:
	@STAGE=$$(mktemp -d); \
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
	@STAGE=$$(mktemp -d); \
	cp -R "$(DERIVED)/Build/Products/Release/Extmover.app" "$$STAGE/Extmover.app"; \
	ln -s /Applications "$$STAGE/Applications"; \
	hdiutil create -volname "Extmover $(VERSION)" -srcfolder "$$STAGE" -ov -format UDZO "$(DMG)"; \
	rm -rf "$$STAGE"; \
	codesign --force --sign - "$(DMG)"; \
	codesign --verify "$(DMG)" && echo "DMG SIGNATURE OK: $(DMG)"; \
	hdiutil verify "$(DMG)"
	@(cd .. && $(MAKE) checksums)
	@echo ""
	@echo "Ship: $(DMG)"
	@ls -la $(DMG)
