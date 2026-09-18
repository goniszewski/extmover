GO := go
BIN := bin/extmover
INSTALL_DIR := $(HOME)/bin

# Build metadata reported by `extmover version` / `version --json`.
# Overridable; without git the fallbacks stay truthful ("dev", "unknown").
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.cliVersion=$(VERSION) -X main.buildCommit=$(COMMIT)

.PHONY: build install test clean service-install

build:
	mkdir -p bin
	$(GO) build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/extmover

install: build
	mkdir -p $(INSTALL_DIR)
	install -m 755 $(BIN) $(INSTALL_DIR)/extmover
	@echo "Installed to $(INSTALL_DIR)/extmover"

test:
	$(GO) test ./...

clean:
	rm -rf bin

service-install: install
	./finder-service/install.sh
