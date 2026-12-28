use std::process::ExitCode;

/// Exit code for wrong usage or settings.
const EXIT_USAGE: u8 = 2;

fn main() -> ExitCode {
    eprintln!("error: this version can't run tasks yet");
    ExitCode::from(EXIT_USAGE)
}
