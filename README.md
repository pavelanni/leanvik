# Leanvik

Leanvik is a small AI agent that shows how to build a lean agent yourself, with an AI coding agent
doing much of the work. It gets one task, works on it with a few tools, prints the answer and exits.

> [!WARNING]
> **This is a demo, not a product.** It shows only the first steps of building an agent, and it
> deliberately leaves out parts that production agents need. Don't use it for production work.
>
> **Run it only in a container or sandbox.** The agent can run any command that the model asks for,
> and it follows the text of its skills. Text in the files that it reads can mislead it too. Use only
> skills and files that you trust, and don't give it access to secrets or data that you can't afford to
> lose or leak.

**Status on 2027-01-01:** there are two versions, one in Rust and one in Blood. Both have the tools `exec`, `read_file`
and `write_file`, and skills. The code in Rust also supports MCP servers, but no release has this yet. Blood comes next.
An AI agent wrote most of the code, see [How it is built](#how-it-is-built).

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

## What it does

| Part | What it does |
| --- | --- |
| Loop | Asks the model, runs its tool calls, and repeats until the model answers |
| Model | Any server with an OpenAI-compatible API |
| Tools | Runs commands, reads and writes files. In Rust also tools from MCP servers |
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

- **Specification first:** the rules describe behavior, not a language. Each language has its own folder, `rust/`
  and `blood/`.
- **One set of tests:** the tests run the finished program from outside, so they work for all
  languages.
- **The process is part of the demo:** we record the prompts, the mistakes, the decisions that a
  person had to make, the time and the tokens. The pages are in [docs/process](docs/process).
- **Mostly written by an AI agent, for now:** the plan was that a person writes a part of each step and
  can explain all code. We [paused this](docs/rust-design.md#change-of-plan) to have a first version
  sooner. A person still checks the behavior and makes the decisions.

## Versions

Each language has its own tag and its own image. The same first two numbers mean the same scope, checked by the
same tests:

| Scope | Rust | Blood |
| --- | --- | --- |
| 0.1: tools for commands and files, skills | `rust/v0.1.2`, `quay.io/panni/leanvik-rust:0.1.2` | `blood/v0.1.1`, [`quay.io/panni/leanvik-blood:0.1.1`](#the-blood-version) |
| 0.2: also MCP servers | Planned | Planned |

The [specification](SPEC.md#versions) has the rules.

## Try it

You need [Podman](https://podman.io/) 4.3 or later, and a model server with an OpenAI-compatible API. The
model must support tool calls. You don't need Rust or Go. On a Mac, Podman also needs its virtual machine:
`podman machine init --now`.

**1. Get the example and the image.** The image is for x86-64 and ARM, and Podman takes the right one:

```bash
git clone https://github.com/pavelanni/leanvik.git
cd leanvik
podman pull quay.io/panni/leanvik-rust:0.1.2
podman tag quay.io/panni/leanvik-rust:0.1.2 leanvik
```

To build it yourself instead, run `podman build -t leanvik rust`. This takes a few minutes at most.

**2. Copy the example and set your model.** Git ignores the folder `try`, so the address of your server can't
get into a commit. Change `base_url` and `name` at the end of `try/config/agent.toml`. If your server needs a
key, put it into the environment variable `LLM_API_KEY`, never into the file:

```bash
cp -r example try
read -rs LLM_API_KEY && export LLM_API_KEY
```

**3. Run the example.** The agent checks a list of 60 invented expenses. A skill in `try/config/skills` has the
rules:

```bash
podman run --rm --userns=keep-id:uid=1001,gid=1001 \
  --cap-drop=all --security-opt=no-new-privileges --read-only --memory=1g \
  -e LLM_API_KEY \
  -v ./try/config:/config:ro,Z -v ./try/work:/work:Z \
  leanvik --config /config/agent.toml "Check expenses.csv and write the result to report.md."
```

On Linux, the first start can take half a minute, because Podman copies the image for the user mapping. Later
starts take about a second.

**4. Check the result** in `try/work/report.md`. There are exactly four problems:

| Date | Employee | Problem |
| --- | --- | --- |
| 2026-11-10 | Ben Okafor | A hotel for 214 EUR. The limit is 180 |
| 2026-11-12 | Carla Mendes | Three meals for 73.40 EUR together. The limit is 60 for each day |
| 2026-11-19 | David Lindqvist | No receipt for 38.90 EUR |
| 2026-11-24 | Emma Rossi | A taxi for 67.50 EUR without approval. The limit is 50 |

With our model, 13 of 13 runs found these four and nothing else, in 5 to 9 seconds. Other models can give other
results.

[Running Leanvik](docs/running.md) explains the options of the command, how to use your own tasks and skills,
and what to do if something doesn't work.

## The Blood version

[Blood](https://github.com/anomalyco/blood) is a new language, still before its first stable release. This version
shows that the specification works for more than one language. We compared both in
[its last process page](docs/process/11-blood-image.md), and the [design](docs/blood-design.md) has the known
differences.

> [!WARNING]
> **Use no real secrets with the Blood version.** Nobody has audited its TLS. If your model server needs a key, create
> one only for the test, and revoke it afterwards.

The image is for x86-64 and ARM too. It accepts only model servers with TLS 1.3, or with plain HTTP. Pull it, or build
it with `podman build -t leanvik-blood blood`. Then use `leanvik-blood` in place of `leanvik` in the steps above:

```bash
podman pull quay.io/panni/leanvik-blood:0.1.1
podman tag quay.io/panni/leanvik-blood:0.1.1 leanvik-blood
```

## Build and test the code

You need [rustup](https://rustup.rs/), Go 1.27.5 and
[golangci-lint](https://golangci-lint.run/) 2.16.0. Then run:

```bash
make check
```

It builds the program and runs the same checks as CI, except for the image. For that, run `make image test-image`,
which needs Podman. The first run downloads the Rust version that `rust/rust-toolchain.toml` names.

The Blood version needs Blood 0.0.29, exactly this release, in `~/.blood/bin/blood`. Then run `make blood-lint
blood-test`. Without Blood, `make blood-test-linux` does the same in a container.

If you also have Rust from Homebrew, `~/.cargo/bin` must come first in your `PATH`. Otherwise the
pinned version is ignored without a warning. `which cargo` shows which one you use.

## Dependencies

The Rust version uses few crates, and each one needs a reason:

| Crate | Why |
| --- | --- |
| `serde` | Turns the settings into Rust structs, and rejects unknown keys |
| `toml` | Reads the format of the settings file |
| `reqwest` | HTTP and TLS for the requests to the model |
| `serde_json` | Messages and the arguments of tool calls |
| `tokio` | The runtime that `reqwest` needs. It also starts commands and waits for signals |
| `rustix` | Stops all programs of a command or of an MCP server at once, without `unsafe` in our code |
| `rmcp` | The official MCP SDK, for the tools of MCP servers |
| `yaml-rust2` | Reads the header of a skill. YAML has too many ways to write a text for a parser by hand |

These crates need others, about 120 in total on macOS. Most of them came with HTTP and TLS.

The Blood version uses only packages that come with Blood. JSON, processes and signals are in its standard library:

| Package | Why |
| --- | --- |
| `http` | Requests to the model |
| `tls`, `tls.awslc` | TLS. The second one has AWS-LC, a C library, as a compiled archive |
| `toml` | Reads the format of the settings file |
| `yaml` | Reads the header of a skill |

## License

[Apache License 2.0](LICENSE)
