//! The settings of the agent, from one TOML file.

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use serde::Deserialize;

/// All settings. The names of the fields are the keys in the file, see "Names of the settings" in
/// SPEC.md.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
#[allow(dead_code, reason = "later PRs read the other fields")]
pub struct Config {
    pub system_prompt: String,
    #[serde(default)]
    pub allowed_tools: Vec<String>,
    #[serde(default = "default_workspace")]
    pub workspace: PathBuf,
    pub skills_dir: Option<PathBuf>,
    #[serde(default = "default_max_steps")]
    pub max_steps: u32,
    #[serde(default = "default_tool_timeout")]
    pub exec_timeout_seconds: u64,
    #[serde(default = "default_tool_timeout")]
    pub mcp_timeout_seconds: u64,
    #[serde(default = "default_max_result_bytes")]
    pub max_result_bytes: usize,
    pub model: Model,
    /// The MCP servers by name. A BTreeMap is sorted, so the first error is always the same one.
    #[serde(default)]
    pub mcp: BTreeMap<String, McpServer>,
}

/// The table `[model]`.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
#[allow(dead_code, reason = "later PRs read the other fields")]
pub struct Model {
    pub base_url: String,
    pub name: String,
    #[serde(default = "default_model_timeout")]
    pub timeout_seconds: u64,
    #[serde(default = "default_max_retries")]
    pub max_retries: u32,
}

/// A table `[mcp.<server>]`.
#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
#[allow(dead_code, reason = "later PRs read the other fields")]
pub struct McpServer {
    pub url: Option<String>,
    pub command: Option<Vec<String>>,
    pub token_env: Option<String>,
}

impl Config {
    /// Checks what the types of the fields can't express.
    fn check(&self) -> Result<(), String> {
        let texts = [
            ("system_prompt", &self.system_prompt),
            ("model.base_url", &self.model.base_url),
            ("model.name", &self.model.name),
        ];
        for (key, text) in texts {
            if text.trim().is_empty() {
                return Err(format!("{key} is empty"));
            }
        }
        check_base_url(&self.model.base_url)?;
        // model.max_retries isn't here, because 0 is useful there: no retries.
        let limits = [
            ("max_steps", u64::from(self.max_steps)),
            ("exec_timeout_seconds", self.exec_timeout_seconds),
            ("mcp_timeout_seconds", self.mcp_timeout_seconds),
            ("model.timeout_seconds", self.model.timeout_seconds),
        ];
        for (key, limit) in limits {
            if limit == 0 {
                return Err(format!("{key} must be at least 1"));
            }
        }
        if self.max_result_bytes < MIN_RESULT_BYTES {
            return Err(format!(
                "max_result_bytes must be at least {MIN_RESULT_BYTES}"
            ));
        }
        for (name, server) in &self.mcp {
            check_server(name, server)?;
        }
        for tool in &self.allowed_tools {
            self.check_tool(tool)?;
        }
        Ok(())
    }

    /// Checks one name in `allowed_tools`. These names can exist:
    ///
    /// - the built-in tools `exec`, `read_file` and `write_file`
    /// - `<server>__<tool>`, if `self.mcp` has the server and the tool's name isn't empty. Whether the
    ///   server really has this tool is only known after its start.
    ///
    /// The error has `allowed_tools` and the name in it.
    fn check_tool(&self, tool: &str) -> Result<(), String> {
        if matches!(tool, "exec" | "read_file" | "write_file") {
            return Ok(());
        }
        // The first "__" ends the server's name, because that name can't have an underscore.
        match tool.split_once("__") {
            Some((server, _)) if !server.is_empty() && !self.mcp.contains_key(server) => {
                Err(format!(
                    "allowed_tools: {tool} needs the MCP server {server}, but there is no [mcp.{server}]"
                ))
            }
            Some((server, name)) if !server.is_empty() && !name.is_empty() => Ok(()),
            _ => Err(format!("allowed_tools: unknown tool \"{tool}\"")),
        }
    }
}

