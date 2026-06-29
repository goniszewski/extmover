GO := go
BIN := bin/extmover
INSTALL_DIR := $(HOME)/bin

.PHONY: build install test clean service-install

build:
	mkdir -p bin
	$(GO) build -o $(BIN) ./cmd/extmover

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
