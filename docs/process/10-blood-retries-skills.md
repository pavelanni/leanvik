# Blood PR 4: retries and skills

This page covers one session: the fourth part of the Blood version. A temporary failure of the model server no longer
ends a task, and the model can use skills, like in [PR 4 in Rust](04-retries-skills.md). Cut-off answers and reasoning
were already part of [PR 2](08-blood-loop.md).

Now the Blood version has everything of version 0.1 except the container image. It passes all shared tests, so the list
of finished tests is gone.

## Prompt

```text
Read @SPEC.md, @docs/blood-design.md and @docs/dev/2026-12-31-blood-0.1-plan.md.
Tasks 0 to 3 are done and merged. Do task 4 the native way, with the
superpowers:executing-plans skill. Open the draft PR and run local review with Amazon Ergo
After fixing local review's findings, review it again with zai/glm-5.3. When all findings
are fixed, mark it ready and merge. You can add a comment for CodeRabbit to skip the review.
```

## What the program does differently from Rust

- **The kind of a failure is part of its type.** A request fails with `Temporary` or `Permanent`. The compiler refuses a
  retry loop that forgets one of them.
- **The YAML package has limits of its own,** for example for the nesting. So Blood reads a header once. Rust reads it
  twice, first only to check it. But Blood's package accepts aliases even with a limit of 0, so our code looks for them.
- **Unusual headers can give different results.** We compared both versions with 73 of them, and 65 gave the same. The
  others are in the [list of differences](../blood-design.md#known-differences) or harmless.

## What went wrong

- **The plan had a limit that was wrong by one.** The YAML package counts one level of nesting more than we do. We tried
  it with a small program before we wrote the code, and a test now checks both sides of the limit.
- **The plan's list of failures had a gap.** If the connection breaks in the middle of an answer, Blood's HTTP client
  reports a wrong format, not a broken connection. The shared test for half an answer found this.
- **Our own check refused a name from the plan.** It looks for functions that wait, and `model.wait_before(` looked like
  one. We renamed the function.

## How we checked it

- **First, 25 shared tests failed.** Now all of them pass on macOS, and in containers on Linux x86-64 and arm64.
- **We broke the program on purpose in 18 ways.** The tests caught 17. The last one is the order of the skill folders:
  the tests can't see it where the file system already returns them sorted.
- **We compared nine unusual skill folders** in both versions, for example with 2,000 skills, or with links that lead
  nowhere. The results were the same.

## Two reviews by other AI models

Ergo reviewed the PR first. Then GLM-5.3 reviewed it again, with the fixes:

| Model | Finding | Fix |
| --- | --- | --- |
| Ergo | On macOS, `Skills` and `skills` are usually the same folder. With the other spelling, the model could change skills | The program compares the identity of folders, not only their names |
| Ergo | After a signal, the agent never ended if nobody read stderr. This came with PR 2 | The last lines are printed in a task too, with a time limit |
| Ergo | Two byte order marks, or a special space after the header, made a skill invalid | Accepted, as in Rust |
| Ergo | A skill with the name `True` is `true` in Rust | Added to the list of differences |
| GLM-5.3 | If somebody read stderr again just when the agent gave up, it printed its last lines twice | Only one part of the program can print them |
| GLM-5.3 | The warning about a link to nothing said that it leads outside | The right reason, as in Rust |
| GLM-5.3 | A signal in the very last moment changed the exit code. This came with PR 2 | The program watches for signals until it ends |
| GLM-5.3 | Two more differences between the YAML parsers | Added to the list of differences |

Ergo had put the second one aside, because it was older than this PR. But the specification says that the agent ends
after about one second. Both serious findings have a shared test now, and Rust passes them.

**Our fix for the full stderr had a bug itself,** and the second review found it. Two parts of the program could print the
last lines, and nothing stopped them from both doing it. Without a second review, we would have merged it.

Ergo also found a problem in both versions: if a server escapes the API key twice, errors show it in that form. This
is an issue of its own.

## What the person decided

- To have two local reviews, with different models, and no review by CodeRabbit.
- To merge when all findings are fixed, without asking again.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| Blood PR 4 | 16 minutes | 252,725 | 8,881,924 | 61,648 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the two reviewers aren't
included.