/// Checks the form of the model's address. The error never shows it, because it could have a password.
fn check_base_url(text: &str) -> Result<(), String> {
    let problem = match reqwest::Url::parse(text) {
        Err(error) => error.to_string(),
        // "localhost:8000" is valid, but with the scheme "localhost".
        Ok(url) if !matches!(url.scheme(), "http" | "https") => {
            "it must start with http:// or https://".into()
        }
        Ok(url) if !url.username().is_empty() || url.password().is_some() => {
            "it can't have a user or password".into()
        }
        Ok(url) if url.query().is_some() || url.fragment().is_some() => {
            "it can't have a ? or #".into()
        }
        Ok(_) => return Ok(()),
    };
    Err(format!("model.base_url: {problem}"))
}

/// Checks one MCP server:
///
/// - Its name has at least one character, and only ASCII letters, digits and hyphens.
/// - It has either `url` or `command`, not both and not neither.
/// - The one that it has isn't empty. A command needs a program, so its first text isn't empty.
///
/// The error has `mcp` and the name in it.
fn check_server(name: &str, server: &McpServer) -> Result<(), String> {
    let allowed = |c: char| c.is_ascii_alphanumeric() || c == '-';
    if name.is_empty() || !name.chars().all(allowed) {
        return Err(format!(
            "mcp: the server name \"{name}\" can have only letters, digits and hyphens"
        ));
    }
    match (&server.url, &server.command) {
        (Some(_), Some(_)) => Err(format!("mcp.{name} has both url and command")),
        (None, None) => Err(format!("mcp.{name} needs either url or command")),
        (Some(url), None) if url.trim().is_empty() => Err(format!("mcp.{name}.url is empty")),
        (None, Some(command))
            if command
                .first()
                .is_none_or(|program| program.trim().is_empty()) =>
        {
            Err(format!("mcp.{name}.command has no program"))
        }
        _ => Ok(()),
    }
}

/// Settings of parts that don't exist yet. Each PR that adds a part removes its keys, and the last
/// one removes this list.
const NOT_SUPPORTED_YET: &[&str] = &[
    "skills_dir",
    "exec_timeout_seconds",
    "mcp_timeout_seconds",
    "model.max_retries",
    "mcp",
];

/// Built-in tools that don't exist yet.
const TOOLS_NOT_SUPPORTED_YET: &[&str] = &["exec", "read_file"];

/// The smallest limit for results. The markers at the end of a result need some of it.
const MIN_RESULT_BYTES: usize = 256;

/// Refuses settings that this version would have to ignore.
fn check_supported(config: &Config, text: &str) -> Result<(), String> {
    // Config can't show whether a value was in the file or is a default, so look at the plain TOML.
    let table: toml::Table = toml::from_str(text).map_err(|error| describe(&error, text))?;
    let root = toml::Value::Table(table);
    for key in NOT_SUPPORTED_YET {
        // "model.max_retries": first look for "model", then for "max_retries" inside it.
        let value = key
            .split('.')
            .try_fold(&root, |value, part| value.get(part));
        if value.is_some() {
            return Err(format!("{key} isn't supported yet"));
        }
    }
    for tool in TOOLS_NOT_SUPPORTED_YET {
        if config.allowed_tools.iter().any(|allowed| allowed == tool) {
            return Err(format!("allowed_tools: {tool} isn't supported yet"));
        }
    }
    Ok(())
}

// serde needs a function for each default that isn't the type's own one, such as an empty list.
fn default_workspace() -> PathBuf {
    ".".into()
}
fn default_max_steps() -> u32 {
    40
}
fn default_tool_timeout() -> u64 {
    120
}
fn default_max_result_bytes() -> usize {
    32 * 1024
}
fn default_model_timeout() -> u64 {
    300
}
fn default_max_retries() -> u32 {
    5
}

/// Reads the settings from a file. Errors start with the path.
pub fn load(path: &Path) -> Result<Config, String> {
    let in_file = |message| format!("{}: {message}", path.display());
    let text = std::fs::read_to_string(path).map_err(|error| in_file(error.to_string()))?;
    let config = parse(&text).map_err(in_file)?;
    config.check().map_err(in_file)?;
    // Last, so that a wrong value is reported as wrong, and not as unsupported.
    check_supported(&config, &text).map_err(in_file)?;
    Ok(config)
}

