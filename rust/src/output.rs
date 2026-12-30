//! The lines for people on stderr.

use std::io::Write;

/// Prints why the task failed, or what is wrong with the usage or the settings.
pub fn error(message: &str) {
    print("error", message);
}

/// Prints a problem that doesn't stop the task.
pub fn warning(message: &str) {
    print("warning", message);
}

/// Prints a message as one line. Parts of it can come from others, so line breaks and other control
/// characters, which could change the terminal, become spaces.
fn print(kind: &str, message: &str) {
    let line = message.replace(char::is_control, " ");
    // Not eprintln, because it panics if nobody reads stderr any more.
    let _ = writeln!(std::io::stderr(), "{kind}: {line}");
}
