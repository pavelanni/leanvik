# The program to test. For another version: make test LEANVIK_BIN=/absolute/path
LEANVIK_BIN := $(CURDIR)/rust/target/debug/leanvik

# The container image. For another version, change IMAGE and IMAGE_DIR, the folder with its Containerfile.
IMAGE := localhost/leanvik
IMAGE_DIR := rust

# The Blood version. BLOOD is the compiler, exactly the version in blood/package.blood.
BLOOD ?= $(HOME)/.blood/bin/blood
BLOOD_BIN := $(CURDIR)/build/leanvik-blood
BLOOD_BUILD_IMAGE := localhost/leanvik-blood-build

# The MCP server of the tests, for this computer and for Linux containers. The tests get the path in LEANVIK_MCP_SERVER.
MCP_SERVER := $(CURDIR)/build/mcp-server
MCP_SERVER_LINUX := $(CURDIR)/build/mcp-server-linux

# Only for test-image: 0.1 leaves out the tests for MCP, for a program that doesn't have it. Empty means all tests. See
# "Versions" in SPEC.md.
SCOPE :=

.PHONY: build mcp-server lint test check image test-image blood-build blood-waits blood-lint blood-test \
	blood-test-linux

# Cargo runs inside rust/, because rust-toolchain.toml has no effect from outside.
# --locked: fail if Cargo.lock doesn't match Cargo.toml, instead of changing it silently. After
# changing the crates, run "cargo build" once in rust/ and commit Cargo.lock.
build:
	cd rust && cargo build --locked

mcp-server:
	mkdir -p build
	cd tests/mcpserver && go build -o "$(MCP_SERVER)" .

lint:
	cd rust && cargo fmt --check
	cd rust && cargo clippy --locked --all-targets -- -D warnings
	cd tests && golangci-lint run
	cd tests/mcpserver && golangci-lint run

# Go's test cache doesn't notice a rebuilt program outside its module. -count=1 turns the cache off.
test: build mcp-server
	cd rust && cargo test --locked
	cd tests && LEANVIK_BIN="$(LEANVIK_BIN)" LEANVIK_MCP_SERVER="$(MCP_SERVER)" go test -count=1 .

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
	cd tests/mcpserver && CGO_ENABLED=0 GOOS=linux \
		GOARCH=$$(podman image inspect --format '{{.Architecture}}' $(IMAGE)) go build -o "$(MCP_SERVER_LINUX)" .
	podman run --rm --read-only --cap-drop=all --workdir /tmp \
		-v "$(CURDIR)/build/agent-tests:/agent-tests:ro,z" \
		-v "$(MCP_SERVER_LINUX):/mcp-server:ro,z" -e LEANVIK_MCP_SERVER=/mcp-server -e LEANVIK_SCOPE=$(SCOPE) \
		-v "$(CURDIR)/example:/example:ro,z" -e LEANVIK_BIN=/usr/local/bin/leanvik \
		--entrypoint /usr/libexec/catatonit/catatonit $(IMAGE) -- /agent-tests -test.count=1

# "make check" doesn't need Blood, so these targets have to be run by name. Blood looks for package.blood
# in the current folder.
blood-build:
	mkdir -p build
	cd blood && $(BLOOD) build leanvik.main -o "$(BLOOD_BIN)"

# After a signal, every wait has to end. So only wait.blood calls the functions of Blood that wait. This finds the usual
# ones, not every possible one.
WAITS := Clock\.sleep|std\.time\.sleep|std\.tasks\.[a-z]|std\.sync\.[a-z]|Task\.|CancelToken|par_|fiber_|$\
_within\(|Signals\.|Poll\.|\.wait(_[a-z]+)?\(|close_exit\(|Process\.run|std\.sys\.run|Dns\.|http\.Client\.[a-z]

blood-waits:
	@! grep -nE '$(WAITS)' $$(ls blood/*.blood | grep -vE '/wait\.blood$$|_tests\.blood$$') \
		|| { echo "error: only blood/wait.blood may call functions that wait"; exit 1; }

blood-lint: blood-waits
	cd blood && $(BLOOD) check
	cd blood && $(BLOOD) lint

# Blood has the scope 0.1, so these targets leave out the tests for MCP.
blood-test: blood-build
	cd blood && $(BLOOD) test
	cd tests && LEANVIK_BIN="$(BLOOD_BIN)" LEANVIK_SCOPE=0.1 go test -count=1 .

# The image build runs check, lint and the unit tests. Then the shared tests run inside the image, like in
# test-image. --init removes finished programs, because this image has no init process of its own.
blood-test-linux: blood-waits
	podman build --target build -t $(BLOOD_BUILD_IMAGE) blood
	mkdir -p build
	cd tests && CGO_ENABLED=0 GOOS=linux \
		GOARCH=$$(podman image inspect --format '{{.Architecture}}' $(BLOOD_BUILD_IMAGE)) \
		go test -c -o ../build/agent-tests .
	podman run --rm --init --read-only --cap-drop=all --workdir /tmp \
		-v "$(CURDIR)/build/agent-tests:/agent-tests:ro,z" \
		-v "$(CURDIR)/example:/example:ro,z" -e LEANVIK_BIN=/usr/local/bin/leanvik -e LEANVIK_SCOPE=0.1 \
		--entrypoint /agent-tests $(BLOOD_BUILD_IMAGE) -test.count=1
