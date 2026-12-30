# PR 1: command line and settings

This page covers one session: the plan, the code and the review for PR 1. The program now reads and
checks its arguments and its settings file. It can't run tasks yet.

## Prompt

A new session, with the specification and the design as its documents about the project:

```text
Read @SPEC.md and @docs/rust-design.md. The design is approved.
Write the plan for PR 1 only.

- Use --locked in CI, because PR 1 adds the first crates.
- Use --all-targets for clippy once there are Rust unit tests.
```

The AI agent wrote a plan with four tasks. The person answered:

```text
yes, approved. go ahead with native
```

"Native" means that the same session does all tasks, and a second AI agent reviews the whole branch
at the end.

Two days later, before the person had written their part, they changed the plan for the project.
`[...]` marks what we left out:

```text
Let's change the plan for Leanvik. I'd like to have a working version in Rust and, ideally, in
Blood, by the beginning of January, to share with my team. Let's skip the exercises for now and
finish the Rust agent to get a minimal working version. We can add exercises later, e.g., for future
readers to expand the agent. Agreed?
```

```text
yes, pause the rule about explanation -- we need a result now. Yes, let's postpone MCP but not for
too long. Yes, Blood is too early to call and we should start with it when we have the first Rust
version. [...]
```

## What went wrong

- **A secret could reach stderr, twice.** The normal error text of the `toml` crate quotes the whole
  line from the file. With `api_key = "sk-..."` in the settings, the key would be on stderr. A
  prototype showed this during planning, so the program used the shorter message instead. But for a
  value of the wrong type, the shorter message has the value in it too. The prototype had also shown
  that, and the AI agent overlooked it. The review by the second AI agent found it, with
  `command = "run --key sk-..."` written as text instead of a list. Now the program removes the value.
- **Tests could pass for the wrong reason.** We noticed three cases before they did harm:
  - Go's `t.TempDir()` has the name of the test in its path, and our errors start with the path. A
    test that looks for `system_prompt` in the error could find it in the folder's name.
  - A usage line in every error would have the words `--config` and `task` in it. Tests that look for
    these words would always pass.
  - `max_steps = 0` fails in this version anyway, because `max_steps` isn't supported yet. The tests
    have to distinguish "wrong" from "not supported yet".
- **Nothing tested that correct settings are accepted.** The second AI agent broke the program on
  purpose, for example so that it refused the tool `exec`, and all tests still passed. We added the
  missing cases, and checked that they catch five such mistakes.
- **The program could crash while reporting an error.** Rust's `eprintln!` panics if nobody reads
  stderr any more, and the exit code is then 101 instead of 2.

## What the person decided

- `--config` can come before or after the task, exactly once.
- A task that starts with a hyphen, or an empty task, is wrong usage.
- A limit of 0 is an error, except for the retries.
- An empty system prompt, model address or model name is an error.
- To let one session do all tasks.
- To [change the plan](../rust-design.md#change-of-plan): the exercises and the rule about explaining
  the code are paused, and MCP and Blood come after the first version.

The person wrote no code in this PR. The plan had two functions for them, `check_server` and
`check_tool`. After the change of plan, the AI agent wrote both.

## Time and tokens

| Session | Working time | New input tokens | Cached input tokens | Output tokens |
| --- | --- | --- | --- | --- |
| PR 1, with the review by the second AI agent | 15 minutes | 353,480 | 3,769,568 | 70,204 |

The numbers come from the session logs of Claude Code, with the model Claude Opus 5.6. They are counted
as in [PR 0](00-setup.md#time-and-tokens), until just before this page was written.
