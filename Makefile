.PHONY: test test-all build-host build-starter build-web build-packages pack-packages check-boundary

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

test:
	go test ./...

test-all: test
	cd ai/anthropic && go test ./...
	cd examples/starter-app && go test ./...

build-host:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/workbench-host ./cmd/workbench-host

build-starter:
	@mkdir -p bin
	cd examples/starter-app && CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o ../../bin/starter-app .

build-web:
	node scripts/build-workbench-web.mjs

build-packages:
	node scripts/build-workbench-packages.mjs

check-boundary:
	node scripts/check-kernel-boundary.mjs
