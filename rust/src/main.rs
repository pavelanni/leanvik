mod config;

use std::ffi::OsString;
use std::io::{Read, Write};
use std::path::PathBuf;
use std::process::ExitCode;

/// Exit code for wrong usage or settings.
const EXIT_USAGE: u8 = 2;

/// The arguments of the command line.
struct Args {
    config: PathBuf,
    /// The task as it was written, so `-` still means stdin.
    task: String,
}

fn main() -> ExitCode {
    match run() {
        Ok(()) => ExitCode::SUCCESS,
        Err(message) => {
            // An error is always one line, also if a name in the message has a line break.
            // Not eprintln, because it panics if nobody reads stderr any more.
            let line = message.replace(['\n', '\r'], " ");
            let _ = writeln!(std::io::stderr(), "error: {line}");
            ExitCode::from(EXIT_USAGE)
        }
    }
}

fn run() -> Result<(), String> {
    // args_os, because args panics if an argument isn't valid UTF-8.
    let args = parse_args(std::env::args_os().skip(1))?;
    let _config = config::load(&args.config)?;
    let _task = read_task(args.task)?;
    Err("this version can't run tasks yet".into())
}

/// Reads `--config <file>` and the task, in any order.
fn parse_args(mut args: impl Iterator<Item = OsString>) -> Result<Args, String> {
    let mut config = None;
    let mut task = None;
    while let Some(arg) = args.next() {
        if arg == "--config" {
            let path = args
                .next()
                .filter(|path| !path.is_empty())
                .ok_or("--config needs a file")?;
            if config.replace(PathBuf::from(path)).is_some() {
                return Err("--config is there more than once".into());
            }
            continue;
        }
        let text = arg
            .into_string()
            .map_err(|_| "the task isn't valid UTF-8")?;
        // A lone hyphen means stdin. Everything else with a hyphen could be a mistyped option.
        if text.starts_with('-') && text != "-" {
            return Err(format!(
                "unknown option {text} (usage: leanvik --config <file> <task>, or - to read the task from stdin)"
            ));
        }
        if task.replace(text).is_some() {
            return Err("more than one task. Put the task in quotes".into());
        }
    }
    Ok(Args {
        config: config.ok_or("missing --config <file>")?,
        task: task.ok_or("missing task")?,
    })
}

/// Returns the text of the task, from stdin if the task is `-`.
fn read_task(task: String) -> Result<String, String> {
    let text = if task == "-" {
        let mut bytes = Vec::new();
        std::io::stdin()
            .read_to_end(&mut bytes)
            .map_err(|error| format!("reading the task from stdin: {error}"))?;
        String::from_utf8(bytes).map_err(|_| "the task from stdin isn't valid UTF-8")?
    } else {
        task
    };
    if text.trim().is_empty() {
        return Err("the task is empty".into());
    }
    Ok(text)
}
