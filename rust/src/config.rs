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
    parse(&text).map_err(in_file)
}

/// Turns the text of a settings file into settings.
fn parse(text: &str) -> Result<Config, String> {
    toml::from_str(text).map_err(|error| describe(&error, text))
}

/// Describes an error in the TOML text, with its line if it is known.
fn describe(error: &toml::de::Error, text: &str) -> String {
    // Not error.to_string(): it quotes the line from the file. If someone puts an API key there, the
    // key would be on stderr.
    let message = error.message();
    match error.span() {
        // A missing key at the top level has the empty span 0..0, so there is no line to show.
        Some(span) if span.end > 0 => {
            let before = text.bytes().take(span.start);
            let line = 1 + before.filter(|byte| *byte == b'\n').count();
            format!("line {line}: {message}")
        }
        _ => message.to_string(),
    }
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
