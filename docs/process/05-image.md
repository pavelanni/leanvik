# PR 5: container image, example and instructions

This page covers one session: the plan, the work and the review for PR 5. After it, other people can try the
agent. This is the first version to share.

## Prompt

The conversation continued from PR 4, with a summary of it instead of the full text:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved, with the change of plan.
Write the plan for PR 5 only.
If GitHub's CI is stuck, test on Linux with the leanvik-ci image on rhel01.
```

The AI agent wrote a plan with three tasks and asked four questions. The person agreed, and added two things:
publish the image, and compare Leanvik with Tarvik on contracts from the public CUAD dataset.

## What we learned before writing the plan

The AI agent built a prototype of the image on macOS and on RHEL:

- **A command that works on a Mac can fail on Linux.** On the Mac, the agent could write to the mounted folder
  with every option that we tried. On RHEL, most of them ended with "permission denied". Now the instructions
  have the one command that works on both.
- **Finished programs can stay as zombies.** If a command leaves a program in the background, nobody removes it
  after its end, unless the container has an init process. The design named `tini`, but Red Hat's repositories
  don't have it. They have `catatonit`, which Podman uses too.

## What went wrong

- **One image for two processor types wasn't one command.** On a Mac with an ARM processor, the Rust compiler
  crashed when it ran in emulation for x86-64. So each part has to be built on a computer of its own kind.
- **The first upload of the finished image was empty.** The two parts were fine, but the command that joins them
  failed, and the AI agent's script went on. Its check of the result showed this at once, and nobody else
  could see the image yet. The second script stops at every error.
- **A test asked for the wrong address, and passed.** The mock server records the address but accepts every one.
  Other tests check it, so nothing was hidden, but the AI agent first thought that it had found a gap.

## What the person decided

- The image is published on quay.io.
- Each language gets its own tags and its own image, and the same first two numbers mean the same scope. The
  first tag was `v0.1.0`, without a language. We replaced it with `rust/v0.1.0` on the same day.
- It has only a few basic programs, without Python or `git`. The instructions show how to add some.
- We test with Podman first. OpenShift comes later.

## The example

The agent checks 60 invented expenses, with rules in a skill. There are exactly four problems, and some cases
that only look like one, for example an amount exactly at the limit. A test in Go checks the data with the same
rules, so the instructions can't promise a wrong result.

With a real model, 13 of 13 runs found the four problems and nothing else.

## First comparison with Tarvik

Each agent answered ten questions about each of 20 contracts. Both had the same prompts, model
(Inkling-2-Small), limits and server (RHEL 10 with Podman). We did this twice, because the AI agent first used
Tarvik 0.23.0, although 0.24.0 was already there. Each time, three runs of each agent ran at the same time:

| | Leanvik | Tarvik 0.23.0 | Leanvik again | Tarvik 0.24.0 |
| --- | --- | --- | --- | --- |
| Tasks completed | 60 of 60 | 59 of 60 | 60 of 60 | 60 of 60 |
| Marked clauses found | 96.2% to 97.7% | 97.5% to 98.5% | 97.7% to 98.5% | 96.9% to 97.7% |
| Quotes that match the marked text | 94.6% to 95.7% | 96.5% to 96.8% | 93.5% to 94.6% | 92.5% to 95.7% |
| Highest memory of the container | 5 MiB | 17 to 18 MiB | 4 to 5 MiB | 19 to 44 MiB |
| CPU time for each contract | 0.09 s | 0.16 s | 0.09 to 0.10 s | 0.15 to 0.16 s |
| Time for each contract (median) | 18.2 s | 18.6 s | 18.1 s | 19.5 s |

- **We see no difference in quality.** Tarvik found slightly more clauses the first time, and Leanvik the
  second time.
- **Leanvik needs less memory and CPU,** but it also does less. Tarvik has more features.
- **The time depends on the model,** not on the agent.
- **The one failed task** was a timeout while Tarvik 0.23.0 connected to the model server. Newer versions try
  again, as rule R1 says for Leanvik.
- **44 MiB** is from one of the three runs. The other two had 19 and 20 MiB. We didn't look for the reason.
- **One difference in the settings:** Tarvik limits each answer to 16,384 tokens. Leanvik has no such setting, so
  the model server decides.

This isn't the full benchmark from the specification. WorkBench and BIRD are still missing.

## Review by a second AI agent

The second AI agent found one important problem and seven small ones, and we fixed all of them:

- **A second task could stop the first one.** With the option `Z`, a folder belongs only to the container that
  started last. Two tasks with the same settings folder would have failed on RHEL, and our list of errors named
  the wrong reason. Now the instructions explain how to run several tasks.
- **Some warnings were too weak.** Every command can read the API key from `/proc`, and text in a normal file can
  mislead the model too, not only a skill.
- **The instructions changed a file in Git.** People could have committed the address of their model server. Now
  they work with a copy that Git ignores.
- **No test used the documented options.** The new test for them found something else: on RHEL, the first start
  with these options took 33 seconds. Now the README says so.

## Review by CodeRabbit

CodeRabbit, an automatic reviewer on GitHub, found three small things, and we fixed them:

- **The instructions were weaker than the specification.** They allowed running the agent without a sandbox if it
  has no `exec`. They also didn't say that the example's paths exist only in the container.
- **The check of the example data was too tolerant.** It would have read `24.1` as 2.41 EUR, and accepted an
  approval without a name.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| PR 5, with the plan, the comparison and the review by the second AI agent | 28 minutes | 280,573 | 7,190,918 | 77,459 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in
[PR 0](00-setup.md#time-and-tokens). The tokens of the model that the agents used aren't included.
