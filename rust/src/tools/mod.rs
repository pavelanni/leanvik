//! The tools of the agent: which ones the model can use, and how it calls them.

mod exec;
mod files;

use std::path::PathBuf;
use std::time::Duration;

use serde::de::DeserializeOwned;
use serde_json::{Map, Value, json};

use crate::config::Config;
use crate::mcp::Servers;
use crate::skills::Skills;

pub use files::check_regular;

/// The last line of a result with a missing part.
pub const TRUNCATED: &str = "[truncated]";
/// How many characters of broken arguments the model gets back.
const MAX_ARGUMENT_CHARS: usize = 200;

/// What the model gets back from a tool call.
pub struct ToolResult {
    pub text: String,
    pub failed: bool,
}

/// The tools that the settings allow.
pub struct Tools {
    allowed: Vec<String>,
    /// The canonical path: absolute and without symbolic links.
    workspace: PathBuf,
    /// A second folder that `read_file` can read, also a canonical path.
    skills: Option<PathBuf>,
    max_result_bytes: usize,
    exec_timeout: Duration,
    /// The environment variables that commands don't get.
    secret_variables: Vec<String>,
}

impl Tools {
    pub fn new(config: &Config, skills: Option<&Skills>) -> Result<Tools, String> {
        let workspace = config
            .workspace
            .canonicalize()
            .map_err(|error| format!("workspace: {error}"))?;
        if !workspace.is_dir() {
            return Err("workspace: not a folder".into());
        }
        Ok(Tools {
            allowed: config.allowed_tools.clone(),
            workspace,
            skills: skills.map(|skills| skills.folder.clone()),
            max_result_bytes: config.max_result_bytes,
            exec_timeout: Duration::from_secs(config.exec_timeout_seconds),
            secret_variables: config.secret_variables().map(String::from).collect(),
        })
    }

    /// Describes the allowed tools for the model.
    pub fn definitions(&self, servers: &Servers) -> Vec<Value> {
        let exec = exec::definition(self.exec_timeout);
        let mut definitions = Vec::new();
        for (name, description, parameters) in [exec]
            .into_iter()
            .chain(files::definitions(self.skills.is_some()))
        {
            if self.is_allowed(name) {
                definitions.push(json!({
                    "type": "function",
                    "function": {
                        "name": name,
                        "description": description,
                        "parameters": parameters,
                    },
                }));
            }
        }
        definitions.extend_from_slice(servers.definitions());
        definitions
    }

    /// Runs one tool call. Everything that goes wrong becomes a result, so that the model can react.
    pub async fn run(&self, servers: &Servers, name: &str, arguments: &str) -> ToolResult {
        let (text, failed) = match self.call(servers, name, arguments).await {
            Ok(text) => (text, false),
            Err(message) => (format!("error: {message}"), true),
        };
        ToolResult {
            text: limit(text, self.max_result_bytes),
            failed,
        }
    }

    /// The result of a call that doesn't run, because the model reached its output limit while it wrote the
    /// answer.
    pub fn cut_off(&self, name: &str) -> ToolResult {
        let mut text = "error: this call didn't run, because your answer was cut off at the output limit. Try again with a shorter call.".to_string();
        // write_file replaces the file, so without exec there is no way to add to it.
        if name == "write_file" && self.is_allowed("exec") {
            text.push_str(
                " For a large file, write a first part, then add the rest in smaller steps with exec.",
            );
        }
        ToolResult {
            text: limit(text, self.max_result_bytes),
            failed: true,
        }
    }

    async fn call(&self, servers: &Servers, name: &str, arguments: &str) -> Result<String, String> {
        // The model can ask for a tool that we didn't offer, so check it again here.
        if !self.is_allowed(name) {
            let allowed = match self.allowed.join(", ") {
                names if names.is_empty() => "none".into(),
                names => names,
            };
            return Err(format!(
                "this tool doesn't exist or isn't allowed (allowed tools: {allowed}): {name}"
            ));
        }
        match name {
            "exec" => {
                exec::exec(
                    &self.workspace,
                    parse(arguments)?,
                    &self.secret_variables,
                    self.exec_timeout,
                    self.max_result_bytes,
                )
                .await
            }
            "read_file" => files::read_file(
                &self.workspace,
                self.skills.as_deref(),
                parse(arguments)?,
                self.max_result_bytes,
            ),
            "write_file" => {
                files::write_file(&self.workspace, self.skills.as_deref(), parse(arguments)?)
            }
            // The settings allow no other names without "__".
            _ => {
                let (server, tool) = name.split_once("__").unwrap_or((name, ""));
                servers
                    .call(
                        server,
                        tool,
                        parse_object(arguments)?,
                        self.max_result_bytes,
                    )
                    .await
            }
        }
    }

    fn is_allowed(&self, name: &str) -> bool {
        self.allowed.iter().any(|allowed| allowed == name)
    }
}

/// Turns the arguments of a tool call into the type that the tool needs.
fn parse<T: DeserializeOwned>(arguments: &str) -> Result<T, String> {
    // In two steps, because serde would also accept a list with the values in the right order.
    let object = parse_object(arguments)?;
    serde_json::from_value(Value::Object(object)).map_err(|error| format!("arguments: {error}"))
}

/// Parses the arguments of a tool call. They have to be a JSON object.
pub fn parse_object(arguments: &str) -> Result<Map<String, Value>, String> {
    serde_json::from_str(arguments).map_err(|error| {
        let start: String = arguments.chars().take(MAX_ARGUMENT_CHARS).collect();
        format!("the arguments aren't a JSON object: {error}. They start with: {start}")
    })
}

/// Cuts a text that is larger than `max` bytes, and adds a marker as the last line. The marker is part of
/// the limit.
fn limit(mut text: String, max: usize) -> String {
    if text.len() <= max {
        return text;
    }
    let room = max.saturating_sub(TRUNCATED.len() + 1);
    // Not in the middle of a character of several bytes.
    text.truncate(text.floor_char_boundary(room));
    text.push('\n');
    text.push_str(TRUNCATED);
    text
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn limit_keeps_what_fits() {
        assert_eq!(limit("abc".into(), 20), "abc");
        assert_eq!(limit("a".repeat(20), 20), "a".repeat(20));
    }

    #[test]
    fn limit_counts_the_marker() {
        assert_eq!(limit("a".repeat(21), 20), "aaaaaaaa\n[truncated]");
    }

    #[test]
    fn limit_cuts_before_a_character() {
        // Each "é" has 2 bytes, so byte 8 is in the middle of one.
        let text = format!("a{}", "é".repeat(20));
        assert_eq!(limit(text, 20), "aééé\n[truncated]");
    }
}
