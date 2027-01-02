//! Process groups: how the agent stops a program together with all programs that it started.

use std::time::Duration;

use rustix::process::{Pid, Signal, kill_process_group};
use tokio::process::Child;

/// How often we send the signal to a group. In our tests, two times were always enough.
const KILL_ATTEMPTS: u32 = 20;

/// A process group. Dropping it stops all its programs. That also happens if the task itself is stopped while
/// `exec` waits, because Rust then drops the values of `exec`.
pub struct Group(Pid);

impl Group {
    /// The group that this program leads. It has to be started with `process_group(0)`.
    pub fn of(child: &Child) -> std::io::Result<Group> {
        child
            .id()
            .and_then(|id| Pid::from_raw(id.cast_signed()))
            .map(Group)
            .ok_or_else(|| std::io::Error::other("the program has no process ID"))
    }
}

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
