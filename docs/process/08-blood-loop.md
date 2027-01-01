# Blood PR 2: model, loop and file tools

This page covers one session: the second part of the Blood version. The agent now asks the model, runs its tool calls
and prints the answer, like [PR 2 in Rust](02-model-loop-files.md). It reads and writes files, and a signal stops it.
Commands, retries and skills come later.

## Prompt

```text
Read @SPEC.md, @docs/blood-design.md and @docs/dev/2026-12-31-blood-0.1-plan.md.
Tasks 0 and 1 are done and merged. Do task 2 the native way, with the
superpowers:executing-plans skill. Open the draft PR and run local review. After
fixing local review's findings, mark it ready and wait for CodeRabbit's review.
```

## What the program does differently from Rust

- **The main thread only waits for signals.** A task in a second thread does all the work, and also prints the answer,
  because printing can block. In Rust it is the other way round: the main thread works, and a second one waits.
- **One file has all functions that wait.** `make blood-lint` fails if another file calls one of them. So a new wait
  can't forget the signals.
- **After a signal, no more tools run.** If an answer has several tool calls, the program looks for a signal before each
  one.
- **`main` lists everything the program may touch:** network, files, processes, TLS. Blood refuses code that sets this
  up anywhere else.
- **Messages are kept as JSON text.** The program never has to build the whole conversation again, and the model's
  reasoning goes back exactly as it came.

## What went wrong

- **A new shared test found a bug in Rust.** If the server closed its connection while a file tool ran, the next request
  failed. The cause: Rust's file tools block the only thread, so the program didn't notice the closed connection. At
  first, the test failed only about once in 300 runs, and the AI agent took it for a weakness of the test. It was wrong.
  With better timing, the test failed every time. We fixed Rust in a PR of its own, with one line.
- **The plan contradicted itself.** It wanted cut-off answers only in PR 4, but listed tests for this PR that need them.
  So they are in this PR.
- **The compiler refused the code several times.** Most reasons were small, such as a wrong form of `catch`. One
  changed the structure: only `main` may set up TLS, HTTP and tasks. After that, two of the 65 new tests failed.
  One was a real mistake: the hint about line breaks was missing after a tab.

## How we checked it

- **First, 65 more shared tests failed,** because the program couldn't run a task yet. Now they pass on macOS, and in
  containers on Linux x86-64 and arm64.
- **The tests with signals ran 20 times** on macOS and on Linux x86-64, without a failure.
- **We broke the program on purpose in seven ways,** for example without hiding the key, or with links that leave the
  workspace. The tests caught all seven.
- **We tried unusual input by hand:** an answer with 50 MB, JSON with 100,000 levels, a path to a folder whose name
  isn't valid text, and signals while connecting and in the middle of the TLS handshake. Nothing crashed.
