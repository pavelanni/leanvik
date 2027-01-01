# Blood trial

This page covers one session: the plan, the work and the review of a trial with the language Blood. The question:
can Blood carry the first version of Leanvik, and MCP after it? The trial isn't a part of the agent. Its code was in
`blood/trial/`. The first PR of the Blood version removed it, but it is still in the
[history](https://github.com/pavelanni/leanvik/tree/118504c/blood/trial).

**The answer: yes.** We suggest to start with version 0.1 in Blood.

## Prompt

The host name and the folders are left out:

```text
Read @SPEC.md and @docs/rust-design.md. The first Rust version is released as rust/v0.1.0.
Write the plan for the Blood trial only. Pin one Blood release, v0.0.28 or later, and install
exactly that one. My first experiments and the Blood skill are in [a folder].
Use the mock model server in [the benchmark repository], with HTTP and HTTPS.
Never use real secrets with Blood. For a short test with a real model at the end, ask me for a
temporary key, which I revoke afterwards. Test on Linux with [a server].
Before a pull request is marked ready, review the branch with the local-review skill.
```

The AI agent wrote a plan with five tasks and five suggestions. The person agreed to all of them, and chose the
"native" way again: one AI agent writes everything, and a second one reviews the result.

## Results

Blood 0.0.28, in a container on Linux x86-64. "Yes" means that a test in `blood/trial/check/` ran and passed. We
measured the times, the sizes and the memory by hand.

| # | Question | Answer | Tests |
| --- | --- | --- | --- |
| Q1 | Can it reach a model server without TLS at a private address? | Yes, with two settings. The default refuses both | `TestModel_PrivateAddress`, `TestModel_DefaultSettings` |
| Q2 | Does HTTPS work with a private CA, and are bad certificates refused? | Yes, with both TLS layers | `TestModel_HTTPS`, `TestModel_BadCertificates` |
| Q3 | Can it tell a failed connection from a request that timed out? | Yes, the error has the phase | `TestModel_ConnectTimeout`, `TestModel_AnswerTimeout` |
| Q4 | Does JSON survive, with unknown fields and the model's reasoning? | Yes, even a number like `1e400` stays as it is | `TestModel_JSON` |
| Q5 | Does the whole process group stop? | Yes. We ran these tests 50 times, without a failure | `TestExec_TimeLimitStopsGroup`, `TestExec_BackgroundEnds` |
| Q6 | Does memory stay limited while a command prints without end? | Yes | `TestExec_LargeOutput` |
| Q7 | Can it react to `SIGINT` and `SIGTERM` while a command or an MCP call over stdio runs? | Yes. It took less than 0.1 seconds, and the tests allow 1 second | `TestExec_Signals`, `TestMCP_Signals` |
| Q8 | Can a command start without our secrets in its environment? | Yes. On Linux, it can still read them from `/proc`, as the specification says | `TestExec_NoSecrets` |
| Q9 | Does an MCP call work over stdio and HTTP? | Yes, over HTTP with a workaround, see below | `TestMCP_Stdio`, `TestMCP_HTTP` |

For Q10, the numbers, measured by hand. The Rust version is the whole agent, so this isn't a fair comparison:

| | Blood trial | Leanvik 0.1.0 in Rust |
| --- | --- | --- |
| Size of the program | 5.7 MB | 8.5 MB |
| Full build | 14 seconds | Not measured here |
| Build after a small change | 3.5 seconds | Not measured here |
| Peak memory, model over HTTP | 4.0 MB | 6.0 MB |
| Peak memory, model over HTTPS | 6.5 MB | 7.2 MB |

**With a real model,** over HTTPS with AWS-LC and a temporary key: the model asked to read a file and to write one, and
then answered, in 3 requests and 6 seconds. The trial has no real tools: it answered each call with `ok`, and touched no
files.

## Limits that we know

- **TLS 1.3 only.** A server that has only TLS 1.2 gives a clear error. The person accepted this.
- **TLS isn't audited.** Blood has its own TLS, and a wrapper around AWS-LC. The library is widely used, but the wrapper
  is new. So the rule stays: no real secrets with Blood.
- **Only IPv4, and a new connection for each request,** with the simple HTTP client that we used.
- **`exec` looks for news every 50 milliseconds** while a command runs. We found no single call that waits for output,
  signals and the end of the program together. Nothing runs between two steps.
- **`exec` needs an extra permission.** To stop a group and still read its last output, we call `kill` directly. Blood
  counts this as access to C code, so the package has to ask for it.
- **A signal while we connect to an MCP server** over stdio is noticed only after that, at most 3 seconds later.
- **Not tested:** Linux on arm64, MCP over HTTPS, and large messages to an MCP server that stops reading. According to
  its documentation, Blood's client could block there.

## What went wrong

- **Blood's MCP client gave up on a server that it could use.** The official Go SDK offers only older versions of the
  protocol over HTTP, unless the server has no sessions. Blood's client knows these versions too, but in its automatic
  mode, it stops with an error. The trial then connects again and asks for an older version. A test against Blood's own
  server would probably not have shown this. We [reported it](https://github.com/anomalyco/blood/issues/13982).
- **A test waited forever.** It expected a message from a helper that had already failed. The AI agent saw it only
  because the whole run hit a time limit.
- **One test failed once, on the Mac.** The first request to the private address timed out. It never happened again, and
  not on Linux. We don't know why.
- **A build in the finished image failed** with error 18, because Blood's cache came from an older layer of the image.
  With a new home folder, it works. Blood also needs `git` to download its own packages, and Clang to build.
- **The first memory numbers were wrong.** Linux had counted the program that started the measurement. For the table, we
  read the peak from `/proc` instead.

## Review

A second AI model reviewed the code before the PR was marked ready. It found six problems, and we fixed all of them:

- **Programs that an MCP server had started survived a `SIGTERM`.** Now a signal stops the whole group, as for commands.
- **An error could show the key,** if the server repeated it with JSON escapes, such as `\u002d` for `-`. The Rust version
  handles this already, but the AI agent forgot to bring it over.
- **`exec` lost output** that a program with its own session wrote just after the end of the shell.
- **Three gaps in tests and text:** no test for the MCP token in the environment of commands, weak tests for signals, and
  numbers on this page that no test had proved.

One fix had a dangerous mistake. Blood's `pid()` returns 0 after the end of a program, and `kill` with 0 stops the
caller's own group. The test run stopped itself and the shell around it. Now the number is read at the start.

After the fixes, we broke the program on purpose in four ways, and the new tests caught all of them.

CodeRabbit then found seven minor points, and we fixed six. The most useful ones: the wait for late output ignored
signals, a failed call left its session open on the MCP server, and this page said that the real model had read and
written files, although it had only asked for it. The seventh can't happen: the program refuses a key with a tab before
it sends anything.

## What the person decided

- The code of the trial goes into the repository, so that readers can check the results.
- We test both TLS layers, and use AWS-LC for the real model.
- The MCP test server uses the official Go SDK, in its own Go module.

## How to repeat it

On Linux x86-64, at the commit `118504c`, with a copy of `mock_llm.py` from the
[benchmark repository](https://github.com/redhat-et/leanagents):

```bash
podman build -t leanvik-blood-trial blood/trial
podman run --rm --init -v ./mock_llm.py:/mock_llm.py:ro,Z leanvik-blood-trial -test.v
```

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Blood trial, with the plan and the fixes after the review | 48 minutes | 477,292 | 17,834,771 | 111,418 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens), until just before this section was written. The tokens of the second AI model and of
the model in the test aren't included.
