# MCP PR 1: rules, and a limit for the size of answers

This page covers one session: the first of the PRs for version 0.2. `SPEC.md` has the rules for MCP servers now,
but nothing of MCP is built yet. The part that we built, in Rust and in Blood, is a limit for the size of answers.
Before, both versions read an answer of any size into memory.

## Prompt

```text
Read @SPEC.md, @docs/dev/2027-01-01-mcp-0.2-design.md and @docs/dev/2027-01-01-mcp-0.2-plan.md. I approved both
documents, including the rules marked "my call" and the changed rule for large errors. Nothing is implemented yet.
Do task 1 the native way, with the superpowers:executing-plans skill. Stop after task 1. Open the draft PR and run
local review with Amazon Ergo. After fixing its findings, review it again with zai/glm-5.3. When all findings are
fixed and CI is green, mark it ready and merge. You can add a comment for CodeRabbit to skip the review.
```

The prompt also asked for the prompt of the next task. The design and the plan are working notes that aren't
published. An earlier session wrote them, and its time isn't counted here.

## The limits

| What | Limit | Above it |
| --- | --- | --- |
| An answer of the model server | 16 MiB | The task fails, without a new attempt |
| An error of the model server | 64 KiB | The agent shows only the status. It still tries again after 429 and 5xx |

**Why not show the start of a large error?** It could end in the middle of the API key, and then the agent wouldn't
find the key to hide it. A real error is much smaller.

A test sends an error of 200 MB. Before, the agent needed 781 MiB of memory in Rust and 827 MiB in Blood. Now the
test allows less than 100.

## What went wrong

- **The plan asked for a setting that has no effect.** Blood's HTTP client has a limit of its own, 8 MiB by
  default. But it ignores this limit if the program reads the answer in parts, as ours does. A test with exactly 16
  MiB passed before we changed anything.
- **Our first test was too easy.** The limit of 64 KiB was exactly between two copies of the key, so a cut would
  have left no part of it. We noticed this before we wrote the code, and moved the limit into the middle of a key.
- **Errors with status 200 took three versions.** Some servers send them. First, we compared the limit with the
  message in the answer, not with the whole answer. Then with both, in some cases. Now there is one condition, and
  it depends only on the answer. It is also the shortest code of the three.

- **A new test broke an old one, only on Linux.** It kept an answer of 16 MiB in memory. Linux counts the memory of
  the tests as memory of the program that they start, so another test reported that the agent needs too much. We
  checked this with a small program. Now the tests send large answers in parts. Our tests in containers found it
  before we merged.

## Two reviews by other AI models

Ergo reviewed the PR first. Then GLM-5.3 reviewed it again, with the fixes:

| Model | Finding | Result |
| --- | --- | --- |
| Ergo | A large error with status 200 and a short message was shown | Fixed |
| Ergo | No test checked that the agent stops reading, or that a large error keeps `Retry-After` | Tests added |
| Ergo | Two rules about a full context contradicted each other | Fixed |
| GLM-5.3 | For the same wrong answer, Rust showed only the status, and Blood showed a text | Fixed, with a test |
| GLM-5.3 | Blood could have skipped the check for the last part of an answer, and no test would have noticed | Test added. We built this mistake into a copy, and the test found it |
| GLM-5.3 | The new rules for MCP had 12 gaps or contradictions, for example what happens to a server after an answer that is too large | Fixed in `SPEC.md` and in the design |
| GLM-5.3 | If the 1,000 characters that we show of an error end inside the word `[key]`, only a part of this word is left | Not changed, because the key itself stays hidden |

The fourth one is what a second language is for: the rule depended on the wording of an error, and the wording is
free.

## What the person decided

- All rules for MCP, before this session.
- That a large error shows only the status.
- To have two local reviews, with different models, and no review by CodeRabbit.
- To merge when all findings are fixed, without asking again.

**Decided by the AI agent during the review:** after an answer that is too large, the agent stops an MCP server
with stdio. Otherwise, it would have to read the rest to find the next answer. The person can still change this
before MCP is built.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| MCP PR 1 | 11 minutes | 199,620 | 5,373,529 | 34,701 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in [PR
0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the two reviewers aren't
included.
