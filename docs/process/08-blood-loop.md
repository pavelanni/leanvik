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
- **One file has all functions that wait.** `make blood-lint` fails if another file calls one of the usual functions
  for waiting. So a new wait can't easily forget the signals.
- **The last lines appear even if the task can't stop,** for example while the system looks up a name. Then the program
  ends one second after the signal. In Rust, a name lookup doesn't delay the end, but blocked output ends without
  these lines.
- **After a signal, no more tools run.** If an answer has several tool calls, the program looks for a signal before each
  one.
- **`main` lists everything the program may touch:** network, files, processes, TLS. Every other function can only use
  what `main` gave it, and its signature says what that is.
- **Each message is kept as JSON text.** So the model's reasoning goes back exactly as it came.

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

## Review by a second AI model

The review found nine problems. We fixed seven, and wrote one down as a known difference.

- **The API key could appear in an error in two parts.** If an answer had the wrong format, the program printed all of
  it. A server could return the key in two fields, and then the program didn't recognize it. Now it shows only the one
  wrong value.
- **`write_file` followed a link without a target** and created that target. Rust refuses this. The new case is now in
  the shared tests.
- **A signal during a slow name lookup** ended the program without any message. Blood can't stop a name lookup, so now
  the main thread prints the last lines itself.
- **A key with a space inside was refused,** although Rust accepts it. This is a shared test now too.
- **The error for a refused certificate was hard to read.** A shared test for this already existed, but the plan had it
  only for a later PR. It runs from now on.
- **The check for functions that wait missed several of them,** and two sentences on this page promised too much.
- **Links to names that aren't valid UTF-8 don't work,** also inside the workspace. This is safe, so it is only in the
  list of [known differences](../blood-design.md#known-differences).
- **We rejected one finding:** if the whole answer was printed in spite of a signal, the exit code is 0. The task is
  done then, and Rust does the same.

The review of the bug fix in Rust had three findings. It showed that our comment explained the fix wrongly, and that the
test needed more time. We corrected both. The third one, about file systems, also applies to an older test, so we left it.

While that review ran its own tests, several of ours failed on the same Mac: a test of the reviewer had used up all
network ports. The AI agent had already pushed the fix by then, because its command didn't stop after the failure. The
same commit then passed on Linux, in CI, and again on the Mac, and only after that it was merged.

## What the person decided

- To fix the bug in Rust first, in a PR of its own, and to merge it when its checks and reviews are clean.
- To fix the findings of the review, mark the PR ready and wait for CodeRabbit, without asking in between.
- To merge without a review by CodeRabbit, because it had reached its limit. So only one AI model reviewed this PR.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Blood PR 2, with the bug fix in Rust | 32 minutes | 399,577 | 14,635,960 | 87,786 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the second AI model aren't
included.
