# The program to test. For another version: make test LEANVIK_BIN=/absolute/path
LEANVIK_BIN := $(CURDIR)/rust/target/debug/leanvik

# The container image. For another version, change IMAGE and IMAGE_DIR, the folder with its Containerfile.
IMAGE := localhost/leanvik
IMAGE_DIR := rust

.PHONY: build lint test check image test-image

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
	cd tests && LEANVIK_BIN="$(LEANVIK_BIN)" go test -count=1 .

check: lint test

image:
	podman build -t $(IMAGE) $(IMAGE_DIR)

# First the image itself, then all tests of the agent inside the image, with the program that it has.
# "z" is for SELinux: the containers may read the mounted file.
test-image:
	cd tests && LEANVIK_IMAGE="$(IMAGE)" go test -count=1 ./image
	mkdir -p build
	cd tests && CGO_ENABLED=0 GOOS=linux GOARCH=$$(podman image inspect --format '{{.Architecture}}' $(IMAGE)) \
		go test -c -o ../build/agent-tests .
	podman run --rm --read-only --cap-drop=all --workdir /tmp \
		-v "$(CURDIR)/build/agent-tests:/agent-tests:ro,z" \
		-v "$(CURDIR)/example:/example:ro,z" -e LEANVIK_BIN=/usr/local/bin/leanvik \
		--entrypoint /usr/libexec/catatonit/catatonit $(IMAGE) -- /agent-tests -test.count=1
