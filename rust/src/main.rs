mod agent;
mod config;
mod group;
mod mcp;
mod model;
mod output;
mod secrets;
mod skills;
mod tools;

use std::ffi::OsString;
use std::io::{Read, Write};
use std::path::PathBuf;
use std::process::ExitCode;
use std::time::Duration;

use agent::Agent;
use mcp::StartError;
use tokio::runtime::Runtime;
use tokio::signal::unix::{SignalKind, signal};
use tokio::sync::oneshot;

/// Exit code for a task that failed.
const EXIT_FAILED: u8 = 1;
/// Exit code for wrong usage or settings.
const EXIT_USAGE: u8 = 2;
/// How long the agent has after a signal to stop in the usual way.
const SIGNAL_GRACE: Duration = Duration::from_secs(1);

/// The arguments of the command line.
struct Args {
    config: PathBuf,
    /// The task as it was written, so `-` still means stdin.
    task: String,
}

fn main() -> ExitCode {
    let (mut agent, task) = match prepare() {
        Ok(prepared) => prepared,
        Err(message) => {
            output::error(&message);
            return ExitCode::from(EXIT_USAGE);
        }
    };
    let code = match run(&mut agent, task) {
        Ok(()) => ExitCode::SUCCESS,
        // The model got no request, so there is no total line.
        Err(StartError::Settings(message)) => {
            output::error(&message);
            return ExitCode::from(EXIT_USAGE);
        }
        Err(StartError::Failed(message)) => {
            output::error(&message);
            ExitCode::from(EXIT_FAILED)
        }
    };
    agent.print_total();
    code
}

/// Reads and checks everything that the agent needs. An error means wrong usage or settings.
fn prepare() -> Result<(Agent, String), String> {
    // args_os, because args panics if an argument isn't valid UTF-8.
    let args = parse_args(std::env::args_os().skip(1))?;
    let config = config::load(&args.config)?;
    let agent = Agent::new(config)?;
    // Last, so that wrong settings are reported without waiting for stdin.
    let task = read_task(args.task)?;
    Ok((agent, task))
}

/// Works on the task and prints the answer.
fn run(agent: &mut Agent, task: String) -> Result<(), StartError> {
    let stopped = watch_signals().map_err(StartError::Failed)?;
    let runtime = new_runtime().map_err(StartError::Failed)?;
    // After a signal, select drops the loop, and that stops a running command and the MCP servers too.
    let result = runtime.block_on(async {
        tokio::select! {
            result = agent.run(task) => result,
            Ok(name) = stopped => Err(StartError::Failed(format!("stopped by {name}"))),
        }
    });
    // Otherwise, the runtime would wait for a name lookup that still runs.
    runtime.shutdown_background();
    let answer = result?;

    let end = if answer.ends_with('\n') { "" } else { "\n" };
    let mut stdout = std::io::stdout();
    write!(stdout, "{answer}{end}")
        .and_then(|()| stdout.flush())
        .map_err(|error| StartError::Failed(format!("printing the answer: {error}")))
}

/// Waits for SIGINT and SIGTERM in a thread of its own. After the first one, the receiver gets its name. The
/// main thread can't always react, for example while nobody reads our output. So after a moment, this thread
/// ends the program itself.
fn watch_signals() -> Result<oneshot::Receiver<&'static str>, String> {
    let on_error = |error| format!("waiting for signals: {error}");
    let runtime = new_runtime()?;
    let (mut interrupt, mut terminate) = {
        // Here and not in the thread, so that no signal is missed from now on.
        let _context = runtime.enter();
        (
            signal(SignalKind::interrupt()).map_err(on_error)?,
            signal(SignalKind::terminate()).map_err(on_error)?,
        )
    };
    let (sender, receiver) = oneshot::channel();
    std::thread::spawn(move || {
        let name = runtime.block_on(async {
            tokio::select! {
                _ = interrupt.recv() => "SIGINT",
                _ = terminate.recv() => "SIGTERM",
            }
        });
        let _ = sender.send(name);
        std::thread::sleep(SIGNAL_GRACE);
        // exit doesn't drop the values of the main thread.
        group::stop_all();
        std::process::exit(EXIT_FAILED.into());
    });
    Ok(receiver)
}

/// A runtime with one thread, because the agent does one step after the other.
fn new_runtime() -> Result<Runtime, String> {
    tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|error| format!("starting the runtime: {error}"))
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
