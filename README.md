# Leanvik

Leanvik is a small AI agent that shows how to build a lean agent yourself, with an AI coding agent
doing much of the work. It gets one task, works on it with a few tools, prints the answer and exits.

> [!WARNING]
> **This is a demo, not a product.** It shows only the first steps of building an agent, and it
> deliberately leaves out parts that production agents need. Don't use it for production work.
>
> **Run it only in a container or sandbox.** The agent can run any command that the model asks for,
> and it follows the text of its skills. Use only skills that you trust, and don't give it access to
> secrets or data that you can't afford to lose or leak.

**Status on 2026-12-30:** there is a [specification](SPEC.md) and the start of the first version, in
Rust. The agent can work on a task with the tools `exec`, `read_file` and `write_file`, and it can use
skills. For the first version to share, only a container image is still missing. That version will come
without MCP, which follows after it.

## Why this project exists

Leanvik started from two other projects:

- **[Tarvik](https://github.com/redhat-et/tarvik)** is a lightweight agent runtime in Go. Developing
  it taught us which small mistakes break an agent, for example a time limit that stops the shell
  but not the program that the shell started.
- **[Lean Agents](https://github.com/redhat-et/leanagents)** measures how many agents fit on a
  server or a cluster. It has the benchmarks, the results and a
  [methodology for building lean agents](https://github.com/redhat-et/leanagents/blob/main/docs/methodology.md).

Leanvik turns these lessons into a short specification, and then into an agent that is small enough
to read. "Lean" is a design choice, not a property of one product or language.

## What it will do

| Part | What it does |
| --- | --- |
| Loop | Asks the model, runs its tool calls, and repeats until the model answers |
| Model | Any server with an OpenAI-compatible API |
| Tools | Runs commands, reads and writes files, and uses tools from MCP servers |
| Skills | Reads instructions in the [Agent Skills](https://agentskills.io/specification) format |

The [specification](SPEC.md) has the exact behavior, and the lesson behind many of the rules.

## What is left out on purpose

- **Safety controls:** no approval questions before a command runs, and no sandbox of its own
- **Long work:** no long-term memory and no summaries of long conversations. If the context is full,
  the task fails
- **Coordination:** no planning modules and no subagents
- **Operation:** no server and no user interface

A production agent needs at least some of these, and others such as access control, monitoring and
audit logs. If you need a lean runtime for more than a demo, look at Tarvik first.

## How it is built

- **Specification first:** the rules describe behavior, not a language, so that other languages can
  follow later. Each language gets its own folder, starting with `rust/`.
- **One set of tests:** the tests run the finished program from outside, so they work for all
  languages.
- **The process is part of the demo:** we record the prompts, the mistakes, the decisions that a
  person had to make, the time and the tokens.
- **Mostly written by an AI agent, for now:** the plan was that a person writes a part of each step and
  can explain all code. We [paused this](docs/rust-design.md#change-of-plan) to have a first version
  sooner. A person still checks the behavior and makes the decisions.

## Build and test

You need [rustup](https://rustup.rs/), Go 1.27.5 and
[golangci-lint](https://golangci-lint.run/) 2.16.0. Then run:

```bash
make check
```

It builds the program and runs the same checks as CI. The first run downloads the Rust version that
`rust/rust-toolchain.toml` names.

If you also have Rust from Homebrew, `~/.cargo/bin` must come first in your `PATH`. Otherwise the
pinned version is ignored without a warning. `which cargo` shows which one you use.

## Try it

You need a model server with an OpenAI-compatible API. Write the settings to `agent.toml`:

```toml
system_prompt = "You are a careful office assistant."
allowed_tools = ["read_file", "write_file"]
workspace = "work"

[model]
base_url = "http://localhost:8000/v1"
name = "my-model"
```

If your server needs a key, put it into the environment variable `LLM_API_KEY`, never into the file. Then
create the folder `work` with a text file in it, and run:

```bash
make build
rust/target/debug/leanvik --config agent.toml "Read notes.txt and write a summary to summary.md."
```

To use skills, add `skills_dir = "skills"` next to `workspace`. Each folder in it with a `SKILL.md` is a skill.
The model sees their names and descriptions, and reads the rest when it needs it. If a skill doesn't work, a
`warning:` line says why.

To let the model run commands, add `"exec"` to `allowed_tools`, but **only inside a container or sandbox**. A
command can do everything that your user can do. `workspace` is only the folder where it starts, not a limit.
An image for this comes with one of the next steps.

The [specification](SPEC.md#names-of-the-settings) has all settings. The agent refuses those that it doesn't
support yet.

## Dependencies

The Rust version uses few crates, and each one needs a reason:

| Crate | Why |
| --- | --- |
| `serde` | Turns the settings into Rust structs, and rejects unknown keys |
| `toml` | Reads the format of the settings file |
| `reqwest` | HTTP and TLS for the requests to the model |
| `serde_json` | Messages and the arguments of tool calls |
| `tokio` | The runtime that `reqwest` needs. It also starts commands and waits for signals |
| `rustix` | Stops all programs of a command at once, without `unsafe` in our code |
| `yaml-rust2` | Reads the header of a skill. YAML has too many ways to write a text for a parser by hand |

These crates need others, about 110 in total on macOS. Most of them came with HTTP and TLS.

## License

[Apache License 2.0](LICENSE)
