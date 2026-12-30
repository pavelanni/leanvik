# The program to test. For another version: make test LEANVIK_BIN=/absolute/path
LEANVIK_BIN := $(CURDIR)/rust/target/debug/leanvik

.PHONY: build lint test check

# Cargo runs inside rust/, because rust-toolchain.toml has no effect from outside.
# --locked: fail if Cargo.lock doesn't match Cargo.toml, instead of changing it silently. After
# changing the crates, run "cargo build" once in rust/ and commit Cargo.lock.
build:
	cd rust && cargo build --locked

lint:
	cd rust && cargo fmt --check
	cd rust && cargo clippy --locked --all-targets -- -D warnings
	cd tests && golangci-lint run

# Go's test cache doesn't notice a rebuilt program outside its module. -count=1 turns the cache off.
test: build
	cd rust && cargo test --locked
	cd tests && LEANVIK_BIN="$(LEANVIK_BIN)" go test -count=1 ./...

check: lint test
