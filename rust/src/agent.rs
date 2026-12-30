//! The messages of one task, and the loop.

use std::ffi::OsString;
use std::io::Write;
use std::time::Instant;

use crate::config::Config;
use crate::model::{Client, Message, Usage};

/// An agent for one task.
pub struct Agent {
    config: Config,
    model: Client,
    steps: u32,
    usage: Usage,
    started: Instant,
}

impl Agent {
    /// Prepares the agent. An error means that the settings are wrong.
    pub fn new(config: Config, api_key: Option<OsString>) -> Result<Agent, String> {
        Ok(Agent {
            model: Client::new(&config.model, api_key)?,
            config,
            steps: 0,
            usage: Usage::default(),
            started: Instant::now(),
        })
    }

    /// Works on the task and returns the final answer.
    pub async fn run(&mut self, task: String) -> Result<String, String> {
        // Again, because reading the task from stdin can take a while.
        self.started = Instant::now();
        let messages = [
            Message::System {
                content: self.config.system_prompt.clone(),
            },
            Message::User { content: task },
        ];
        let answer = self.model.ask(&messages).await?;
        self.steps += 1;
        self.usage.prompt_tokens += answer.usage.prompt_tokens;
        self.usage.completion_tokens += answer.usage.completion_tokens;

        if answer.cut_off {
            return Err(
                "the model's answer was cut off at its output limit, and this version can't continue it yet"
                    .into(),
            );
        }
        match answer.content {
            Some(text) if !text.trim().is_empty() => Ok(text),
            _ => Err("the model's answer is empty".into()),
        }
    }

    /// Prints the last line on stderr.
    pub fn print_total(&self) {
        // Not eprintln, because it panics if nobody reads stderr any more.
        let _ = writeln!(
            std::io::stderr(),
            "total steps={} input_tokens={} output_tokens={} seconds={:.2}",
            self.steps,
            self.usage.prompt_tokens,
            self.usage.completion_tokens,
            self.started.elapsed().as_secs_f64(),
        );
    }
}
