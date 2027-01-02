//! Process groups: how the agent stops a program together with all programs that it started.

use std::sync::{Mutex, MutexGuard, PoisonError};
use std::time::Duration;

use rustix::process::{Pid, Signal, kill_process_group};
use tokio::process::{Child, Command};

/// How often we send the signal to a group. In our tests, two times were always enough.
const KILL_ATTEMPTS: u32 = 20;

/// All groups that run, for `stop_all`.
static RUNNING: Mutex<Vec<Pid>> = Mutex::new(Vec::new());

/// A process group. Dropping it stops all its programs. That also happens if the task itself is stopped while
/// a function waits, because Rust then drops the values of this function.
pub struct Group(Pid);

impl Group {
    /// Starts a program in a new group with the ID of the program.
    pub fn spawn(command: &mut Command) -> std::io::Result<(Child, Group)> {
        // Before the start, so that stop_all can't miss a program that is just being started.
        let mut running = running();
        let child = command.process_group(0).spawn()?;
        let pid = child
            .id()
            .and_then(|id| Pid::from_raw(id.cast_signed()))
            .ok_or_else(|| std::io::Error::other("the program has no process ID"))?;
        running.push(pid);
        Ok((child, Group(pid)))
    }
}

impl Drop for Group {
    fn drop(&mut self) {
        let mut running = running();
        kill(self.0);
        running.retain(|pid| *pid != self.0);
    }
}

/// Stops all groups before the program ends without dropping its values. From then on, nobody can start a new group.
pub fn stop_all() {
    let running = running();
    running.iter().copied().for_each(kill);
    // Keeps the lock.
    std::mem::forget(running);
}

fn running() -> MutexGuard<'static, Vec<Pid>> {
    // After a panic in another thread, the list is still valid.
    RUNNING.lock().unwrap_or_else(PoisonError::into_inner)
}

fn kill(group: Pid) {
    // SIGKILL, because programs can ignore the other signals. An error means that all have ended. On macOS,
    // the signal can miss a program that is just being started, so repeat it. Not forever, because on Linux
    // there is no error while an ended program still waits for its parent.
    for _ in 0..KILL_ATTEMPTS {
        if kill_process_group(group, Signal::KILL).is_err() {
            break;
        }
        std::thread::sleep(Duration::from_millis(1));
    }
}
