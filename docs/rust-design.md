# Design of the Rust version

Status: approved on 2026-12-28, changed on 2026-12-30, see [Change of plan](#change-of-plan).

[SPEC.md](../SPEC.md) says what the agent does. This document says how we build the first version, in
which order, and why. If the two differ on behavior, the specification wins. The list of PRs below
replaces the shorter list in the specification's process section.

Decisions marked **(proposed)** were suggested by the AI agent and accepted in the review of this
document.

## Change of plan

On 2026-12-30, the person decided to have a first working version early in January 2027, to share it
with their team. We keep the original plan readable and mark what changed:

| Topic | Before | Now |
| --- | --- | --- |
| Exercises | The person writes a part of each PR | Postponed. They can come back for readers who want to extend the agent |
| Explaining the code | Nothing is merged that the person can't explain | Paused until the exercises are back. The person checks the behavior and the decisions, and a second AI agent reviews each PR |
| Size of a PR | At most about 200 lines of Rust | No fixed limit, one topic per PR |
| MCP | PRs 8 and 9 | Not in the first version, but the next step after it |
| Blood | After all of Rust | Starts after the first version in Rust. MCP is part of its plan too, see below |

What didn't change: tests before code, and all safety rules, because people will run this version with
`exec`.

## Goals

- **For readers:** they can follow how a lean agent grows, one small step at a time, including the
  mistakes.
- **For the reviewer:** practice Rust on real code, see [What you need to know](#what-you-need-to-know).
- **For the project:** meet the specification's "Done means" section.

What would make this a failure, even if all tests pass: code that the reviewer can't explain, PRs
too large to follow, or a cleaned-up history that hides what went wrong. The
[change of plan](#change-of-plan) accepts the first two for now.

All sizes and the number of PRs are estimates. We change them when we learn more.

## What you need to know

You don't have to be an expert in Rust to review this code, or to build the agent yourself along with
us. If you have completed [Rustlings](https://rustlings.rust-lang.org/), you know enough to follow
what the AI agent is doing, and to use each step as an exercise.

- **We expect** the basics: ownership and borrowing, structs, enums, `match`, `Option` and `Result`.
- **We explain** what is new in each PR, for example `async`, our own error types, and how to start
  and stop processes.
- **For the tests,** it helps if you can read simple Go, but you don't have to write any.

## Approaches

| Approach | For | Against |
| --- | --- | --- |
| **Thin agent first, then one complete part at a time** | Answers a real question from PR 2. Each PR has one topic and its rules | Some files are reopened and changed |
| All parts quickly, then harden | Early demo and early benchmark | Large first PRs, with the mistakes that the specification warns about |
| Module by module, the loop last | Each file is written once | The tests run the finished program, so most can't pass until the end |

**Decision:** the first one. That files change along the way is useful here, because readers see how
the design develops.

## Steps

Each PR adds the tests for its rules before the code.

| PR | Adds | Rules | Rust focus |
| --- | --- | --- | --- |
| 0 | Toolchain, CI, Go test setup | None | Cargo project |
| 1 | Command line and settings | None, see "Settings" in the specification | `Result`, `serde` |
| 2 | Model, loop, `read_file` and `write_file` | R4 to R10, R14, R15. R7 without the exit code, R8 without MCP | `async`, enums, paths, UTF-8 |
| 3 | `exec` | R7, R9, R11, R12, R13 | Processes, pipes, `select!`, signals |
| 4 | Retries, cut-off answers, skills | R1, R2, R3, R15, R18 to R22 | Error types, parsing |
| 5 | Container image, instructions, an example task | None | Release builds |
| | **First version to share** | | |
| 6 | MCP over stdio and HTTP | R8, R9, R13, R16, R17 | Using an `async` library, traits |
| 7 | Benchmark image | None | None |

The first plan had 12 smaller PRs. Its version is in the history of this file.

**Blood** starts after PR 5, in this order:

1. **A short trial:** an HTTP request to a model server, JSON, stopping a process group, and one call to
   an MCP server with Blood's own package `pkg/mcp`.
2. **The same scope as the first version in Rust,** checked by the same Go tests.
3. **MCP over stdio and HTTP,** with the tests from PR 6.

The trial is done, and the answer is yes: see [its results](process/06-blood-trial.md). The next step has its own
document, the [design of the Blood version](blood-design.md).

Blood changes daily, so we pin one release, v0.0.29 since 2026-12-31, and update it only on purpose. The trial
also has to answer whether its HTTP client can reach a model server without TLS in a private network.
For MCP over HTTP, its default settings allow only HTTPS to public addresses and HTTP to `127.0.0.1`.

**Settings of later parts (proposed):** PR 1 knows all keys of the specification. If a setting needs
a part that doesn't exist yet, such as `mcp` before PR 6, the agent stops with exit code 2. It never
ignores such a setting silently.

## Structure

```text
SPEC.md
Makefile             build, lint, test: the same commands for people and CI
.github/workflows/   CI
docs/rust-design.md
docs/process/        one page per PR
docs/running.md      how to use the image
example/             a task to try: config/ with settings and a skill, work/ with the data
tests/               Go module: tests, mock model server, mock MCP server
  image/             tests of the container image
rust/                Cargo project
  Containerfile      the container image
  src/main.rs        command line, exit codes
  src/config.rs      settings
  src/model.rs       requests to the model, retries
  src/agent.rs       messages and loop
  src/tools/         files.rs, exec.rs, and the common limit for results
  src/mcp.rs         MCP servers
  src/group.rs       Process groups of commands and MCP servers
  src/secrets.rs     Keeps the API key and tokens out of errors
  src/skills.rs      skills
```

The split into files is **proposed**. A file is created in the PR that needs it, not before.

## Tests

**Decision:** the tests and the mock servers are in Go.

| Language | For | Against |
| --- | --- | --- |
| **Go** | The standard library has HTTP servers and process handling. Easy to read, also without much Go experience | A second toolchain |
| Python with pytest | Known to many readers who work with AI | A second toolchain, an environment and packages |
| Rust | More practice, one toolchain | Less neutral for later languages, and more new Rust to review in each PR |

Rewriting the tests in Rust is a possible exercise for readers.

How they work **(proposed)**:

- The environment variable `LEANVIK_BIN` has the path of the program to test, so the same tests run
  against every language. Without it, the tests stop with an error. The path must be
  absolute, because Go runs the tests inside `tests/`.
- The tests always run with `-count=1`. Go's test cache doesn't notice a rebuilt program outside its
  own module, so it would show an old result.
- A test fails if a process still has the agent's output open one second after the agent ended,
  whatever the exit code is. It also fails if the agent prints more than 10 MiB.
- The names start with the rule, for example `TestR05_RunsAllToolCallsInOrder`.
- The mock model server returns prepared answers in order and records the requests. A test checks
  both what the agent printed and what it sent.
- The mock servers use only the standard library, with one exception that comes with MCP in version 0.2: an MCP server
  with the official Go SDK, in a Go module of its own. In the trial, it found a bug in Blood's client. Broken MCP
  servers will be written by hand.
- Tests of the agent's time limits use limits of 1 or 2 seconds, because the settings are whole
  seconds. Tests of the Go helpers can use shorter ones.

**The image** has a few tests of its own in `tests/image`, for example that it stops quickly and works with any
user. `make test-image` runs them, and then all other tests again inside the image, with the program in it.

Only unit tests for small pure functions, such as cutting text, are in Rust.

## Toolchain and dependencies

`rust/rust-toolchain.toml` pins the Rust version, starting with 1.101.0, and CI uses the same file.
This needs `cargo` from `rustup`. If Homebrew's Rust comes first in the `PATH`, the file is ignored
without a warning.

CI **(proposed)** runs `cargo fmt --check`, `cargo clippy --locked --all-targets -- -D warnings`,
`cargo test --locked`, `golangci-lint` and the Go tests, on Linux and macOS. Both matter, because
process groups and signals are where they could differ.

- **`--locked`** makes Cargo fail if `Cargo.lock` doesn't match `Cargo.toml`, so CI tests exactly the
  crates that we committed.
- **`--all-targets`** makes clippy check the unit tests too.

Versions checked on 2026-12-28. The choice of crates, except `tokio` and `rmcp`, is **proposed**.

| Crate | Version | Why | From PR |
| --- | --- | --- | --- |
| `serde`, `toml` | 1, 1.2 | Settings, with errors for unknown keys | 1 |
| `tokio` | 1.55 | Needed by `rmcp`. One thread, only the features that we use | 2 |
| `reqwest` | 0.13 | HTTP and TLS. `rmcp` uses the same version, so there is only one copy | 2 |
| `serde_json` | 1 | Messages and tool arguments | 2 |
| `rustix` | 1.1 | Stops a process group. Only the features for processes | 3 |
| `yaml-rust2` | 0.13 | Headers of skills. Without its default features, it needs four other crates | 4 |
| `rmcp` | 3.17 | Official MCP SDK, without its default features, which include the server side | 6 |

Not used **(proposed)**:

- **`clap`:** the agent has one option and one argument, so the standard library is enough.
- **`anyhow` and `thiserror`:** we write our error types by hand, because they are a good
  exercise and show how errors work in Rust. So far, there is only one.

`reqwest` reads the certificates of the system when the agent starts, also for an address with `http://`. So
the container image needs the package `ca-certificates`. Red Hat's image UBI minimal, on which ours is built,
has it.

The image also needs a small init process. Programs that `exec` stops in the background become children of
process 1. If that is the agent, nobody removes them from the process table. We use `catatonit`, which Podman
uses too. The better known `tini` isn't in the package repositories of UBI.

The loop runs in one thread. Since PR 3, there is a second one that only waits for `SIGINT` and `SIGTERM`,
because the first one can't react while nobody reads its output.

Stopping a process group needs a system call, and our own code has no `unsafe`. So PR 3 added `rustix`. The
crate `nix` would work too, but it has more parts that we don't use.

PR 4 uses a YAML crate for the headers of skills, because a parser by hand was the reason for rule R20.
`serde-saphyr` would fit better to `serde`, but it needs 11 other crates. Both gave the same result for more
than 1,000 real skills.

Two files have an error type of their own: `model.rs` has to know which failures are temporary, and `mcp.rs` whether
the settings are wrong. Elsewhere, an error is only a text for a person or the model.

**MCP:** `mcp.rs` uses `rmcp` in its own way in four places:

- **We start the programs ourselves,** and `rmcp` gets only their pipes. Its own function reads an answer that is too
  large up to its end, and it needs up to 6 seconds to stop a program.
- **A second attempt:** `rmcp` gives up if a server offers a list of only old versions of the protocol, as the official
  Go SDK does over HTTP with sessions. After this one error, we connect again and ask for an old version.
- **No repeated calls:** we switch off that `rmcp` starts a new session and sends a call again.
- **Nothing in the background:** if a stream breaks, `rmcp` would connect again and again. We switch that off too.

`group.rs` has a list of all process groups. The thread for signals needs it: if the first thread can't react, it ends
the program itself, and Rust doesn't drop the values of other threads then.

## Working on a PR

1. Start a new session with the specification, this document and the PR's row. This also keeps the
   context small.
2. Write the tests and see them fail.
3. The AI agent writes the code.
4. Run the checks of CI locally. A second AI agent reviews the PR.
5. The person checks the behavior and the decisions.
6. Finish the process page, and merge.

**The process page (proposed):** `docs/process/NN-topic.md`, committed in the same PR. It has the
prompt, what went wrong, what the person decided, the time and the tokens. It is public, so it must
not contain secrets or private details. `docs/process/00-setup.md` also covers this planning session.

## Open questions about the specification

The answers change behavior, so they go into `SPEC.md`, not here. No question is open now.

| Question | Answer | Rule |
| --- | --- | --- |
| Is an MCP server that isn't reachable at the start exit code 1 or 2? | 1, because the settings can be right | R17 |
