# Blood PR 1: command line and settings

This page covers one session: the first part of the Blood version. The program reads and checks its arguments
and its settings file, like [PR 1 in Rust](01-settings.md). It can't run tasks yet.

## Prompt

A new session. The plan for all five PRs already existed, and the person had decided its open questions:

```text
Read @SPEC.md, @docs/blood-design.md and @docs/dev/2026-12-31-blood-0.1-plan.md.
Task 0 is done and merged. Do task 1 the native way, with the
superpowers:executing-plans skill. Stop after the draft PR and its local review,
and show me the findings.
```

Task 0 was a small PR with bugs in the Rust version. The plan itself isn't published, but the
[design](../blood-design.md) has its main points.

## What the program does differently from Rust

- **It reads the settings file twice if it has to name a line.** In Blood's TOML package, the values don't know
  their line. A second function of the package keeps every position, so the program uses it to find the line of a
  key. This also works for dotted keys and tables in one line.
- **Errors can name more lines.** Most errors about a wrong value have the line of the key. In Rust, only errors
  from the TOML library have one.
- **Secrets stay out of errors in another way.** In Rust, we remove the value from the message of the library. In
  Blood, we write the messages ourselves, and the parser's messages are fixed texts.

## What went wrong

- **The compiler refused the first version of the code.** A variable with the name `config` hid all functions that
  start with `config.`, and two arguments needed the word `mut`. Some functions also had to be public for their
  tests. The messages were clear, and the program passed all tests soon after.
- **Our numbers for Rust were too high.** The first count said that Rust's compiler had refused the code 4 times in
  PR 1 and 3 times in PR 4. Two of these in each PR were other errors, for example from our own agent. The script is
  now in the repository, and the [table](../blood-design.md#comparison-with-rust) has 2 and 1. After the review, the
  number of builds went down too, because the script had counted text that only mentions a build. All these numbers
  are approximate.
- **The linter found code that we didn't need yet.** We had already written the function for warnings, but nothing
  uses it before the PR with retries and skills. We removed it.

## How we checked it

- **First, all 15 shared tests of the agent in this step failed** with a program that does nothing. Then we wrote
  the code.
- **On macOS and on Linux x86-64,** the shared tests and 11 tests inside the Blood code pass. On Linux, they run in a
  container.
- **We broke the program on purpose in six ways,** for example with a value in an error or without the check of the
  workspace. The tests caught all six.
- **Four shared tests of the command line and the settings have to wait for the next PR,** because they need an
  answer from the model.

## Review by a second AI model

The review found six problems. It also tried 2,700 broken inputs, without a crash or a secret in an error.

- **The program accepted a key with characters outside ASCII,** such as `é`. Rust refuses it. The AI agent had assumed,
  without trying it, that Rust accepts it too.
- **Very large numbers of steps and retries were accepted,** and Rust refuses them. Both cases are now in the shared
  tests.
- **The script that counts builds had two weak points.** It counted text, and it can't see every error. We fixed the
  first one, and the design now names the second one.
- **We rejected two findings about the script.** One fix would have missed real errors, and the other problem can't
  happen with our commits.

CodeRabbit then found two small mistakes in our fix of the script: it read a `#` in quotes as a comment, and it lost
commands between two quoted parts. We fixed both, and corrected the table again. It found nothing in the Blood code.

## What the person decided

- To fix the findings as the AI agent suggested, and to leave the two rejected ones.
- The decisions of the plan apply too: the trial leaves the repository, and one AI agent writes everything before a
  second one reviews it.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Blood PR 1, with the fixes after the review | 13 minutes | 226,498 | 6,831,524 | 47,152 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the second AI model aren't
included.
