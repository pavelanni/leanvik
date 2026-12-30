//! The tool that runs shell commands.

use std::os::fd::OwnedFd;
use std::os::unix::process::ExitStatusExt;
use std::path::Path;
use std::process::{ExitStatus, Stdio};
use std::time::Duration;

use rustix::process::{Pid, Signal, kill_process_group};
use serde::Deserialize;
use serde_json::{Value, json};
use tokio::io::AsyncReadExt;
use tokio::net::unix::pipe::Receiver;
use tokio::process::{Child, Command};
use tokio::time::{sleep, timeout};

use super::TRUNCATED;

/// How long we read the output after we stopped the group. Usually it ends at once. But a program outside the
/// group, for example in its own session, can keep it open.
const DRAIN: Duration = Duration::from_secs(1);

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ExecArgs {
    command: String,
}

/// The name, the description and the JSON schema of the arguments.
pub fn definition(limit: Duration) -> (&'static str, String, Value) {
    let description = format!(
        "Run a shell command with sh -c in the workspace. Returns stdout and stderr together, then the exit code. \
         The command gets no input. It is stopped after {} seconds, and programs in the background are stopped \
         when the command ends. Only the start of a large output is kept.",
        limit.as_secs()
    );
    let parameters = json!({
        "type": "object",
        "properties": {
            "command": {"type": "string", "description": "The command, for example: grep -n total *.txt | head"},
        },
        "required": ["command"],
        "additionalProperties": false,
    });
    ("exec", description, parameters)
}

/// Runs a command for at most `limit` and returns its output with the markers, at most `max` bytes. A command
/// that fails or that we stop is a result too. An error means that it didn't start.
pub async fn exec(
    workspace: &Path,
    args: ExecArgs,
    limit: Duration,
    max: usize,
) -> Result<String, String> {
    let (mut child, group, mut pipe) = start(workspace, &args.command)
        .map_err(|error| format!("starting the command: {error}"))?;
    let mut output = Output::new(max);

    let marker = tokio::select! {
        status = child.wait() => {
            let status = status.map_err(|error| format!("waiting for the command: {error}"))?;
            format!("[exit code: {}]", exit_code(status))
        }
        () = sleep(limit) => format!("[timed out after {} seconds]", limit.as_secs()),
        // Read at the same time, because a command waits while the pipe is full. The output can end before
        // the command, so this branch never ends the select.
        () = async {
            output.read_from(&mut pipe).await;
            std::future::pending().await
        } => unreachable!("the branch never ends"),
    };
    drop(group);
    // What the command wrote just before its end is still in the pipe. We don't wait for the shell after the
    // time limit, because a program that hangs in the system can't end.
    let _ = timeout(DRAIN, output.read_from(&mut pipe)).await;
    Ok(output.into_result(&marker))
}

/// How often we send the signal to a group. In our tests, two times were always enough.
const KILL_ATTEMPTS: u32 = 20;

/// A process group. Dropping it stops all its programs. That also happens if the task itself is stopped while
/// `exec` waits, because Rust then drops the values of `exec`.
struct Group(Pid);

impl Drop for Group {
    fn drop(&mut self) {
        // SIGKILL, because programs can ignore the other signals. An error means that all have ended. On macOS,
        // the signal can miss a program that is just being started, so repeat it. Not forever, because on Linux
        // there is no error while an ended program still waits for its parent.
        for _ in 0..KILL_ATTEMPTS {
            if kill_process_group(self.0, Signal::KILL).is_err() {
                break;
            }
            std::thread::sleep(Duration::from_millis(1));
        }
    }
}

/// Starts the shell in its own process group. Returns both with the reading end of one pipe for stdout and
/// stderr, so that both stay in order.
fn start(workspace: &Path, command: &str) -> std::io::Result<(Child, Group, Receiver)> {
    let (reader, writer) = std::io::pipe()?;
    let pipe = Receiver::from_owned_fd(OwnedFd::from(reader))?;
    // This statement also drops the Command with our copies of the writing end. As long as we have one, the
    // pipe never ends.
    let child = Command::new("sh")
        .arg("-c")
        .arg(command)
        .current_dir(workspace)
        .env_remove("LLM_API_KEY")
        // 0: a new group with the ID of the shell.
        .process_group(0)
        .stdin(Stdio::null())
        .stdout(writer.try_clone()?)
        .stderr(writer)
        .spawn()?;
    let group = child
        .id()
        .and_then(|id| Pid::from_raw(id.cast_signed()))
        .map(Group)
        .ok_or_else(|| std::io::Error::other("the shell has no process ID"))?;
    Ok((child, group, pipe))
}

/// The exit code as shells show it: 128 plus the number of the signal, if one ended the command.
fn exit_code(status: ExitStatus) -> i32 {
    status
        .code()
        .unwrap_or_else(|| 128 + status.signal().unwrap_or(0))
}

/// The output of a command. Only its first `max` bytes are in memory.
struct Output {
    kept: Vec<u8>,
    max: usize,
    /// There were more bytes than we kept.
    more: bool,
}

impl Output {
    fn new(max: usize) -> Output {
        Output {
            kept: Vec::new(),
            max,
            more: false,
        }
    }

    /// Reads until the end of the pipe. What doesn't fit is thrown away, so that the command can go on.
    async fn read_from(&mut self, pipe: &mut Receiver) {
        let mut buffer = [0; 8192];
        // An error is unlikely with a pipe. It also means that nothing more comes.
        while let Ok(size @ 1..) = pipe.read(&mut buffer).await {
            let room = self.max - self.kept.len();
            self.kept.extend_from_slice(&buffer[..size.min(room)]);
            self.more |= size > room;
        }
    }

    /// Returns the output with the markers as the last lines, at most `max` bytes together.
    fn into_result(self, marker: &str) -> String {
        // First replace what isn't UTF-8, because the replacement is larger than one byte.
        let mut text = String::from_utf8_lossy(&self.kept).into_owned();
        if !text.is_empty() && !text.ends_with('\n') {
            text.push('\n');
        }
        if self.more || text.len() + marker.len() > self.max {
            let end = format!("{TRUNCATED}\n");
            let room = self.max.saturating_sub(1 + end.len() + marker.len());
            text.truncate(text.floor_char_boundary(room));
            if !text.ends_with('\n') {
                text.push('\n');
            }
            text.push_str(&end);
        }
        text + marker
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const MARKER: &str = "[exit code: 0]";

    fn result(text: &[u8], more: bool) -> String {
        let output = Output {
            kept: text.to_vec(),
            max: 40,
            more,
        };
        output.into_result(MARKER)
    }

    #[test]
    fn result_keeps_what_fits() {
        // 25 bytes, a line break and the marker with 14 bytes.
        let text = "a".repeat(25);
        assert_eq!(result(text.as_bytes(), false), format!("{text}\n{MARKER}"));
    }

    #[test]
    fn result_counts_the_markers() {
        let cut = format!("{}\n[truncated]\n{MARKER}", "a".repeat(13));
        assert_eq!(cut.len(), 40);
        assert_eq!(result("a".repeat(26).as_bytes(), false), cut);
    }

    #[test]
    fn result_says_that_more_came() {
        assert_eq!(result(b"abc", true), format!("abc\n[truncated]\n{MARKER}"));
    }

    #[test]
    fn result_counts_replaced_bytes() {
        // Each byte becomes a character of 3 bytes.
        let cut = format!("{}\n[truncated]\n{MARKER}", "\u{FFFD}".repeat(4));
        assert_eq!(result(&[0xFF; 20], false), cut);
    }
}