/// Turns the text of a settings file into settings.
fn parse(text: &str) -> Result<Config, String> {
    toml::from_str(text).map_err(|error| describe(&error, text))
}

/// Describes an error in the TOML text, with its line if it is known.
///
/// Someone could put a secret into the file, and stderr often ends up in a log. So the description has
/// the names of unknown keys, but never a value.
fn describe(error: &toml::de::Error, text: &str) -> String {
    // Not error.to_string(), because it quotes the line from the file.
    let message = without_value(error.message());
    match error.span() {
        // A missing key at the top level has the empty span 0..0, so there is no line to show.
        Some(span) if span.end > 0 => {
            let before = text.bytes().take(span.start);
            let line = 1 + before.filter(|byte| *byte == b'\n').count();
            format!("line {line}: {message}")
        }
        _ => message,
    }
}

/// Removes the value from a message of serde about a wrong type or value. For example,
/// `invalid type: string "abc", expected u32` becomes `invalid type: string, expected u32`.
fn without_value(message: &str) -> String {
    if !message.starts_with("invalid type") && !message.starts_with("invalid value") {
        return message.to_string();
    }
    // The last "expected", because the value itself could have this word in it.
    let (found, expected) = message
        .rsplit_once(", expected ")
        .unwrap_or((message, "another value"));
    // serde puts values in quotes or backticks.
    let kind = found
        .split(['"', '`'])
        .next()
        .unwrap_or_default()
        .trim_end();
    format!("{kind}, expected {expected}")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn defaults_match_the_specification() {
        let config = parse(
            r#"
            system_prompt = "You answer questions."
            [model]
            base_url = "http://localhost:8000/v1"
            name = "my-model"
            "#,
        )
        .unwrap();

        assert!(config.allowed_tools.is_empty());
        assert_eq!(config.workspace, Path::new("."));
        assert_eq!(config.skills_dir, None);
        assert_eq!(config.max_steps, 40);
        assert_eq!(config.exec_timeout_seconds, 120);
        assert_eq!(config.mcp_timeout_seconds, 120);
        assert_eq!(config.max_result_bytes, 32 * 1024);
        assert_eq!(config.model.timeout_seconds, 300);
        assert_eq!(config.model.max_retries, 5);
        assert!(config.mcp.is_empty());
    }

    #[test]
    fn reads_every_key() {
        let config = parse(
            r#"
            system_prompt = "You answer questions about contracts."
            allowed_tools = ["exec", "crm__find_customer"]
            workspace = "work"
            skills_dir = "skills"
            max_steps = 1
            exec_timeout_seconds = 2
            mcp_timeout_seconds = 3
            max_result_bytes = 4
            [model]
            base_url = "http://localhost:8000/v1"
            name = "my-model"
            timeout_seconds = 5
            max_retries = 6
            [mcp.crm]
            url = "http://localhost:9000/mcp"
            token_env = "CRM_TOKEN"
            [mcp.files]
            command = ["files-server", "--stdio"]
            "#,
        )
        .unwrap();

        assert_eq!(
            config.system_prompt,
            "You answer questions about contracts."
        );
        assert_eq!(config.allowed_tools, ["exec", "crm__find_customer"]);
        assert_eq!(config.workspace, Path::new("work"));
        assert_eq!(config.skills_dir.as_deref(), Some(Path::new("skills")));
        assert_eq!(config.max_steps, 1);
        assert_eq!(config.exec_timeout_seconds, 2);
        assert_eq!(config.mcp_timeout_seconds, 3);
        assert_eq!(config.max_result_bytes, 4);
        assert_eq!(config.model.base_url, "http://localhost:8000/v1");
        assert_eq!(config.model.name, "my-model");
        assert_eq!(config.model.timeout_seconds, 5);
        assert_eq!(config.model.max_retries, 6);

        let crm = &config.mcp["crm"];
        assert_eq!(crm.url.as_deref(), Some("http://localhost:9000/mcp"));
        assert_eq!(crm.token_env.as_deref(), Some("CRM_TOKEN"));
        let files = &config.mcp["files"];
        assert_eq!(
            files.command.as_deref(),
            Some(&["files-server".into(), "--stdio".into()][..])
        );
    }
}
