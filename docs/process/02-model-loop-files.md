# PR 2: model, loop and file tools

This page covers one session: the plan, the code and the review for PR 2. The agent can now work on a real
task: it asks a model, reads and writes files, and prints the answer.

## Prompt

The conversation continued from PR 1, with a summary of it instead of the full text:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved, with the change of plan.
Write the plan for PR 2 only.
If GitHub's CI is stuck, test on Linux with the leanvik-ci image on rhel01.
```

`leanvik-ci` is a container image with the same tools as CI, and `rhel01` is a Linux machine of the person.
The AI agent wrote a plan with four tasks and 13 questions that the specification left open, each with a
suggested answer. The person answered (`[...]` marks what we left out):

```text
All your answers to the 13 questions look good to me. Please go ahead with the plan -- natively, as you
suggested. For the model parameters you can source [...]
```

## What went wrong

- **The AI agent's own tests had mistakes too.** One crashed instead of failing when no request came.
  Another asked the agent to always repeat wrong arguments to the model, which would cost tokens for
  nothing: usually, they are still in the history.
- **`serde` accepts a list where we expect an object.** `["x", "abc"]` would have worked as the arguments of
  `write_file`. A test for this was in the plan, because PR 1 had found the same with the settings.
- **GitHub's CI didn't start.** The jobs waited for hours. So we ran the same commands on macOS, and in a
  Linux container.

- **The API key could still reach stderr.** The agent removed it from the error answers of the model server,
  but not from an answer with status 200 that has the wrong form. The second AI agent found this.
- **Small deviations of a server ended the task.** The second AI agent also sent a tool call without an ID,
  arguments as an object instead of text, and `null` as the number of tokens. The agent stopped each time.
  Now it fills in what is missing.

## What we learned before writing code

The AI agent tried the risky parts in a small prototype while it wrote the plan:

- The normal error text of `reqwest` has the address of the server in it, but not the cause. "Connection
  refused" is only in the chain of causes behind it.
- `localhost:8000/v1` is a valid URL, with the scheme `localhost`. So we have to check the scheme.
- vLLM replaces broken tool arguments in the history with `{}`, because an error there would end the
  conversation. Our agent does the same before it sends them, for servers that don't.

## What the person decided

The person accepted all 13 suggestions. The most important ones:

- Broken arguments of a tool call become `{}` in the history, and the model sees what was wrong.
- The largest tool result must be at least 256 bytes, so that the markers fit.
- `read_file` shows files that aren't valid UTF-8, with `�` for the wrong parts.
- The agent doesn't follow redirects from the model server.

They also provided a model server for a test with a real model.

## Test with a real model

| Task | Result |
| --- | --- |
| Read the notes of a meeting, write the action items to a file | Correct, 3 steps |
| Find a value on line 2,999 of a file that needs several pages | Correct, 3 steps. The model asked for the right page |
| Show a file outside the workspace | Refused by the tool, and the model said so |
| A wrong API key | Exit code 1 with the server's message |

We also broke the program on purpose in 12 ways, for example without the check for the workspace. The
tests caught all of them.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| PR 2, with the plan and the review by the second AI agent | 22 minutes | 288,092 | 4,078,889 | 99,393 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted
as in [PR 0](00-setup.md#time-and-tokens), until just before this section was written. The tokens of the
model that the agent used in the test aren't included.
