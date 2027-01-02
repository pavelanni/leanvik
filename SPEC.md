# Leanvik: specification of a lean agent

Status: draft from 2026-12-28. The first version is in Rust. The specification doesn't depend on
the language, see [Other languages](#other-languages).

## Why

Show readers how to build a lean agent themselves, with an AI coding agent doing the work. The
message: "lean" is a design choice, not a property of one product or language. The result is a
demo, not a product, and not a competitor to [Tarvik](https://github.com/redhat-et/tarvik).

The parts of an agent (loop, tools, MCP client, skills) are common knowledge. This specification
adds the lessons from developing Tarvik and from running it in
[three benchmarks](https://github.com/redhat-et/leanagents).

## Usage

```bash
leanvik --config agent.toml "Answer this question..."
```

It works on one task and exits. With `-` as the task, it reads the task from stdin.

- `--config` is required, exactly once, before or after the task. The form `--config=agent.toml` isn't
  supported.
- A task that starts with a hyphen is wrong usage, so that a mistyped option doesn't become a task.
  Such a task can still come from stdin.
- An empty task is wrong usage, also from stdin. A task with only whitespace counts as empty. Other
  tasks aren't changed.

| Output | Content |
| --- | --- |
| stdout | Only the final answer, with a line break at the end |
| stderr | One line per tool call: tool name, seconds, size of the result. No contents by default |
| Exit code | 0: final answer. 1: the task failed. 2: wrong usage or settings |

The agent adds the line break only if the answer doesn't end with one. If it can't print the answer, the
task failed.

The last line on stderr has the totals: steps, tokens, seconds. The exact formats are under
[Interface](#interface).

## Parts

| Part | What it does |
| --- | --- |
| Model | One API: OpenAI-compatible chat completions, without streaming |
| Memory | The list of messages of this task, in memory only |
| Tools | `exec`, `read_file`, `write_file`, and the tools of the MCP servers |
| MCP client | Streamable HTTP and stdio. Only tools, no resources or prompts. In Rust: the official SDK, `rmcp` |
| Skills | [Agent Skills](https://agentskills.io/specification): a folder with instructions per skill |
| Loop | Ask the model, run its tool calls, add the results, repeat until it answers |

## Settings

One TOML file. The API key and the tokens of MCP servers come only from the environment, never from
the file or the command line.

| Setting | Default |
| --- | --- |
| Model address and name, system prompt | None, required |
| Allowed tools | None. No list means no tools |
| Workspace | The current directory |
| Skills folder | None |
| MCP servers | None |
| Maximum number of steps | 40 |
| Time limit of a command | 120 seconds |
| Time limit of an MCP server, for its start and for each call | 120 seconds |
| Largest tool result | 32 KiB |
| Time limit of a request to the model, for each attempt | 300 seconds |
| Attempts after a temporary failure | 5 |

There is no setting for the time limit while connecting to the model: it is 10 seconds, or half the time
limit of the request if that is less.

An unknown setting is an error, so that a typing mistake can't switch off a limit. Errors about the
settings show only the names of keys, servers, tools and environment variables, never other values from the
file, because these could be secrets.

Limits must be at least 1. There are two exceptions: the attempts after a temporary failure can be 0, which
means no retries, and the largest tool result must be at least 256 bytes, because its markers need some
space. The workspace and the skills folder must be existing folders, and their paths can't be empty. The
system prompt, the model's address and its name can't be empty, and only whitespace counts as empty. The
model's address starts with `http://` or `https://`. It can't have a user, a password, a `?` or a `#`.

A name in `allowed_tools` that doesn't exist is also an error in the settings, with exit code 2 and a
message that has the name. Most likely it is a typing mistake, and the model would miss a tool
without anyone noticing. The agent checks the names of MCP tools after their servers have started, see R17.

## Interface

The tests check these names and formats, so they are the same in all languages. The wording of
other messages is free.

### Names of the settings

The defaults are under [Settings](#settings). Relative paths start at the current directory.

| Key | Type | Setting |
| --- | --- | --- |
| `system_prompt` | Text | System prompt |
| `allowed_tools` | List of texts | Allowed tools, with the full names of MCP tools |
| `workspace` | Path | Workspace |
| `skills_dir` | Path | Skills folder |
| `max_steps` | Integer | Maximum number of steps |
| `exec_timeout_seconds` | Integer | Time limit of a command |
| `mcp_timeout_seconds` | Integer | Time limit of an MCP server, for its start and for each call |
| `max_result_bytes` | Integer | Largest tool result, including the markers below |
| `model.base_url` | Text | Model address. The agent adds `/chat/completions` |
| `model.name` | Text | Model name |
| `model.timeout_seconds` | Integer | Time limit of a request to the model |
| `model.max_retries` | Integer | Attempts after a temporary failure, not counting the first request |
| `mcp.<server>.url` | Text | Address of an MCP server with Streamable HTTP |
| `mcp.<server>.command` | List of texts | Program and arguments of an MCP server with stdio |
| `mcp.<server>.token_env` | Text | Name of the environment variable with the token of this server |

Each MCP server has either `url` or `command`, and it can't be empty. The server's name has only ASCII
letters, digits and hyphens.

```toml
system_prompt = "You answer questions about contracts."
allowed_tools = ["exec", "read_file", "crm__find_customer"]

[model]
base_url = "http://localhost:8000/v1"
name = "my-model"

[mcp.crm]
url = "http://localhost:9000/mcp"
token_env = "CRM_TOKEN"
```

The API key is in the environment variable `LLM_API_KEY`. If it isn't set or empty, the agent sends no
`Authorization` header, because local model servers often need no key. A key that can't be in a header,
for example with a line break, is an error with exit code 2. No error shows the key, also if the model
server repeats it. Spaces around the key don't count. A key with fewer than 8 characters isn't hidden,
because it is no real key, only a dummy for a local server.

`token_env` is optional. A server with `url` gets the token as `Authorization: Bearer <token>`. A
server with `command` gets the variable in its environment, under the same name. If `token_env` names a
variable that isn't set or empty, that is an error in the settings, and it has the name of the variable. The
agent checks this before it starts the first server, and only for servers that it will start, see R17.

### Tools

| Tool | Arguments | Result |
| --- | --- | --- |
| `exec` | `command` | stdout and stderr together, then the exit code marker |
| `read_file` | `path`, optional `offset` and `limit` | The lines of the page, without line numbers |
| `write_file` | `path`, `content` | A short confirmation |
| `<server>__<tool>` | From the MCP server | The text from the MCP server, see below |

- `exec` runs `sh -c` with the command, in the workspace and with empty stdin. Its result always has a marker
  with the exit code, also for 0, or with the time limit. If a signal ended the shell, the exit code is 128
  plus the number of the signal, as shells show it.
- `exec` returns the start of a large output. It reads the rest and throws it away, so that the command can go
  on.
- A command that reaches the time limit isn't a failed call. The model gets the output until then, and the
  marker always has the word `seconds`, also for 1.
- `offset` is the first line to read and starts at 1. `limit` is the largest number of lines.
- A page of `read_file` ends after a whole line. If a single line is too large for a page, it is cut, with
  `[truncated]`, and the next page starts after this line.
- An `offset` after the end of the file is an error that has the number of lines. An empty file is an empty
  result.
- `exec` and `read_file` replace bytes that aren't valid UTF-8 with `�`. Both file tools refuse everything that isn't
  a regular file, such as a named pipe.
- `write_file` replaces an existing file and creates missing folders.
- Two underscores separate server and tool, so an MCP tool can't have the name of a built-in tool.

MCP is in version 0.2, see [Versions](#versions). The result of an MCP tool:

- It has the text parts, joined with a line break. The text of an embedded resource counts as text.
- Each other part becomes a line: `[not shown: image]`, `[not shown: audio]`, `[not shown: resource]` or
  `[not shown: link]`. An embedded resource without text is a `resource`, whatever it contains.
- If there are no parts but structured data, the result is that JSON.
- If the server marks the result as an error, the call failed. It also failed if the server needs something from
  the agent first, such as input from a person or an answer of the model.
- Then the limit for every tool result applies (R9), with `[truncated]`. Only an answer above the much larger limit
  of R23 is a failed call.

A result that is too large is cut before a character, never inside one, so it stays valid UTF-8.

If a tool call fails, its result starts with `error:`. A command that ran and returned an exit code
other than 0 isn't a failed call. Markers are lines of their own at the end of a result:

| Marker | Meaning |
| --- | --- |
| `[exit code: 1]` | The command ended with this exit code |
| `[timed out after 120 seconds]` | `exec` stopped the command. Replaces the exit code |
| `[truncated]` | A part of the result is missing. Comes before the other markers |
| `[next page: offset=201]` | The file has more lines, starting with this one |

### Lines on stderr

```text
warning: skills/report/SKILL.md: missing description
step=1 tool=read_file seconds=0.01 bytes=5120 status=ok
step=2 tool=crm__find_customer seconds=0.84 bytes=61 status=error
error: stopped after 2 steps
total steps=2 input_tokens=8210 output_tokens=342 seconds=6.20
```

- A step is one answer of the model. Failed requests that are repeated don't count, but each request
  to continue a cut-off text does.
- Each tool call has its own line, so a step can have several lines or none.
- `bytes` is the size of the result that the model gets. `status` is `error` if the result starts
  with `error:` because the call failed. A call that didn't run because the answer was cut off has a line
  too.
- `tool` is the name that the model used. Each character that isn't visible ASCII becomes `?`, and so does
  an empty name. Only the first 100 characters are shown.
- A `warning:` line is a problem that doesn't stop the task. There is one before each wait for a new attempt,
  with the error and the seconds.
- After `SIGINT` or `SIGTERM`, the error is `stopped by SIGINT` or `stopped by SIGTERM`. A tool call that was
  stopped has no line. If nobody reads the output, the agent can't print these lines. It still ends after
  about one second. Other signals, such as `SIGHUP`, aren't handled.
- The `total` line is always the last one, also with exit code 1. With exit code 2, there is only an
  `error:` line, because the model got no request.

## Behavior

Each rule is one test or more.

### Model

- **R1 Failed requests:** retry 429, 5xx and failed connections, also timeouts while connecting and
  connections that break before the answer is complete. Wait longer each time, and respect `Retry-After`.
  Don't retry if the request was sent and then timed out, also if the status was already there. Don't retry if
  the agent refused the server's certificate. Don't follow redirects, because they could send the messages to
  another server. Details:
  - The waits are 1, 2, 4, 8 and 16 seconds, then always 30. Each step starts again with 1 second and with
    all attempts.
  - If `Retry-After` asks for a longer wait, the agent waits that long. If it asks for more than 120
    seconds, the task fails at once. Only the form with seconds counts, a date is ignored.
- **R2 Cut-off answers:** if the model reached its output limit, never run a half-written tool call.
  Run no tool call of that answer, and return an error for each one, so that the model can try again
  with a shorter call. Ask the model to continue a cut-off text, and keep the part that is already
  there. Both count as steps. Details:
  - The agent joins the parts of a text without changing them. If a part doesn't end with a space or a line
    break, the request to continue says that the next one may have to start with it.
  - An answer with text and tool calls counts as a tool call. The final answer never has text from before a
    tool call.
  - A cut-off answer without text and without tool calls is an error. If the model sends no text when it
    should continue, R4 applies: the task fails, because the first part could be only half an answer.
- **R3 Reasoning:** if the server returned the model's reasoning, send it back within the task. It can be
  in the fields `reasoning_content`, `reasoning` and `reasoning_details`. The agent returns them unchanged,
  under the same name. They never count as text.
- **R4 Empty answers:** an answer without text and without tool calls is an error, not a result. Only
  whitespace counts as no text. If the server stopped an answer with a content filter, that is an error too,
  also if there is a text or a tool call. Some servers send an error with status 200, in the field `error`. The
  agent shows its message, and doesn't retry.

### Loop and tools

- **R5 Several tool calls in one answer:** run all of them, in order, and return every result with
  its ID.
- **R6 Bad tool calls:** invalid arguments or an unknown tool go back to the model as an error. The
  agent doesn't stop. If the arguments aren't a JSON object, the agent sends `{}` in their place with the
  next requests, because some servers refuse a history with broken arguments. The error has the start of
  the original text. A call with missing parts, for example without an ID, gets a replacement for them, so
  that the next request is complete.
- **R7 Failed tools:** the model sees the error text and the exit code.
- **R8 Allowed tools:** the model sees only allowed tools, and the agent refuses all others. This
  includes MCP tools.
- **R9 Large results:** every tool result is limited. The model learns that something is missing.
- **R10 Limits:** after the maximum number of steps, stop with a clear error and exit code 1. Do the
  same if the model server refuses a request because the context is full, and show the server's
  message, if it isn't too large (R23).

### Commands and files

- **R11 Large output:** `exec` keeps a limited amount in memory, however much the command prints.
- **R12 Stuck commands:** each command has its own process group. `exec` stops the whole group at the
  time limit, and also when the command ends, so programs in the background don't run on. It uses
  `SIGKILL`, because programs can ignore other signals. If the agent gets `SIGINT` or `SIGTERM`, it stops the
  group and ends with exit code 1. Two cases aren't covered: programs that start their own session or process
  group, and an agent stopped with `SIGKILL`. For these, the container has to clean up. On Linux, GNU
  `timeout` starts its own process group. If such a program keeps the output open, `exec` still returns
  after about one more second.
- **R13 No secrets for commands:** programs that `exec` starts don't get the API key or the tokens of
  MCP servers in their environment. An MCP server with stdio gets only its own token. Errors and
  warnings hide the tokens like the API key, also in results that the model gets for failed calls. A token with
  fewer than 8 characters isn't hidden. The agent doesn't follow redirects of MCP servers, because
  they could send the token to another server.
- **R14 Large files:** `read_file` returns pages, and says how to get the next one.
- **R15 File access:** `read_file` and `write_file` stay inside the workspace, also with symbolic
  links. The skills folder is a second place, for reading only, also if it is inside the workspace.
  Relative paths always start in the workspace.

### MCP

- **R16 Tool names:** they start with the name of their server, so that two servers can have tools
  with the same name.
- **R17 Broken servers:** if a server isn't reachable at the start, stop with an error that names it.
  If a call fails later, the model sees the error. A server that doesn't answer within the time limit
  counts as not reachable at the start, and as a failed call later. Details:
  - A server that isn't reachable at the start ends the task with exit code 1 and the `total` line.
  - The servers start one after the other, sorted by name. The time limit for the start covers connecting and the
    list of tools.
  - A server without a tool in `allowed_tools` isn't started, and its token isn't needed.
  - A name in `allowed_tools` that its server doesn't have is an error in the settings, with exit code 2 and only
    an `error:` line. The agent knows this only after the start, so it first stops the servers that already run,
    without a message.
  - If a server ends during the task, its calls fail. The agent doesn't start it again.
  - The agent never repeats a call, because the first one may have run.
  - At the end of the task and after a signal, the agent stops each server with stdio, with all programs in its
    process group. It closes stdin, waits at most one second, and then uses `SIGKILL`. After a signal, it doesn't
    wait. The two cases that R12 doesn't cover aren't covered here either.
  - The agent throws away what a server with stdio writes to stderr. If the server doesn't start, the error has
    the server's name and what the agent knows itself, never text from stderr. For example:

```text
error: MCP server crm: the program ended before it was ready
error: MCP server crm: the program doesn't exist
error: MCP server crm: no answer after 120 seconds
```

### Skills

- **R18 Only what is needed:** the system prompt has the name, description and absolute path of each skill.
  The model reads `SKILL.md` with `read_file` when it needs it. There is no additional tool.
- **R19 Paths:** the model can also read the other files of a skill (`references/`, `scripts/`,
  `assets/`), because it knows the skill's folder.
- **R20 Header:** `name` and `description` are required. Descriptions in quotes or over several lines
  work. All other fields are ignored. The agent doesn't check other rules of the format, such as the length
  of a name.
- **R21 Invalid skills:** a missing field or a header that isn't valid YAML gives a warning on stderr that
  names the file. The agent runs without that skill. If the name differs from the folder's name, there is a
  warning too, but the skill works, because the model gets its path. Details:
  - Each folder directly inside the skills folder is a skill. Without a `SKILL.md`, it gives a warning. Files
    and hidden folders are ignored.
  - If `SKILL.md` is a link to a place outside of the skills folder, that is a warning too, because the model
    couldn't read it (R15).
  - The header must end within the first 64 KiB of the file, and it can't have YAML aliases, because they
    could fill the memory, or more than 64 levels of nesting. The path can't have control characters, such
    as a line break.
- **R22 No `read_file`, no skills:** a skills folder without this tool is an error in the settings.

### Size of answers

- **R23 Large answers:** an answer of the model server or of an MCP server has at most 16 MiB. The agent stops
  reading above that. Then the task fails without a retry, or the MCP call fails. An error of the model server has
  at most 64 KiB. For a larger one, the agent shows only the status and no part of the text, because a cut could
  leave a part of the key. Details:
  - For the model server, a response with status 2xx is an answer, and every other one is an error. For an MCP
    server, 16 MiB is the limit for both.
  - The status of a large error counts as in R1, so the agent can still repeat the request. Stopping at the limit
    isn't a timeout.
  - If an answer with status 2xx is an error (R4) or has the wrong format, the agent shows a text from it only up to
    64 KiB. If the whole answer is larger, it shows only the status.
  - After an answer that is too large, the agent stops an MCP server with stdio, because it can't find the start of
    the next answer without reading the rest. Later calls to this server fail. A server with HTTP still works.

## Lessons behind these rules

| Rule | What happened in Tarvik or in the benchmarks |
| --- | --- |
| R1 | Without retries, one temporary failure ended a task. Later, one timeout while connecting still did |
| R2 | Tarvik would have run tool calls with incomplete arguments |
| R8 | An empty list of allowed tools once meant "all tools" |
| R9 | One large file could fill the whole context of the model |
| R10 | 40 steps were enough for contracts and office work, but not for one database question |
| R12 | The time limit stopped only the shell. Its program ran on and held the output open, so the call never returned |
| R19 | Tarvik's `load_skill` returns the text without the skill's folder, so the model can't find the other files |
| R20 | Tarvik reads only the first line of a description. With `description: >`, only `>` is left |
| R21 | Tarvik lists a skill by the name in the file, but loads it by the name of the folder. If they differ, the model can't load it. Leanvik gives the model the path, so a different name is no problem |

## Lean by design

- One process per task, and no server that waits for work.
- Nothing runs between two steps: no polling, no timers, no user interface.
- Results are limited before they are stored, not after.
- Few dependencies. Each one needs a reason in the README.

## Left out on purpose

Long-term memory, summaries of long conversations, planning modules, subagents, a server, a user
interface, approval questions, other model APIs, downloading skills, and the experimental
`allowed-tools` field of skills.

**Security:** `exec` can run any command, and a skill is text that the model follows. Use only
skills that you trust, and run the agent only in a container or sandbox. The README must say this
at the top.

R13 and R15 prevent accidents, but they aren't a security boundary while `exec` is allowed. A command
can read and change files outside the workspace. On Linux, it may also read the agent's own
environment through `/proc`, with the API key and the tokens. Only the container or sandbox limits
what a command can reach. So give the agent only keys with few rights, and leave `exec` out of the
allowed tools if the task doesn't need it.

## Done means

1. All tests for the behavior above pass, and the usual checks of the language report nothing.
2. It completes all tasks of CUAD, WorkBench and BIRD under the same rules as the other agents:
   same prompts, model, limits and grading. "Completes" means that no task ends with an error of
   the agent. A task that reaches the maximum number of steps counts as not solved, not as such an
   error. We publish how often this happens.
3. The number of correct answers is in the range of Tarvik and OpenCode. If not, we explain why.
4. We publish CPU and memory in the same tables. We set no target. Tarvik is the comparison, not
   the opponent.

None of the three benchmarks uses skills, so for skills only the tests count.

## Process

The process is half of the story, so we record it.

1. A new repository, `pavelanni/leanvik`, and a new session that sees only this specification. One
   repository for all languages: `SPEC.md`, `tests/` for all versions, and one folder per language,
   starting with `rust/`.
2. One PR per step: loop and model, file tools, `exec`, MCP, skills, benchmark image.
3. Tests before code. The tests run the finished program from outside, against a mock model server
   and a mock MCP server.
4. For each step we keep: the prompt, what went wrong, what a person had to decide, the time and the
   tokens.
5. The first benchmark run is published as it is, also if it fails.

**Changed on 2026-12-30:** to have a first working version early in January 2027, the exercises, the
size limit for PRs and the rule about explaining the code are paused. MCP comes right after the first
version, and the work on Blood starts then too. See the
[change of plan](docs/rust-design.md#change-of-plan). The list below is the original idea, and we want
to come back to it.

**The person who reviews the code is learning Rust.** So the project is also a course:

- **Simple Rust first:** no macros of our own, no `unsafe`.
- **`async` with Tokio, but only as much as needed:** the official MCP SDK is built on it, so the
  whole program uses it. Use Tokio's runtime with one thread, and only the features that we need.
  The loop still does one step after the other.
- **Small PRs:** at most about 200 lines without tests. Each one explains the one or two ideas of
  Rust that are new in it, for example ownership, `Result` or traits.
- **The person writes a part of each step,** 5 to 20 lines where a decision matters. The AI agent
  prepares the place and the tests, and reviews the result.
- **Nothing is merged that the person can't explain.**
- **A second look:** `clippy`, and a review by someone with Rust experience before we publish.

**Rough size:** 1,100 to 1,600 lines of Rust without tests, about 100 of them for skills. This is an
estimate from before the first version. With MCP, it is about 2,600 lines. About 2,000 is guidance, not a limit:
clear code is more important than short code.

## Other languages

An idea for later: implement the same specification in Rust, Rattle (Anthropic) and Blood (Anomaly).
It tests the specification: where two versions behave differently, the text wasn't clear enough.

**To make this possible:**

- The rules name behavior, never a library or a language feature. Choices for one language, such as
  the MCP SDK for Rust, are marked.
- The tests don't use the program's code, so one set of tests works for all languages.

### Versions

- **Each language has its own tags and its own image:** `rust/v0.1.0` and `leanvik-rust:0.1.0`, or `blood/v0.1.0`
  and `leanvik-blood:0.1.0`. The program is called `leanvik` in all of them.
- **The first two numbers are the scope,** the same for all languages. 0.1 is everything here except MCP, and
  0.2 adds MCP. Two versions with the same scope pass the same tests.
- **The last number belongs to one language,** for fixes that don't change the scope.
- **The languages stay more or less in sync:** a new feature, such as MCP, gets its rules and tests once, and
  then comes to Rust and Blood at about the same time.
- **The specification has no version of its own.** Each tag has the text and the tests that it passed.

### State of the languages

**State on 2026-12-27, read in the two repositories, nothing built or run:**

| | Rust | Rattle | Blood |
| --- | --- | --- | --- |
| Status | Stable | Research preview, not maintained, takes no contributions | Early pre-alpha, v0.0.25, changes daily |
| Platforms | All we need | Linux on x86-64 only | macOS on Apple Silicon, Linux on x86-64 and arm64 |
| HTTP and TLS | Libraries | TCP, but we found no HTTP or TLS | Both, TLS not audited |
| JSON | Library | None found | Included |
| Start a program (`exec`) | Included | None found in `std` | Included |
| MCP | Official SDK | None | JSON-RPC package, no MCP found |
| Setup | Minutes | Compiler builds in 4 to 6 hours on 12 cores | An install script |

**Update from 2026-12-30, also only read:** since v0.0.27, Blood includes an MCP client for stdio and
Streamable HTTP, in `pkg/mcp`. In v0.0.25, there was only the server side, which the table missed.

- **Blood** could probably implement everything here, but the code may break with each release.
- **Rattle** can't yet, without writing HTTP, JSON and process handling first. A small part fits it
  better, for example a proof that file access stays inside the workspace (R15).
- Both have known holes: use them only for demos, never with real secrets.
- **Order:** Rust first, and the tests from outside with it. Then Blood. Then look at Rattle again.

## Open questions

1. **When?** Suggested: after the density test with office work.
