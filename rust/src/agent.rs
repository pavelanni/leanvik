//! The messages of one task, and the loop.

use std::ffi::OsString;
use std::io::Write;
use std::time::Instant;

use crate::config::Config;
use crate::model::{Client, Message, ToolCall, Usage};
use crate::tools::{self, Tools};

/// How many characters of a tool's name we print.
const MAX_NAME_CHARS: usize = 100;

/// An agent for one task.
pub struct Agent {
    config: Config,
    model: Client,
    tools: Tools,
    steps: u32,
    usage: Usage,
    started: Instant,
}

impl Agent {
    /// Prepares the agent. An error means that the settings are wrong.
    pub fn new(config: Config, api_key: Option<OsString>) -> Result<Agent, String> {
        Ok(Agent {
            model: Client::new(&config.model, api_key)?,
            tools: Tools::new(&config)?,
            config,
            steps: 0,
            usage: Usage::default(),
            started: Instant::now(),
        })
    }

    /// Works on the task and returns the final answer: asks the model, runs its tool calls, adds the
    /// results, and repeats until the model answers without a tool call.
    pub async fn run(&mut self, task: String) -> Result<String, String> {
        // Again, because reading the task from stdin can take a while.
        self.started = Instant::now();
        let mut messages = vec![
            Message::System {
                content: self.config.system_prompt.clone(),
            },
            Message::User { content: task },
        ];
        let definitions = self.tools.definitions();

        while self.steps < self.config.max_steps {
            let answer = self.model.ask(&messages, &definitions).await?;
            self.steps += 1;
            self.usage.prompt_tokens += answer.usage.prompt_tokens;
            self.usage.completion_tokens += answer.usage.completion_tokens;

            // Before the tool calls, because the last one could be incomplete.
            if answer.cut_off {
                return Err(
                    "the model's answer was cut off at its output limit, and this version can't continue it yet"
                        .into(),
                );
            }
            if answer.tool_calls.is_empty() {
                return match answer.content {
                    Some(text) if !text.trim().is_empty() => Ok(text),
                    _ => Err("the model's answer is empty".into()),
                };
            }

            let results = self.run_tools(&answer.tool_calls).await;
            messages.push(Message::Assistant {
                content: answer.content,
                tool_calls: answer.tool_calls.into_iter().map(for_history).collect(),
            });
            messages.extend(results);
        }
        Err(format!("stopped after {} steps", self.steps))
    }

    /// Runs all tool calls of one answer, in order, and prints a line about each.
    async fn run_tools(&self, calls: &[ToolCall]) -> Vec<Message> {
        let mut results = Vec::new();
        for call in calls {
            let started = Instant::now();
            let result = self
                .tools
                .run(&call.function.name, &call.function.arguments)
                .await;
            // Not eprintln, because it panics if nobody reads stderr any more.
            let _ = writeln!(
                std::io::stderr(),
                "step={} tool={} seconds={:.2} bytes={} status={}",
                self.steps,
                printable(&call.function.name),
                started.elapsed().as_secs_f64(),
                result.text.len(),
                if result.failed { "error" } else { "ok" },
            );
            results.push(Message::Tool {
                tool_call_id: call.id.clone(),
                content: result.text,
            });
        }
        results
    }

    /// Prints the last line on stderr.
    pub fn print_total(&self) {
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

/// Prepares a tool call for the history. Some servers parse the arguments again with each request, and
/// refuse it if they can't. So broken arguments become an empty object. The error result still has them.
fn for_history(mut call: ToolCall) -> ToolCall {
    if tools::parse_object(&call.function.arguments).is_err() {
        call.function.arguments = "{}".into();
    }
    call
}

/// Makes the name of a tool safe for a line on stderr. The model writes it, so it could have a line break
/// and look like a line of ours.
fn printable(name: &str) -> String {
    if name.is_empty() {
        return "?".into();
    }
    name.chars()
        .take(MAX_NAME_CHARS)
        .map(|c| if c.is_ascii_graphic() { c } else { '?' })
        .collect()
}
