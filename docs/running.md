# Running Leanvik

This page explains the command in the [README](../README.md#try-it), and how to use the agent for your own
tasks.

> [!WARNING]
> The model decides which commands run. The container limits what they can reach, but it can't make a wrong
> command right. Text in your files can mislead the model too, not only skills. So use only files that you
> trust, mount only copies of them, and use a key with few rights.

## The command

```bash
podman run --rm --userns=keep-id:uid=1001,gid=1001 \
  --cap-drop=all --security-opt=no-new-privileges --read-only --memory=1g \
  -e LLM_API_KEY \
  -v ./try/config:/config:ro,Z -v ./try/work:/work:Z \
  leanvik --config /config/agent.toml "Check expenses.csv and write the result to report.md."
```

| Option | Why |
| --- | --- |
| `--rm` | Removes the container after the task |
| `--userns=keep-id:uid=1001,gid=1001` | The user in the image, 1001, becomes your own user outside. Without it, the agent can't write to `/work` on Linux. On a Mac, it works both ways |
| `--cap-drop=all`, `--security-opt=no-new-privileges` | Commands get no special rights, and can't gain any |
| `--read-only` | Commands can change only `/work` and temporary folders such as `/tmp` |
| `--memory=1g` | Limits the memory of the agent and its commands. They can use the same amount of swap |
| `-e LLM_API_KEY` | Passes the key on from your environment. Without a value here, the key isn't in the history of your shell |
| `-v ./try/config:/config:ro,Z` | The settings and skills. `ro`: only for reading, so that no command can change them for the next task |
| `-v ./try/work:/work:Z` | The workspace, where the agent reads and writes |
| `Z` | For Linux with SELinux, such as RHEL and Fedora. It gives the folder to this one container, so never use it for your home folder. See [several tasks](#several-tasks-at-the-same-time) |

**What the container doesn't limit:**

- **The network.** Commands can reach the internet, and also your local network.
- **Everything in `/work`.** Commands can change and delete these files, and fill the disk.
- **The processor.** To limit it, add for example `--cpus=2`.
- **The API key.** Programs that `exec` starts don't get it in their environment, but every command can read
  it from `/proc`, and send it away. See "Security" in the [specification](../SPEC.md#left-out-on-purpose).

## With the Blood version

[Get the image](../README.md#the-blood-version), and write `leanvik-blood` in place of `leanvik` in the command.
The options, settings and messages with a fixed format are the same.

- **Use no real secrets with it,** because nobody has audited its TLS. Create a key only for the test, and revoke it
  afterwards.
- **The model server needs TLS 1.3** or plain HTTP. With only TLS 1.2, every request fails.
- There are a few more [differences](blood-design.md#known-differences), mostly for unusual input.

## Your own task

1. Create a folder with `config/agent.toml`, best as a copy of the example, and a folder `work` with the files
   for the task.
2. To use skills, put each one into a folder of its own in `config/skills`, with a `SKILL.md`. Without skills,
   remove the line `skills_dir`.
3. Run the command with your two folders.

For a long task, write `-` in its place and use stdin. This needs the option `-i`:

```bash
podman run -i <the other options> leanvik --config /config/agent.toml - < task.txt
```

The answer goes to stdout, everything else to stderr. So `> answer.txt` saves only the answer. On stderr, you
see one line for each tool call, and the total at the end:

```text
step=1 tool=read_file seconds=0.00 bytes=920 status=ok
step=2 tool=exec seconds=0.01 bytes=1030 status=ok
total steps=3 input_tokens=8210 output_tokens=342 seconds=4.20
```

`status=error` isn't always a problem, because the model sees the error and can try again. The
[specification](../SPEC.md#names-of-the-settings) has all settings and exit codes.

## Several tasks at the same time

Give each task its own work folder, and share the settings with a small `z` instead of `Z`:

```bash
-v ./try/config:/config:ro,z -v ./try/work-1:/work:Z
```

On Linux with SELinux, a folder with `Z` belongs only to the container that started last. A task that still
runs with the same folder would lose access to it.

## A model server on your own computer

Inside the container, `localhost` is the container itself. Use another name for your computer:

| System | Address in `agent.toml` |
| --- | --- |
| macOS | `http://host.containers.internal:8000/v1` |
| Linux, the server listens on all addresses | The same |
| Linux, the server listens only on `127.0.0.1` | `http://127.0.0.1:8000/v1`, with the additional option `--network=host` |

With `--network=host`, commands can reach all services on your computer that listen only on `127.0.0.1`.

## Tools from MCP servers

Only the Rust version supports them, from version 0.2 on. Allow each tool by its full name, `<server>__<tool>`:

```toml
allowed_tools = ["read_file", "crm__find_customer"]

[mcp.crm]
url = "http://host.containers.internal:9000/mcp"
token_env = "CRM_TOKEN"
```

Pass the token on with `-e CRM_TOKEN`. It never belongs into the file.

- **A server with `url`** runs outside of the container. The names for your own computer are in the table above.
- **A server with `command`** is a program that the agent starts, so it must be in the image, with everything that it
  needs. See the next section for how to add programs. Many servers need Python or Node.js, and then `url` is easier.
- **Commands of the model can use the server's address too.** Only the token keeps them out, and they can read it from
  `/proc`.

If a server with `command` doesn't start, the agent can't show why: it throws away what the server writes to stderr,
because that could have secrets. Run the command by hand in the image, and end it with Ctrl+C:

```bash
podman run --rm -it -e CRM_TOKEN --entrypoint sh my-leanvik -c 'crm-server --stdio'
```

## More programs for commands

The image is small. Commands can use `bash`, `grep`, `sed`, `awk`, `find`, `curl` and the usual basic programs,
but there is no Python and no `git`. To add some, write a file `Containerfile`:

```dockerfile
FROM localhost/leanvik
USER 0
RUN microdnf install -y --nodocs python3 jq && microdnf clean all
USER 1001
```

Build it with `podman build -t my-leanvik .` and use `my-leanvik` in the command.

## If something doesn't work

| Message | Reason |
| --- | --- |
| `Permission denied` for a file in `/work` or `/config` | `--userns` or `Z` is missing, or a second container uses the same folder with `Z` |
| `trying again in 1 second`, with `Connection refused` | The address is wrong, or the server listens only on `127.0.0.1`, see above |
| An error with `401` or `403` | The key is missing or wrong. Check that you ran `export LLM_API_KEY` |
| An error with `404` | Often `base_url` without `/v1`, or a wrong model name |
| `error: stopped after 40 steps` | The task is too large, or the model goes in circles. Split the task, or raise `max_steps` |
| `error: MCP server crm: ...` | The server isn't reachable. See [MCP servers](#tools-from-mcp-servers) |
| `warning: /config/skills/...` | This skill has a problem, and the line says which one |

## Without a container

This is only for work on the agent itself, and only inside another sandbox, such as a virtual machine without
your own files. Build the program with `make build`, and run `rust/target/debug/leanvik`.

- **Change the settings.** `/work` and `/config/skills` in the example are paths in the container, and so is the
  address `host.containers.internal`. Use your own folders and, for a server on the same computer, `localhost`.
- **Leave `exec` out of `allowed_tools`** if the task doesn't need it. This lowers the risk, but it doesn't
  replace the sandbox. The workspace is only the folder where commands start, not a limit for them.
