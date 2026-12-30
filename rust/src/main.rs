mod agent;
mod config;
mod model;
mod tools;

use std::ffi::OsString;
use std::io::{Read, Write};
use std::path::PathBuf;
use std::process::ExitCode;

use agent::Agent;
use tokio::signal::unix::{SignalKind, signal};

/// Exit code for a task that failed.
const EXIT_FAILED: u8 = 1;
/// Exit code for wrong usage or settings.
const EXIT_USAGE: u8 = 2;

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
            print_error(&message);
            return ExitCode::from(EXIT_USAGE);
        }
    };
    let result = run(&mut agent, task);
    if let Err(message) = &result {
        print_error(message);
    }
    agent.print_total();
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(_) => ExitCode::from(EXIT_FAILED),
    }
}

/// Reads and checks everything that the agent needs. An error means wrong usage or settings.
fn prepare() -> Result<(Agent, String), String> {
    // args_os, because args panics if an argument isn't valid UTF-8.
    let args = parse_args(std::env::args_os().skip(1))?;
    let config = config::load(&args.config)?;
    let agent = Agent::new(config, std::env::var_os("LLM_API_KEY"))?;
    // Last, so that wrong settings are reported without waiting for stdin.
    let task = read_task(args.task)?;
    Ok((agent, task))
}

/// Works on the task and prints the answer.
fn run(agent: &mut Agent, task: String) -> Result<(), String> {
    // One thread is enough, because the agent does one step after the other.
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|error| format!("starting the runtime: {error}"))?;
    let answer = runtime.block_on(run_until_signal(agent, task))?;

    let end = if answer.ends_with('\n') { "" } else { "\n" };
    let mut stdout = std::io::stdout();
    write!(stdout, "{answer}{end}")
        .and_then(|()| stdout.flush())
        .map_err(|error| format!("printing the answer: {error}"))
}

/// Works on the task until there is an answer, or until a signal should stop the agent. Then `select!` drops
/// the loop, and a running command is stopped too.
async fn run_until_signal(agent: &mut Agent, task: String) -> Result<String, String> {
    let on_error = |error| format!("waiting for signals: {error}");
    let mut interrupt = signal(SignalKind::interrupt()).map_err(on_error)?;
    let mut terminate = signal(SignalKind::terminate()).map_err(on_error)?;
    tokio::select! {
        result = agent.run(task) => result,
        _ = interrupt.recv() => Err("stopped by SIGINT".into()),
        _ = terminate.recv() => Err("stopped by SIGTERM".into()),
    }
}

/// Prints an error as one line. Parts of the message can come from others, so line breaks and other
/// control characters, which could change the terminal, become spaces.
fn print_error(message: &str) {
    let line = message.replace(char::is_control, " ");
    // Not eprintln, because it panics if nobody reads stderr any more.
    let _ = writeln!(std::io::stderr(), "error: {line}");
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
