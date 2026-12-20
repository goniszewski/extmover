# Native macOS status-item shell over the bundled extmover CLI.
# The app build never touches the root Makefile: the Go CLI is built from
# the same tree and embedded at <bundle>/Contents/MacOS/extmover.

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
CLI := CLI/extmover

.PHONY: cli build test all assemble

# Builds the Go CLI for bundling (arm64; universal is a follow-up).
cli:
	@(cd .. && GOMODCACHE=$(GOMODCACHE) $(GO) build -ldflags '$(LDFLAGS)' -o macos/$(CLI) ./cmd/extmover)
	@file $(CLI)

build: cli
	$(XCODEBUILD) -project $(PROJECT) -scheme Extmover -configuration Debug -derivedDataPath $(DERIVED) build
	$(MAKE) assemble

# Embeds the ad-hoc-signed CLI at <bundle>/Contents/Resources/cli/extmover
# and seals the bundle with a plain (non-deep) ad-hoc signature. Nested
# executables in Contents/MacOS hit a codesign quirk (bundle-rooted
# resolution stamps them with the app's identifier and an invalid plist
# slot), so the CLI ships as a signed resource instead.
assemble:
	@APP="$(DERIVED)/Build/Products/Debug/Extmover.app"; \
	STAGE=$$(mktemp -d); \
	cp -f $(CLI) "$$STAGE/extmover"; \
	codesign --force --sign - "$$STAGE/extmover"; \
	mkdir -p "$$APP/Contents/Resources/cli"; \
	mv -f "$$STAGE/extmover" "$$APP/Contents/Resources/cli/extmover"; \
	cp -f App/Extmover.icns "$$APP/Contents/Resources/Extmover.icns"; \
	codesign --force --sign - "$$APP"; \
	codesign --verify --deep --strict "$$APP" && echo "SIGNATURE OK: $$APP"

test: cli
	$(XCODEBUILD) -project $(PROJECT) -scheme Extmover -configuration Debug -derivedDataPath $(DERIVED) test

all: test build
	@echo "App at $(DERIVED)/Build/Products/Debug/Extmover.app"
