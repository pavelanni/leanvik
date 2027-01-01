# Blood PR 3: `exec`

This page covers one session: the third part of the Blood version. The model can now run shell commands, like in
[PR 3 in Rust](03-exec.md). No command can block the agent or fill its memory, and the API key
isn't in the environment of the commands.

## Prompt

```text
Read @SPEC.md, @docs/blood-design.md and @docs/dev/2026-12-31-blood-0.1-plan.md.
Tasks 0 to 2 are done and merged. Do task 3 the native way, with the
superpowers:executing-plans skill. Open the draft PR and run local review with Amazon Ergo
After fixing local review's findings, review it again with zai/glm-5.3. When all findings
are fixed, mark it ready and merge. You can even add a comment for CodeRabbit to skip the
review.
```

## What the program does differently from Rust

- **It waits in short slices.** Rust waits for the output, the end of the command and the time limit at the same time.
  The Blood version waits at most 50 milliseconds for output, then looks for the other two and for a signal. It does
  this only while a command runs.
- **`defer` stops the programs.** In Rust, a value stops the process group when it is dropped. Blood has `defer`, which
  runs a function at the end of another one, also after an error or a signal.
- **The main thread prepares the environment.** A task in Blood can't read environment variables. So the list for the
  commands, without the API key, is ready before the task starts.
- **One permission for C code.** Blood can stop a process group, but then it also closes the output. So `package.blood`
  now allows calls to C, and the program uses this only for `kill`.

## What went wrong

- **Little, in the code.** The compiler refused it twice, for a missing permission in a signature and for a `catch` with
  a missing case. After that, all shared tests passed at the first run. The trial and the Rust version had already
  solved the hard parts.
- **Our new test for SIGINT depended on how it was started.** It passed alone and failed in a script. The cause is a
  real difference: a background job ignores SIGINT, and in Blood the commands inherit that. We removed the case and
  added the [difference](../blood-design.md#known-differences) to the list.
- **That failure first hid three others.** We broke the program on purpose, and a test failed every time, but it was
  always this one. Without it, three of the ten breaks weren't noticed.

## How we checked it

- **First, 11 shared tests for commands failed.** Now they pass on macOS, and in containers on Linux.
- **The tests of R12, about stuck commands and signals, ran 50 times** on Linux x86-64, without a failure.
- **We broke the program on purpose in ten ways.** The tests caught seven. For an eighth one, the output that is still
  in the pipe when a command ends, we extended a shared test, and now it is caught. The other two are second safety
  nets, so without them everything still works: repeating the signal, and resetting SIGPIPE.
- **We ran 20 unusual commands by hand,** with both versions: 200 commands in one answer, 300 MB of output, a command
  that stops itself or kills its group, and signals at different moments. The results were the same, except for the
  differences above. Both versions were about equally fast.
