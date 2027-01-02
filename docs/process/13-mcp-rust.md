# MCP PR 2: MCP servers in Rust

This page covers one session: the second of the PRs for version 0.2. The Rust version gets tools from MCP servers
now, over stdio and Streamable HTTP. The shared tests for MCP are also in this PR, so Blood can use them next.

## Prompt

```text
Read @SPEC.md, @docs/dev/2027-01-01-mcp-0.2-design.md and @docs/dev/2027-01-01-mcp-0.2-plan.md. Task 1 is done and
merged (PR 27). SPEC.md is newer than the design and wins, and the plan has a section "Learned in task 1".
I approve the rule in R23 that the agent stops an MCP server with stdio after an answer that is too large.
Do task 2 the native way, with the superpowers:executing-plans skill. Stop after task 2. First check with a small
program whether rmcp can limit the size of an answer while reading, over stdio and HTTP. If it can't, stop and ask me.
Run make test-image before each push, because some problems show only on Linux.
```

The rest of the prompt asked for two local reviews, the merge, and the prompt of the next task, as in [PR
1](12-mcp-rules.md#prompt).

## First a small program

Before we built anything, a small program connected to servers that never stop sending:

| Way | Can we stop at 16 MiB? |
| --- | --- |
| HTTP, JSON or a stream | Yes, the official library `rmcp` has settings for it |
| stdio | Not with the library alone: it stops storing the line, but reads on to its end. So we read the pipe ourselves |

The agent needed about 30 MB of memory in all cases. So we didn't have to stop and ask.

## What we learned about the library

- **Some old servers need a second attempt.** The library first asks for the newest version of the protocol. If a
  server answers with a list of only old versions, the library gives up. We connect again and ask for an old one.
- **The newest version has no handshake any more.** But for old servers, the library asks for exactly this version in
  the handshake, unless you choose another one. A strict server refuses that.
- **Its defaults are for long sessions.** It repeats a request after an expired session, connects again in the
  background, and keeps lists of tools in a cache. A tool call must not run twice, so we switch all of this off.
- **It reads at most 64 pages of a list of tools, and keeps all tools.** We read the pages ourselves and keep only the
  allowed tools.

## What went wrong

- **Tests that couldn't fail.** The test for an endless list passed because the library stops after 64 pages, not
  because of our time limit. Other tests passed even if the agent never stopped its servers properly. See the reviews.
- **A wrong guess.** One test measured 116 MiB once, and we blamed the library. Its source showed that this was wrong,
  so we took the change back. The agent itself needs about 30 MB. Probably, the system also counted the test server.
- **The reviewer kept the computer busy.** It started 48 endless loops to test under load, and a mistake in its
  script left them running. The person noticed the busy computer. We stopped the loops and repeated the tests.

## Two reviews by other AI models

Ergo had 11 findings, and GLM-5.3 had 19 about the version with the fixes. The most important ones:

| Model | Finding | Result |
| --- | --- | --- |
| Ergo | A failed call with 15 MiB of text needed 196 MiB of memory, because we looked for tokens in all of it | Fixed: only the part that we show, and a bit more |
| Ergo | A token with a line break or a letter such as `é` wasn't hidden if it was escaped | Fixed |
| Ergo | Large lists of tools needed up to 279 MiB | Fixed |
| Ergo | The handshake with old servers asked for a version without a handshake | Fixed |
| Ergo | Errors of MCP servers were cut at 64 KiB, and tokens lost the spaces around them | Fixed |
| GLM-5.3 | Without our code that stops the servers after an error, all tests still passed | Tests changed |
| GLM-5.3 | Without the second that servers have to end by themselves, all tests still passed | Tests changed |
| GLM-5.3 | Nothing noticed if the library connected again in the background | Test changed |
| GLM-5.3 | Some errors were hard to understand, such as the one for an address without `http://` | Fixed |
| GLM-5.3 | If a server escapes one character of its token seven times, so that it needs 280 KB, the rest of the token is shown | Not changed: a server that wants to show its token can do it in many ways |

GLM-5.3 found the gaps in the tests by putting mistakes into the code. We did the same after changing the tests: they
find all six mistakes that we tried.

Four small findings stay open:

- The error of a failed call doesn't have the server's name. The name of the tool has it.
- The error for a server's name with a dot names an unknown key, not the rule for names.
- One test waits for a fixed time.
- The limits for memory in the tests also count some memory of the tests on Linux.

## Size

| | 0.1.2 | With MCP |
| --- | --- | --- |
| Program in the image, Linux arm64 | 7.5 MB | 14.0 MB |
| Rust crates, with our own | 103 | 123 |
| Lines of Rust without tests | 1,952 | About 2,630 |

## What the person decided

- That the agent stops a server with stdio after an answer that is too large.
- That 2,000 lines of code are guidance, not a limit. Clear code is more important. `SPEC.md` says so now.
- To merge when all findings are fixed and CI is green, without asking again.

**Decided by the AI agent:**

- We start the programs ourselves, not with the library. It needs several seconds to stop a program.
- Over HTTP, one error covers both a broken connection and an answer that is too large, because the library reports
  them in the same way. Telling them apart needs two more crates.
- The tests for Blood leave out MCP until Blood has it.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| MCP PR 2 | 31 minutes | 455,032 | 12,225,690 | 110,213 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted as in [PR
0](00-setup.md#time-and-tokens), until just before this page was finished. The tokens of the two reviewers aren't
included.
