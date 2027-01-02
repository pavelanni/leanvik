# Design of the Blood version

Status: approach approved on 2026-12-31. All five [steps](#steps) are built.

[SPEC.md](../SPEC.md) says what the agent does, and the [design of the Rust version](rust-design.md) has the
decisions that apply to all languages. This document has only what is different in Blood. The
[trial](process/06-blood-trial.md) showed that Blood can do what we need.

## Goals

- **Version 0.1 in Blood:** everything in the specification except MCP, checked by the same tests as in Rust.
- **A fair look at the language:** we count failed builds, time and tokens for each step, next to those of Rust.
- **A test of the specification:** where the two versions differ, the text or the tests weren't clear enough.

**Not a goal:** MCP, which is version 0.2, and a faster or smaller agent than the one in Rust.

The shared tests have MCP already, because the version in Rust came first. Until Blood has it too, its targets in the
`Makefile` set `LEANVIK_SCOPE=0.1`. This leaves out the tests for MCP, and changes no other test.

**What would make this a failure, even if all tests pass:** a test that we changed only so that Blood passes it, or a
comparison that hides what made one side easier.

## Which release

**Blood 0.0.29**, tag commit `e81cbcb1b714fe58b5f7105029795fb684385674`. We checked it on 2026-12-31:

| Question | Answer |
| --- | --- |
| Does the code of the trial still work? | Yes, without changes. All its tests passed on Linux x86-64 |
| Is [issue 13982](https://github.com/anomalyco/blood/issues/13982) fixed? | No. It affects only MCP, and our workaround still works |
| Can it stop a process group and still read its output, without C code? | No. `IoChild.abort` stops the group, but it also closes the output. So version 0.1 needs the permission for C code, only for `kill` |

**We change the release only on purpose,** between two PRs and never inside one. Blood has a file for each release in
[`releases/migrations`](https://github.com/anomalyco/blood/tree/dev/releases/migrations) that lists what changes, and
`blood rewrite` can apply a part of it. We read this file first. The next one is for version 2027.1.1. As of
2026-12-31, one of its changes concerns us: `http.RequestError` gets a new case. So our code has a default for
unknown cases, and treats them as permanent.

## Signals and waiting

Both reviews of the trial found a place that waited without looking for signals. So this is the main decision.

| Approach | For | Against |
| --- | --- | --- |
| **The main thread waits for signals, one task does the work** | Every wait can be stopped, also a request to the model. No polling between steps | Two threads, like in Rust |
| One thread that waits in short slices | Simple, as in the trial | A request to the model can't be stopped |

**Decision:** the first one. How it works:

1. The main thread reads the settings, the key and the environment, because a task in Blood can't read them.
2. It starts to watch for signals, and only then starts the task. On Linux, the order matters.
3. It sleeps until a signal comes or the task ends. After a signal, it cancels the task.
4. The task prints the last lines too, because nobody may be reading them. After a signal, the main thread gives it one
   second to end. Then it starts another task for the last lines, and ends the program, also if they can't be printed.

**One file, `wait.blood`, has all functions that wait.** Each one can be cancelled, except a wait of 1 millisecond while
`exec` stops programs. `make blood-lint` fails if another file calls one of Blood's own waiting functions. This rule has
a reason: `std.time.sleep` ignores a cancelled task, and only `std.tasks.sleep` ends. In our experiment, the first one
slept on for its full 20 seconds.

While a command runs, `exec` still looks for a cancelled task every 50 milliseconds. Nothing runs between two steps.

**Tried with small programs** on macOS and Linux: a signal ended a request, a connection attempt, a command and a wait in
less than 0.1 seconds. We tried the end after blocked output, and the client below, only on macOS.

## HTTP client

Blood has several HTTP clients. The simple one from the trial, `http.ClientFetch`, reads the whole answer first. If the
connection breaks in the middle of an error, it loses the status and `Retry-After`, but R1 needs both. So we use
`http.Client.Reactor`, which returns the status first and the text after it.

| Case | R1 says | What this client reports |
| --- | --- | --- |
| The server never answers the start of TLS | Try again | A timeout while connecting |
| The connection breaks in the text of an error | The status counts | Status, `Retry-After` and the broken text |
| The server sends the status and then hangs | Don't try again | The status, then a timeout |

**Our own limit for answers (R23):** `wait.request` counts the bytes and stops above the limit. The client has a setting
for this, `max_response_bytes`, with 8 MiB by default. But it has no effect when we read the text in parts, as we do.

TLS comes from AWS-LC, as in the trial. Blood's wrapper around it isn't audited, so the rule stays: **no real secrets
with Blood**, except a temporary key for a short test.

## Structure

The files are the same as in Rust where possible, so that readers can compare them. There are no folders inside, because
Blood wants one namespace per folder.

```text
blood/
  package.blood, package.lock   pinned release, packages, and what each one may access
  Containerfile                 build, tests and the final image
  main.blood                    command line, exit codes
  wait.blood                    signals, and everything that waits
  config.blood                  settings
  model.blood                   requests to the model, retries, hiding the key
  agent.blood                   messages and loop
  tools.blood                   allowed tools and the common limit for results
  files.blood, exec.blood       the tools
  skills.blood                  skills
  output.blood                  lines on stderr
  *_tests.blood                 tests for small pure functions
```

| Package | Why |
| --- | --- |
| `http` | Requests to the model |
| `tls`, `tls.awslc` | TLS. The second one contains C code, as a compiled archive with a checksum |
| `toml` | Settings |
| `yaml` | Headers of skills |

JSON, processes and signals are in Blood's standard library.

## Tests

- **The shared Go tests decide.** There are more than 125 of them. PRs 1 to 3 have a list of the tests that must pass, and
  the list only grows. From PR 4 on, all of them must pass.
- **New shared tests** come from the lessons of the trial. Rust must pass them too: a key with escaped letters and
  hyphens, such as `\u002d`, a signal while the text of an answer is still coming, and a server that closes the
  connection between two requests.
- **Linux decides, in a container.** On a Mac, the tests run without one, for quick feedback. CI has one more job, only
  on Linux x86-64. We run the tests on Linux arm64 by hand, in Podman on a Mac.

## Steps

The same five steps as in Rust, so that we can compare each one:

| PR | Adds | Compare with Rust |
| --- | --- | --- |
| 1 | Pinned release, CI, command line, settings. Removes the trial | [PR 1](process/01-settings.md), and a part of PR 0 |
| 2 | Signals, model, loop, cut-off answers, `read_file` and `write_file` | [PR 2](process/02-model-loop-files.md) |
| 3 | `exec` | [PR 3](process/03-exec.md) |
| 4 | Retries, skills | [PR 4](process/04-retries-skills.md) |
| 5 | Container image and instructions | [PR 5](process/05-image.md) |

After PR 5, we tag `blood/v0.1.0`.

## Comparison with Rust

| What | How we count it |
| --- | --- |
| Failed builds | Commands that build, check or test, where the compiler refused the code. From the session logs, with [one script](../scripts/count-builds.py) for both languages |
| Time and tokens | As in [PR 0](process/00-setup.md#time-and-tokens) |
| Size | Lines of code without tests, size of the program and the image, peak memory |

The numbers for Rust already exist in the logs. They are approximate: the script
assigns commands to a PR by time, and it can't see errors that went to a log file or came from the background:

| | PR 1 | PR 2 | PR 3 | PR 4 | PR 5 |
| --- | --- | --- | --- | --- | --- |
| Commands that build or test | 16 | 14 | 23 | 26 | 8 |
| Refused by the compiler | 2 | 1 | 0 | 1 | 0 |

**This comparison isn't fair, and we say so next to the numbers:**

- **For Blood:** the tests, the specification and a finished version in Rust already exist, and so does the trial.
- **For Rust:** the AI model has seen much more Rust than Blood.
- One run per language is an example, not a measurement.

## Known differences

- **TLS 1.3 only.** The Rust version also accepts servers with TLS 1.2.
- **Links to names that aren't UTF-8:** the file tools refuse them, also if the target is inside the workspace. In Rust,
  they work.
- **Variables that aren't UTF-8:** commands don't get them. In Rust, they do.
- **Ignored signals:** if the agent starts with SIGINT ignored, as a background job of a script does, its commands
  ignore it too. In Rust, they don't. The agent itself stops in both.
- **Proxy settings** such as `HTTPS_PROXY` work in Rust. We haven't checked them in Blood.
- **Unusual headers of skills:** the two YAML parsers differ in details. For example, a skill with the name `007` is `7`
  in Rust and `007` in Blood, and `True` is `true` in Rust. Blood refuses control characters,
  and keys that are the same number, such as `1.0` and `1.00`. It ignores tags that don't fit, such as `!!int abc`, and
  Rust skips such a skill. Normal headers give the same result.
- **Aliases in YAML:** Blood's parser accepts them even with a limit of 0, so our code has to look for them itself (R21).
