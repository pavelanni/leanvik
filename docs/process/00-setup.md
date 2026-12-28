# PR 0: setup

This page covers the planning session, which wrote the [specification](../../SPEC.md) and the
[design](../rust-design.md), and the session for PR 0: toolchain, CI and the Go test setup.

## Prompt

**Planning session:** not recorded.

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

| Session | Time | Tokens |
| --- | --- | --- |
| Planning | Not recorded | Not recorded |
| PR 0 | Not recorded | Not recorded |
