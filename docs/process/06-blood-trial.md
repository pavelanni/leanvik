# Blood trial

This page covers one session: the plan, the work and the review of a trial with the language Blood. The question:
can Blood carry the first version of Leanvik, and MCP after it? The trial isn't a part of the agent. Its code is in
`blood/trial/`, and the first PR of the Blood version removes it.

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

Blood 0.0.28, in a container on Linux x86-64. "Yes" means that a test in `blood/trial/check/` ran and passed.

| # | Question | Answer | Tests |
| --- | --- | --- | --- |
| Q1 | Can it reach a model server without TLS at a private address? | Yes, with two settings. The default refuses both | `TestModel_PrivateAddress` |
| Q2 | Does HTTPS work with a private CA, and are bad certificates refused? | Yes, with both TLS layers | `TestModel_HTTPS`, `TestModel_BadCertificates` |
| Q3 | Can it tell a failed connection from a request that timed out? | Yes, the error has the phase | `TestModel_ConnectTimeout`, `TestModel_AnswerTimeout` |
| Q4 | Does JSON survive, with unknown fields and the model's reasoning? | Yes, even a number like `1e400` stays as it is | `TestModel_JSON` |
| Q5 | Does the whole process group stop? | Yes, in 50 of 50 repeated runs | `TestExec_TimeLimitStopsGroup`, `TestExec_BackgroundEnds` |
| Q6 | Does memory stay limited while a command prints without end? | Yes | `TestExec_LargeOutput` |
| Q7 | Can it react to `SIGTERM` while a command runs? | Yes, in less than 0.1 seconds | `TestExec_Sigterm` |
| Q8 | Can a command start without our secrets in its environment? | Yes. On Linux, it can still read them from `/proc`, as the specification says | `TestExec_NoSecrets` |
| Q9 | Does an MCP call work over stdio and HTTP? | Yes, over HTTP with a workaround, see below | `TestMCP_Stdio`, `TestMCP_HTTP` |

For Q10, the numbers. The Rust version is the whole agent, so this isn't a fair comparison:

| | Blood trial | Leanvik 0.1.0 in Rust |
| --- | --- | --- |
| Size of the program | 5.7 MB | 8.5 MB |
| Full build | 14 seconds | Not measured here |
| Build after a small change | 3.5 seconds | Not measured here |
| Peak memory, model over HTTP | 4.0 MB | 6.0 MB |
| Peak memory, model over HTTPS | 6.5 MB | 7.2 MB |

**With a real model,** over HTTPS with AWS-LC and a temporary key: the model read a file, wrote one and answered, in
3 requests and 6 seconds. The files were invented, only the messages were real.

## Limits that we know

- **TLS 1.3 only.** A server that has only TLS 1.2 gives a clear error. The person accepted this.
- **TLS isn't audited.** Blood has its own TLS, and a wrapper around AWS-LC. The library is widely used, but the wrapper
  is new. So the rule stays: no real secrets with Blood.
- **Only IPv4, and a new connection for each request,** with the simple HTTP client that we used.
- **`exec` looks for news every 50 milliseconds** while a command runs. We found no single call that waits for output,
  signals and the end of the program together. Nothing runs between two steps.
- **Not tested:** Linux on arm64, MCP over HTTPS, and large messages to an MCP server that stops reading. According to
  its documentation, Blood's client could block there.

## What went wrong

- **Blood's MCP client gave up on a server that it could use.** The official Go SDK offers only older versions of the
  protocol over HTTP, unless the server has no sessions. Blood's client knows these versions too, but in its automatic
  mode, it stops with an error. The trial then connects again and asks for an older version. A test against Blood's own
  server would probably not have shown this.
- **A test waited forever.** It expected a message from a helper that had already failed. The AI agent saw it only
  because the whole run hit a time limit.
- **One test failed once, on the Mac.** The first request to the private address timed out. It never happened again, and
  not on Linux. We don't know why.
- **A build in the finished image failed** with error 18, because Blood's cache came from an older layer of the image.
  With a new home folder, it works. Blood also needs `git` to download its own packages, and Clang to build.
- **The first memory numbers were wrong.** Linux had counted the program that started the test. Now we read the peak from
  `/proc`.

## What the person decided

- The code of the trial goes into the repository, so that readers can check the results.
- We test both TLS layers, and use AWS-LC for the real model.
- The MCP test server uses the official Go SDK, in its own Go module.

## How to repeat it

On Linux x86-64, with a copy of `mock_llm.py` from the
[benchmark repository](https://github.com/redhat-et/leanagents):

```bash
podman build -t leanvik-blood-trial blood/trial
podman run --rm --init -v ./mock_llm.py:/mock_llm.py:ro,Z leanvik-blood-trial -test.v
```
