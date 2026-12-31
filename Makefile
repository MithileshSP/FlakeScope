BACKEND_DIR := backend
BIN_DIR := bin
BINARY := $(BIN_DIR)/flakescope
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: build test lint check clean

build:
	@mkdir -p $(BIN_DIR)
	cd $(BACKEND_DIR) && go build -ldflags "$(LDFLAGS)" -o ../$(BINARY) ./cmd/flakescope

test:
	cd $(BACKEND_DIR) && go test -race ./...

lint:
	cd $(BACKEND_DIR) && go vet ./...
	@command -v golangci-lint >/dev/null 2>&1 || { \
		echo "golangci-lint not found. Install with: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest" >&2; \
		exit 1; \
	}
	cd $(BACKEND_DIR) && golangci-lint run

check: build test lint

clean:
	rm -rf $(BIN_DIR)
