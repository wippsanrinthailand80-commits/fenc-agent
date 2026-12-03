# FenC monorepo — unified build & test pipeline
GO      ?= go
CARGO   ?= cargo
ZIG     ?= zig
CC      ?= cc

BUILD_DIR := build
LIB_DIR   := $(BUILD_DIR)/lib
GEN_DIR   := generated

FENC_INPUT := fenc/spec/agent.fenc

.PHONY: all gen build build-zig build-rust build-go test test-go test-rust test-zig test-integration install uninstall clean

all: build

## ---- Phase 1: FenC codegen ----
gen:
	@mkdir -p $(GEN_DIR)
	$(GO) run ./fenc/cmd/fenc-gen --input $(FENC_INPUT) --out $(GEN_DIR)

## ---- Phase 2: sandbox-zig ----
build-zig: gen
	@mkdir -p $(LIB_DIR)
	$(ZIG) build-lib sandbox-zig/src/sandbox.zig -dynamic -O ReleaseSafe -lc -femit-bin=$(LIB_DIR)/libsandbox.so

## ---- Phase 3: engine-rust ----
build-rust: gen
	@mkdir -p $(LIB_DIR)
	cd engine-rust && $(CARGO) build --release
	cp engine-rust/target/release/libcode_engine.so $(LIB_DIR)/libcode_engine.so

## ---- Phase 4: host-go (cgo, links libsandbox + libcode_engine) ----
build-go: build-zig build-rust
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=1 $(GO) build -o $(BUILD_DIR)/host-go ./host-go

build: build-go

## ---- Tests: unit tests for all 3 languages + integration through C ABI ----
test: build test-go test-rust test-zig

test-go:
	$(GO) test ./...

test-rust:
	cd engine-rust && $(CARGO) test

test-zig:
	$(ZIG) test sandbox-zig/src/sandbox.zig -lc

test-integration:
	CGO_ENABLED=1 $(GO) test ./host-go/...

## ---- CLI install ----
PREFIX ?= $(HOME)/.local
DESTDIR ?=

install: build
	@mkdir -p $(DESTDIR)$(PREFIX)/bin
	./build/host-go install $(DESTDIR)$(PREFIX)/bin
	@if [ -f scripts/ready.sh ] && [ "$${FENC_INSTALL_QUIET:-0}" != "1" ]; then sh scripts/ready.sh "$(DESTDIR)$(PREFIX)/bin/fenc"; fi

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/fenc

clean:
	rm -rf $(BUILD_DIR) $(GEN_DIR) engine-rust/target
	@mkdir -p $(GEN_DIR) $(LIB_DIR)
