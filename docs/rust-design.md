# Design of the Rust version

Status: approved on 2026-12-28. PR 0 adds the setup.

[SPEC.md](../SPEC.md) says what the agent does. This document says how we build the first version, in
which order, and why. If the two differ on behavior, the specification wins. The list of PRs below
replaces the shorter list in the specification's process section.

Decisions marked **(proposed)** were suggested by the AI agent and accepted in the review of this
document.

## Goals

- **For readers:** they can follow how a lean agent grows, one small step at a time, including the
  mistakes.
- **For the reviewer:** practice Rust on real code, see [What you need to know](#what-you-need-to-know).
- **For the project:** meet the specification's "Done means" section.

What would make this a failure, even if all tests pass: code that the reviewer can't explain, PRs
too large to follow, or a cleaned-up history that hides what went wrong.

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

Each PR adds the tests for its rules before the code. A rule can appear twice if a later part extends
it. A PR that grows past about 200 lines of Rust is split.

| PR | Adds | Rules | Rust focus | The person writes |
| --- | --- | --- | --- | --- |
| 0 | Toolchain, CI, Go test setup | None | Cargo project | Nothing |
| 1 | Command line and settings | None, see "Settings" in the specification | `Result`, `serde` | Checks of the settings |
| 2 | One question, one answer | R4 | `async`, structs for JSON | How to classify an answer |
| 3 | Loop with a basic `read_file` | R5, R6, R7, R8, R10 | Enums, `match`, ownership | When the loop stops |
| 4 | Complete file tools | R9, R14, R15 | Paths, slices, UTF-8 | How to cut text safely |
| 5 | Retries and cut-off answers | R1, R2, R3 | Error types | What to retry |
| 6 | `exec` | R7, R9, R11, R13 | Processes, pipes | How to limit the output |
| 7 | Stuck commands | R12 | `select!`, signals | The order of the cleanup |
| 8 | MCP over stdio | R8, R9, R13, R16, R17 | Using an `async` library | Names of the tools |
| 9 | MCP over HTTP | R9, R17 | Traits | Which errors the model sees |
| 10 | Skills | R15, R18 to R22 | Parsing, iterators | Validation of a skill |
| 11 | Benchmark image | None | Release builds | Nothing |

Between PR 3 and PR 4, `read_file` has no size limit and can leave the workspace. PR 3 must say so,
and the agent isn't used on real data before PR 4.

**Settings of later parts (proposed):** PR 1 knows all keys of the specification. If a setting needs
a part that doesn't exist yet, such as `mcp` before PR 8, the agent stops with exit code 2. It never
ignores such a setting silently.

## Structure

```text
SPEC.md
Makefile             build, lint, test: the same commands for people and CI
.github/workflows/   CI
docs/rust-design.md
docs/process/        one page per PR
tests/               Go module: tests, mock model server, mock MCP server
rust/                Cargo project
  src/main.rs        command line, exit codes
  src/config.rs      settings
  src/model.rs       requests to the model, retries
  src/agent.rs       messages and loop
  src/tools/         files.rs, exec.rs, and the common limit for results
  src/mcp.rs         MCP servers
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
- The mock servers use only the standard library. For MCP, we decide in PR 8 whether to use the
  official Go SDK instead.
- Tests of the agent's time limits use limits of 1 or 2 seconds, because the settings are whole
  seconds. Tests of the Go helpers can use shorter ones.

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
| `rmcp` | 3.17 | Official MCP SDK, without its default features, which include the server side | 8 |

Not used **(proposed)**:

- **`clap`:** the agent has one option and one argument, so the standard library is enough.
- **`anyhow` and `thiserror`:** we write our error types by hand, because they are a good
  exercise and show how errors work in Rust.

Two choices wait for their PR. Stopping a process group needs a system call, and our own code has no
`unsafe`, so PR 7 needs a small crate such as `nix` or `rustix`. PR 10 decides how to parse the
header of a skill, with a YAML crate or by hand.

## Working on a PR

1. Start a new session with the specification, this document and the PR's row. This also keeps the
   context small.
2. Write the tests and see them fail.
3. The AI agent writes the code around the person's part, and explains the one or two new ideas.
4. The person writes their part. The AI agent reviews it.
5. Run the checks of CI locally, then review the PR.
6. Finish the process page, and merge when the person can explain the code.

**The process page (proposed):** `docs/process/NN-topic.md`, committed in the same PR. It has the
prompt, what went wrong, what the person decided, the time and the tokens. It is public, so it must
not contain secrets or private details. `docs/process/00-setup.md` also covers this planning session.

## Open questions about the specification

The answers change behavior, so they go into `SPEC.md`, not here.

| Question | Suggestion | Needed for |
| --- | --- | --- |
| Is an MCP server that isn't reachable at the start exit code 1 or 2? | 1, because the settings can be right | PR 8 |
| How does the agent cut a result inside a character of several bytes? | Before the character, so that the text stays valid UTF-8 | PR 4 |
