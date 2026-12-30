# PR 3: `exec`

This page covers one session: the plan, the code and the review for PR 3. The model can now run shell
commands, and no command can block the agent or fill its memory.

## Prompt

The conversation continued from PR 2, with a summary of it instead of the full text:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved, with the change of plan.
Write the plan for PR 3 only.
If GitHub's CI is stuck, test on Linux with the leanvik-ci image on rhel01.
```

The AI agent wrote a plan with four tasks and 10 questions that the specification left open, each with a
suggested answer. The person answered:

```text
yes, go ahead the native way
```

"Native" means that one AI agent writes everything, and a second one reviews the result.

## What we learned before writing code

The AI agent tried the risky part, stopping programs, in a small prototype on macOS and Linux:

- **GNU `timeout` escapes on Linux.** It starts its own process group, so `timeout 600 program` runs on after
  our time limit. On macOS, the same command is stopped. We documented this gap, because finding such
  programs would need code only for Linux.
- **A program outside the group can keep the output open.** Then the output never ends, although the command
  did. So `exec` waits at most one more second.
- **One value can cover all cases.** A small guard stops the process group when Rust drops it. That happens
  at the end of the command, at the time limit, and when a signal stops the agent.

## What went wrong

- **A failing test left an endless program behind.** The test for programs that ignore signals used an
  endless loop. When it failed, as planned, before the code existed, nobody stopped the loop. Now it is a
  program that ends by itself.
- **One line had no test.** After a command ends, the agent reads what is still in the pipe. We removed this
  line on purpose, and no test failed. The AI agent tried twice to force this moment from outside, and gave
  up. The second AI agent found a way: the command pauses the agent, prints, and ends before the agent
  continues.
- **The new signal handling made one case worse.** If nobody read the agent's output, it ignored `SIGINT` and
  `SIGTERM`, because its only thread was waiting. Before this PR, these signals ended it at once. The second AI
  agent found this too. Now a second thread waits for signals.
- **On macOS, one signal to a group isn't enough.** After the review, one of 60 repeated tests failed: a
  program of the command had survived. We measured it: the signal can miss a program that is just being
  started, in up to 8% of our tries. On Linux, that never happened. Now the agent repeats the signal until the
  group is gone. Without repeating a test that had always passed, we wouldn't have seen this.
- **The agent waited for a name server after a signal.** With an unreachable one, it ended only after 9
  seconds in our test. Container tools often lose patience after 10. Now it ends at once.

## What the person decided

The person accepted all 10 suggestions. The most important ones:

- The model gets the start of a large output, not the end.
- A command that reaches the time limit isn't a failed call. The model gets the output until then.
- `exec` uses `SIGKILL` at once, so programs can't clean up.
- The gap with `timeout` is documented, not closed.

## Test with a real model

The agent ran in a container, because `exec` was allowed:

| Task | Result |
| --- | --- |
| Count the lines of some files | Correct, 3 steps |
| Repair a script with a syntax error, run it and report the total | Correct, 6 steps |
| Run `sleep 60` with a time limit of 5 seconds | Stopped after 5 seconds, and the model said so |

We also broke the program on purpose in 10 ways, for example without the process group. The tests caught 9
of them, and the last one after the review, see above. The wait for the name server has no test, because it
needs a special network. We checked it by hand in a container.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| PR 3, with the plan and the review by the second AI agent | 24 minutes | 282,654 | 6,002,076 | 87,105 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted
as in [PR 0](00-setup.md#time-and-tokens), until just before this section was written. The tokens of the
model that the agent used in the test aren't included.
