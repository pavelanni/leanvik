# PR 0: setup

This page covers two planning sessions and the session for PR 0: toolchain, CI and the Go test setup.
The first planning session reviewed the draft of the [specification](../../SPEC.md) and extended it.
The second one wrote the [design](../rust-design.md).

## Prompt

These are the prompts that started each session. `[...]` marks personal details that we left out.

**Specification:**

```text
please review the spec in @SPEC.md . First question: if in the future we are going to develop on
this spec in other languages, should we create several subdirectories in this project? I.e., if we
start with Rust, should we create ./rust here and develop there?
```

**Design:**

```text
please read this project's docs: @README.md and @SPEC.md. Don't read the Hindsight memory just yet
because we want to start clean. The first step will be to develop the Rust version of Leanvik. Let's
plan it step by step. Remember that we have to show all steps to our future readers. [...]
```

**PR 0:** a new session, with the specification and the design as its only documents about the project:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved.
Write the plan for PR 0 only.
```

The AI agent wrote a plan with four tasks. After reading it, the person answered:

```text
yes, go ahead with native and continue with pushing the branch and opening a draft PR
```

"Native" means that the same session does all tasks, and a second AI agent reviews the whole branch
at the end. The other choice was a new agent and a review for each task.

## What went wrong

- **A broken program passed the tests.** While planning, the AI agent tried the setup with a small
  prototype. It changed the exit code and rebuilt the program, but Go still reported `ok (cached)`.
  Go's test cache doesn't notice changes to files outside the Go module. The tests now always run with
  `-count=1`.
- **The version number doesn't show which Rust is used.** The design warns that Rust from Homebrew
  ignores `rust-toolchain.toml`. On the machine that we used, both had version 1.101.0, so
  `cargo --version` alone couldn't show a mistake. `which cargo` can.

- **The test setup missed a leftover process.** If the agent ended with exit code 0 and left a process
  running, the test failed, as it should. With any other exit code it passed, because Go's `exec.Cmd`
  reports only the exit code then. The review by the second AI agent found this. It matters for R12,
  where the agent has to stop its processes and end with exit code 1.

## What the person decided

- To approve the design, including the parts that are marked as proposed there.
- To approve the plan for PR 0, with a `Makefile` that wasn't in the design.
- To let one session do all tasks, instead of a new agent for each task.

The person wrote no code in this PR, as planned.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Specification | 10 minutes | 128,626 | 1,383,880 | 17,832 |
| Design | 18 minutes | 82,555 | 1,433,418 | 16,425 |
| PR 0, with the review by the second AI agent | 11 minutes | 178,500 | 2,863,295 | 41,240 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6.

- **Working time** leaves out pauses of more than 5 minutes, for example while the person was reading or
  CI was waiting for a runner.
- **Cached input** is the earlier conversation, which the model reads again with each request.
- **PR 0** counts until CI passed on both systems. Later changes after review comments aren't included.
- **Not recorded:** the work on the first draft of the specification, before these sessions.
