# PR 4: retries, cut-off answers, reasoning and skills

This page covers one session: the plan, the code and the review for PR 4. A temporary failure of the model
server or an answer that is too long no longer ends a task, and the model can use skills.

## Prompt

The conversation continued from PR 3, with a summary of it instead of the full text:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved, with the change of plan.
Write the plan for PR 4 only. An answer stopped by a content filter should be an error.
If GitHub's CI is stuck, test on Linux with the leanvik-ci image on rhel01.
```

The AI agent wrote a plan with four tasks and 13 questions that the specification left open, each with a
suggested answer. The person accepted them and questioned one of the existing rules:

```text
If the Agent Skills guide suggests loading skills when the name is different from the folder's name --
why did we decide to be more strict and refuse them? [...] Maybe, we should relax Rule 21?
```

## What we learned before writing code

- **One time limit isn't enough.** The HTTP library can't tell "no connection" from "sent, but no answer" if
  both have the same limit. Only the first one is safe to repeat. So connecting has a shorter limit of its own.
- **Real skills are mostly valid.** Of more than 1,000 skill files on the person's computer, only one had a
  header that isn't valid YAML, and that was a test file. So the agent doesn't try to repair headers.

## What went wrong

- **The AI agent kept a rule that had lost its reason.** Tarvik loads a skill by its name, so a different
  folder name breaks it. Leanvik gives the model the path, so it works anyway. The person's question changed
  the rule: now there is only a warning.
- **A number in the plan was wrong.** The plan said that the YAML crate adds one crate. It adds 12, because
  the AI agent had counted without the feature that reads YAML. A step in the plan, "check that only one
  crate is new", found this. We took another crate that adds four.
- **The wording of a request lost line breaks.** All tests passed, but with a real model, one line of a long
  list was joined to the next one. If a text was cut at the end of a line, the model never added the missing
  line break, in 8 of 8 tries. A better wording fixed that, but doubled a line break that was already there.
  Now the agent chooses between two wordings. **No test with a mock server could have found this.**
- **A check that didn't run looked like a success.** The first run of the tests on Linux failed at once, but
  the command around it hid the error. The AI agent reported it as done, and noticed the mistake only when it
  read the output.

## What the person decided

The person accepted the 13 suggestions, and added two decisions: the relaxed rule R21, and that an answer
stopped by a content filter is an error. The most important ones:

- The agent retries for about 31 seconds, and prints a warning for each retry.
- If the server asks for a wait of more than 2 minutes, the task fails at once.
- A link in the skills folder can't lead to a place outside of it.

## Test with a real model

The agent ran in a container. For the last test, a small proxy between the agent and the model set a low
output limit:

| Task | Result |
| --- | --- |
| Check an invoice. The rules are in a second file of a skill | Correct. The model read both files |
| A calculation that needs no skill | Correct. The model read no skill |
| Write 400 numbers in words, cut off once | Complete, after the change of the wording |

**The model's reasoning counts for the output limit too.** With low limits, this model sometimes used all of
it for reasoning, and wrote no text. Then the agent stops with an error that says so.

We also broke the program on purpose in 13 ways, for example without the shorter limit for connecting. The
tests caught all of them.

## Review by a second AI agent

The second AI agent found one important problem and several small ones:

- **The model could change skills.** If the skills folder is inside the workspace, `write_file` could overwrite
  a skill, and later tasks would follow the changed instructions. That is the usual case with the default
  workspace. Our test had used two separate folders. Now the skills folder is always only for reading.
- **A few lines of YAML could fill the memory,** because each reference to an earlier part becomes a copy. Now
  the agent refuses such references, and it reads at most 64 KiB of each file for the header.
- **Some keys weren't hidden in errors,** for example one with a quote in it.
- **Some tests were too weak.** For example, no test noticed if the skills weren't sorted by name.

We left two small points as they are. A wrong certificate is retried like other failed connections, so its
error comes only after about 31 seconds, but a warning names the cause at once. And one test for `exec` from
PR 3 can fail if the computer is very busy.

## Review by CodeRabbit

CodeRabbit, an automatic reviewer on GitHub, found five small things, and we fixed four:

- **A skill could still crash the agent,** with thousands of lists inside each other. The second AI agent had
  tried this with brackets, where the YAML crate stops in time. With hyphens, it doesn't.
- **A broken error answer lost its status.** If the connection ended in the middle of a "wrong key" error, the
  agent tried again, although that can't help.
- **Two tests were too weak.** They could pass without checking anything.

We didn't change the fifth: a file in the workspace can be a hard link to a file of a skill, and `write_file`
would change both. The model can't create such a link with `write_file`, so somebody has to prepare it on
purpose.

## Review by another model

CodeRabbit had reached its limit, so the person asked GLM-5.3 for a review of all changes. It tried about 600
inputs against the program and found two problems that the reviews before it had missed:

- **Half an answer could look complete.** If the model sent nothing when it should continue a cut-off answer,
  the agent printed the first part as the result. This was an exception in the plan, but not in the
  specification, so the two disagreed. The person decided that it is an error. In our tries with a real model,
  this happened once in 80.
- **The API key could still appear in an error,** if the server wrote some of its characters in an escaped form.
  Now the agent compares one character after the other, instead of searching for fixed forms.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| PR 4, with the plan and the review by the second AI agent | 31 minutes | 365,545 | 8,563,484 | 111,339 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted
as in [PR 0](00-setup.md#time-and-tokens), until the review by the second AI agent. The later reviews and
their fixes aren't included. The tokens of the
model that the agent used in the test aren't included.
