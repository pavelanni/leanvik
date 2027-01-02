//! The messages of one task, and the loop.

use std::collections::BTreeMap;
use std::io::Write;
use std::rc::Rc;
use std::time::Instant;

use crate::config::Config;
use crate::mcp::{self, Servers, StartError};
use crate::model::{Client, Finish, Message, ToolCall, Usage};
use crate::output;
use crate::secrets::{self, Secrets};
use crate::skills;
use crate::tools::{self, Tools};

/// How many characters of a tool's name we print.
const MAX_NAME_CHARS: usize = 100;
/// What the model gets after a cut-off text that ends with a space or a line break.
const CONTINUE: &str = "Your answer was cut off at the output limit. Continue exactly where it stopped. Don't repeat anything and don't comment on it.";
/// The same after any other text. Without this hint, models leave out the space or line break between the parts.
/// After a text that already has one, the hint would give us a second one.
const CONTINUE_NEXT_CHARACTER: &str = "Your answer was cut off at the output limit. Continue with the very next character, also if it is a space or a line break. Don't repeat anything and don't comment on it.";

/// An agent for one task.
pub struct Agent {
    config: Config,
    model: Client,
    tools: Tools,
    /// The tokens of the MCP servers that we start, by the name of the server.
    tokens: BTreeMap<String, String>,
    secrets: Rc<Secrets>,
    /// The part of the system prompt about skills.
    skills_prompt: String,
    /// Problems with the skills. They wait here until the task starts, because wrong settings print only an
    /// error.
    warnings: Vec<String>,
    steps: u32,
    usage: Usage,
    started: Instant,
}

impl Agent {
    /// Prepares the agent. An error means that the settings are wrong.
    pub fn new(config: Config) -> Result<Agent, String> {
        let api_key = secrets::read(secrets::API_KEY)?
            .map(|key| secrets::trim(&key).to_string())
            .filter(|key| !key.is_empty());
        let tokens = mcp::tokens(&config)?;
        let secrets = Rc::new(Secrets::new(api_key.iter().chain(tokens.values())));
        let model = Client::new(&config.model, api_key.as_deref(), secrets.clone())?;
        let skills = config.skills_dir.as_deref().map(skills::load).transpose()?;
        Ok(Agent {
            model,
            tokens,
            secrets,
            tools: Tools::new(&config, skills.as_ref())?,
            skills_prompt: skills
                .as_ref()
                .map(|skills| skills::prompt(&skills.list))
                .unwrap_or_default(),
            warnings: skills.map(|skills| skills.warnings).unwrap_or_default(),
            config,
            steps: 0,
            usage: Usage::default(),
            started: Instant::now(),
        })
    }

    /// Starts the MCP servers, works on the task, stops the servers, and returns the final answer.
    pub async fn run(&mut self, task: String) -> Result<String, StartError> {
        // Again, because reading the task from stdin can take a while.
        self.started = Instant::now();
        // A local value, so that it is dropped if a signal stops this function. That stops the servers.
        let servers = Servers::start(&self.config, &self.tokens, self.secrets.clone()).await?;
        let result = self.work(task, &servers).await;
        servers.stop().await;
        result.map_err(StartError::Failed)
    }

    /// Asks the model, runs its tool calls, adds the results, and repeats until the model has given a complete
    /// answer without a tool call.
    async fn work(&mut self, task: String, servers: &Servers) -> Result<String, String> {
        for warning in &self.warnings {
            output::warning(warning);
        }
        let mut messages = vec![
            Message::System {
                content: format!("{}{}", self.config.system_prompt, self.skills_prompt),
            },
            Message::User { content: task },
        ];
        let definitions = self.tools.definitions(servers);

        // The parts of a cut-off answer.
        let mut text = String::new();

        while self.steps < self.config.max_steps {
            // The file tools block our only thread, so the HTTP client can't see if the server closed the
            // connection meanwhile. This lets the runtime look at the network. Then the client notices it
            // before it sends the request, and takes a new connection without an error.
            tokio::task::yield_now().await;
            let answer = self.model.ask(&messages, &definitions).await?;
            self.steps += 1;
            self.usage.prompt_tokens += answer.usage.prompt_tokens;
            self.usage.completion_tokens += answer.usage.completion_tokens;

            if answer.finish == Finish::Filtered {
                return Err("the model's answer was stopped by a content filter".into());
            }
            let cut_off = answer.finish == Finish::CutOff;
            if !answer.tool_calls.is_empty() {
                // The text before a tool call isn't a part of the final answer.
                text.clear();
                let results = self.run_tools(servers, &answer.tool_calls, cut_off).await;
                messages.push(Message::Assistant {
                    content: answer.content,
                    reasoning: answer.reasoning,
                    tool_calls: answer.tool_calls.into_iter().map(for_history).collect(),
                });
                messages.extend(results);
                continue;
            }

            let part = answer.content.unwrap_or_default();
            // Also after a cut-off part, because we can't know whether that part was the whole answer.
            if part.trim().is_empty() {
                return Err(if cut_off {
                    "the model reached its output limit without an answer".into()
                } else {
                    "the model's answer is empty".into()
                });
            }
            text.push_str(&part);
            if !cut_off {
                return Ok(text);
            }
            let request = if part.ends_with([' ', '\n']) {
                CONTINUE
            } else {
                CONTINUE_NEXT_CHARACTER
            };
            messages.push(Message::Assistant {
                content: Some(part),
                reasoning: answer.reasoning,
                tool_calls: Vec::new(),
            });
            messages.push(Message::User {
                content: request.into(),
            });
        }
        Err(format!("stopped after {} steps", self.steps))
    }

    /// Runs all tool calls of one answer, in order, and prints a line about each. If the answer was cut off,
    /// it runs none of them, because the last one could be incomplete, and others could be missing.
    async fn run_tools(
        &self,
        servers: &Servers,
        calls: &[ToolCall],
        cut_off: bool,
    ) -> Vec<Message> {
        let mut results = Vec::new();
        for call in calls {
            let started = Instant::now();
            let name = &call.function.name;
            let result = if cut_off {
                self.tools.cut_off(name)
            } else {
                self.tools
                    .run(servers, name, &call.function.arguments)
                    .await
            };
            // Not eprintln, because it panics if nobody reads stderr any more.
            let _ = writeln!(
                std::io::stderr(),
                "step={} tool={} seconds={:.2} bytes={} status={}",
                self.steps,
                printable(name),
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
