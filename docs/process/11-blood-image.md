# Blood PR 5: container image and comparison

This page covers one session: the last part of version 0.1 in Blood. It adds the container image and the instructions,
like [PR 5 in Rust](05-image.md). At the end, we compare both versions.

## Prompt

```text
Read @SPEC.md, @docs/blood-design.md and @docs/dev/2026-12-31-blood-0.1-plan.md.
Tasks 0 to 4 are done and merged. Do task 5 the native way, with the
superpowers:executing-plans skill. Open the draft PR and run local review with Amazon Ergo
After fixing local review's findings, review it again with zai/glm-5.3. When all findings
are fixed, mark it ready and merge. You can add a comment for CodeRabbit to skip the review.
```

The prompt also said in which file the temporary key for the model was.

## The image

The final stage is the same as in Rust: a small Red Hat image, `catatonit` as the init process, and a normal user. The
tests for the image know only its name, so they worked for Blood at once. We added Blood's build tools to the list of
programs that must not be in it.

## What went wrong

- **A shared test was wrong, and only Blood showed it.** To check that no output is lost, the test pauses the agent, and
  a program in the background of the command continues it. But the pause doesn't reach all threads of a program at the
  same time. Both versions have a thread that only waits for signals. In Rust, the main thread does the work, and in
  Blood another one does. Sometimes, this one still saw the end of the command and stopped the program in the background.
  Then nobody continued the agent. Under load, this happened in 17 of 96 cases in Blood, and never in Rust. A review of
  [PR 3](09-blood-exec.md) had already found a part of this problem, but our fix then wasn't enough. Now the test itself
  continues the agent, and 0 of 96 cases failed in both versions.
- **A change in CI would have lost a check.** The plan replaced one command in CI with another one. Only the old one also
  ran our check for functions that wait.
- **The first measurements were wrong.** One script ran twice at the same time, and the test certificate for the memory
  measurement was invalid. We repeated both.

## The example with a real model

We ran the [example](../../README.md#try-it) ten times with the image, a real model over HTTPS and a temporary key, at most
four runs at the same time. **All ten runs found the four problems and nothing else,** in 6 to 15 seconds. In Rust, it
was 13 of 13 runs, in 5 to 9 seconds. Most of this time is the model's, and we didn't run both on the same day. So this
says nothing about the speed of the agents.

## Comparison with Rust

**This comparison isn't fair:**

- **For Blood:** the tests, the specification and a finished version in Rust already existed, and so did a trial.
- **For Rust:** the AI model has seen much more Rust than Blood.
- **One run per language** is an example, not a measurement.

Also, the PRs don't match exactly:

- The sessions for Rust include the plan for each PR. For Blood, one plan for all PRs came before, and isn't counted.
- PR 1 in Blood also has a part of PR 0 in Rust, which took 11 minutes and 41,240 output tokens.
- Cut-off answers and reasoning are in PR 4 in Rust, and in PR 2 in Blood.

### The work

| PR | Rust: refused builds | Blood: refused builds | Rust: time | Blood: time | Rust: output tokens | Blood: output tokens |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | 2 of 16 | 3 of 14 | 15 minutes | 13 minutes | 70,204 | 47,152 |
| 2 | 1 of 14 | 6 of 19 | 22 minutes | 32 minutes | 99,393 | 87,786 |
| 3 | 0 of 23 | 2 of 11 | 24 minutes | 19 minutes | 87,105 | 32,027 |
| 4 | 1 of 26 | 8 of 21 | 31 minutes | 16 minutes | 111,339 | 61,648 |
| 5 | 0 of 8 | 0 of 3 | 28 minutes | 25 minutes | 77,459 | 44,239 |

- **Refused builds** are commands that build, check or test, where the compiler refused the code. The numbers are
  approximate, see the [design](../blood-design.md#comparison-with-rust). PR 2 in Blood includes a bug fix in Rust.
- **Not in the table:** the [trial](06-blood-trial.md) took 48 minutes, and the compiler refused 7 of 17 builds. In the
  experiments before the plan, it refused 14 of 22. So a part of the learning happened earlier.
- **The compiler refused Blood code much more often:** 19 of 65 builds in PRs 1 to 4, and 4 of 79 in Rust.
- **Blood wasn't faster to write.** PRs 1 to 4 took 80 minutes, and 92 in Rust. But with the trial, it is 128 minutes for
  Blood, and with PR 0, 103 for Rust. And Blood started with finished decisions and tests.

### The programs

Measured on a server with RHEL 10 on x86-64. We built both images from this branch, so the Rust one is newer than
`rust/v0.1.0`:

| | Rust | Blood |
| --- | --- | --- |
| Lines of code, without tests, comments and empty lines | 1,472 | 1,516 |
| Size of the program | 8.5 MB | 5.2 MB |
| Size of the image, as the sum of its layers | 110.7 MB | 107.4 MB |
| Peak memory, model over HTTP | 6.1 MiB | 6.4 MiB |
| Peak memory, model over HTTPS | 7.3 MiB | 8.9 MiB |
| Build of the image without cache | 118 seconds | 177 seconds |
| Build of the image after a change in the code | 62 seconds | 43 seconds |

- **Peak memory** is the median of ten runs with a mock model server: one `read_file`, one `exec` and an answer. It is the
  peak of the agent alone, as Linux reports it in `/proc`.
- **The build times** depend on the network, because both builds download packages. We measured each one once. The build
  for Blood also runs the unit tests and `blood lint`. The one for Rust doesn't.
- **The image is mostly the base image,** so the language makes almost no difference there.

### What we learned about the specification

The goal of a second language was to find places where the text or the tests weren't clear enough. It found these:

- **A bug in Rust:** if the model server closed the connection while a file tool ran, the next request failed. A new test
  for Blood showed it, see [PR 2](08-blood-loop.md).
- **A missing rule:** does the agent try again after it refused a certificate? A review of the Rust version had asked this
  too, and for Blood we had to decide it. Now R1 says no, and we changed Rust.
- **A test that fitted only a program that works in its main thread,** see above.

The [known differences](../blood-design.md#known-differences) are what is left.

## Two reviews by other AI models

Ergo reviewed the PR first. Then GLM-5.3 reviewed it again, with the fixes. Neither found a problem in the image, in CI
or in the changed test. Both repeated that test under load, without a failure.

| Model | Finding | Result |
| --- | --- | --- |
| Ergo | This page said that Rust has one thread. It has two, and the difference is which one does the work | Fixed |
| Ergo | The comparison left out the time of the trial, and didn't say that the PRs don't match exactly | Fixed |
| Ergo | The sizes for Rust seemed to come from the older, published image | Wrong, but now the page says what we measured |
| GLM-5.3 | The list of build tools that must not be in the image had no `lld` | Added |

Without the second finding, this page would have said that the work in Blood didn't take longer than in Rust.

## What the person decided

- To fix the shared test in this PR. The AI agent had to ask, because we never change a shared test only so that Blood
  passes it.
- To have two local reviews, with different models, and no review by CodeRabbit.
- To merge when all findings are fixed, without asking again.
- To publish the image on quay.io and to create the tag `blood/v0.1.0`, after the merge.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Blood PR 5 | 25 minutes | 196,598 | 5,955,763 | 44,239 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the two reviewers and of the
model in the example aren't included.
