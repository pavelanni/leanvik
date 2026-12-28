# The program to test. For another version: make test LEANVIK_BIN=/absolute/path
LEANVIK_BIN := $(CURDIR)/rust/target/debug/leanvik

.PHONY: build lint test check

# Cargo runs inside rust/, because rust-toolchain.toml has no effect from outside.
build:
	cd rust && cargo build

lint:
	cd rust && cargo fmt --check
	cd rust && cargo clippy -- -D warnings
	cd tests && golangci-lint run

# Go's test cache doesn't notice a rebuilt program outside its module. -count=1 turns the cache off.
test: build
	cd rust && cargo test
	cd tests && LEANVIK_BIN="$(LEANVIK_BIN)" go test -count=1 ./...

check: lint test
