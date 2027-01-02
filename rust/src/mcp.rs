//! The MCP servers: how the agent starts them, calls their tools, and stops them.

use std::cell::RefCell;
use std::collections::{BTreeMap, BTreeSet};
use std::pin::Pin;
use std::process::Stdio;
use std::rc::Rc;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::task::{Context, Poll, ready};
use std::time::Duration;

use reqwest::header::HeaderValue;
use reqwest::redirect::Policy;
use rmcp::model::{
    CallToolRequestParams, CallToolResponse, CallToolResult, ClientCapabilities, ClientConfig,
    ContentBlock, Implementation, PaginatedRequestParams, ProtocolVersion, ResourceContents, Tool,
};
use rmcp::service::{
    ClientCacheConfig, ClientInitializeError, ClientLifecycleMode, ClientServiceExt,
    RunningService, ServiceError,
};
use rmcp::transport::DynamicTransportError;
use rmcp::transport::StreamableHttpClientTransport;
use rmcp::transport::async_rw::AsyncRwTransport;
use rmcp::transport::common::client_side_sse::NeverRetry;
use rmcp::transport::streamable_http_client::{
    StreamableHttpClientTransportConfig, StreamableHttpError,
};
use serde_json::{Map, Value, json};
use tokio::io::{AsyncRead, ReadBuf};
use tokio::process::{Child, ChildStdout, Command};
use tokio::time::timeout;

use crate::config::{Config, McpServer};
use crate::group::Group;
use crate::model::describe;
use crate::secrets::{self, Secrets};
use crate::tools::TRUNCATED;

/// The largest answer, in bytes. We stop reading above it.
const MAX_ANSWER_BYTES: usize = 16 << 20;
const TOO_LARGE: &str = "the answer is larger than 16 MiB";
/// What we ask an old server for. The newest version of all has no handshake any more.
const OLD_VERSION: ProtocolVersion = ProtocolVersion::LATEST_WITH_INITIALIZE;
/// How long the servers have to end after we closed their stdin.
const STOP_GRACE: Duration = Duration::from_secs(1);

/// Why the task can't start.
pub enum StartError {
    /// Wrong settings: exit code 2.
    Settings(String),
    /// The task failed: exit code 1.
    Failed(String),
}

/// Reads the tokens of all servers that will start, by the name of the server.
pub fn tokens(config: &Config) -> Result<BTreeMap<String, String>, String> {
    let mut tokens = BTreeMap::new();
    for (name, server) in &config.mcp {
        let Some(variable) = &server.token_env else {
            continue;
        };
        if config.tools_of(name).is_empty() {
            continue;
        }
        let setting = format!("mcp.{name}.token_env");
        if variable.is_empty() {
            return Err(format!("{setting} is empty"));
        }
        let problem = |text| format!("{setting}: {variable} {text}");
        let token = secrets::read(variable)
            .map_err(|error| format!("{setting}: {error}"))?
            .ok_or_else(|| problem("isn't set or empty"))?;
        if server.url.is_some() && HeaderValue::from_str(&token).is_err() {
            return Err(problem("has a character that can't be in a header"));
        }
        tokens.insert(name.clone(), token);
    }
    Ok(tokens)
}

/// The servers that run. Dropping them stops the ones that are programs at once.
pub struct Servers {
    by_name: BTreeMap<String, Server>,
    /// The allowed tools, as the model gets them.
    definitions: Vec<Value>,
    time_limit: Duration,
    secrets: Rc<Secrets>,
}

struct Server {
    service: RunningService<rmcp::RoleClient, ClientConfig>,
    /// None for a server with HTTP, and after we stopped the program.
    program: RefCell<Option<Program>>,
    is_program: bool,
}

/// A server with stdio.
struct Program {
    /// Nobody waits for it before the end. Until then, the system can't give its ID to another program.
    child: Child,
    /// Only for its Drop.
    _group: Group,
    /// It sent more than `MAX_ANSWER_BYTES`.
    too_large: Arc<AtomicBool>,
}

impl Servers {
    /// Starts the servers that have an allowed tool, one after the other. `tokens` is the result of the function with
    /// this name.
    pub async fn start(
        config: &Config,
        tokens: &BTreeMap<String, String>,
        secrets: Rc<Secrets>,
    ) -> Result<Servers, StartError> {
        let mut servers = Servers {
            by_name: BTreeMap::new(),
            definitions: Vec::new(),
            time_limit: Duration::from_secs(config.mcp_timeout_seconds),
            secrets,
        };
        for (name, settings) in &config.mcp {
            let wanted = config.tools_of(name);
            if wanted.is_empty() {
                continue;
            }
            let token = tokens.get(name).map(String::as_str);
            if let Err(error) = servers.add(config, name, settings, token, &wanted).await {
                servers.stop().await;
                return Err(error);
            }
        }
        Ok(servers)
    }

    /// Starts one server and reads its list of tools.
    async fn add(
        &mut self,
        config: &Config,
        name: &str,
        settings: &McpServer,
        token: Option<&str>,
        wanted: &BTreeSet<&str>,
    ) -> Result<(), StartError> {
        let started = timeout(self.time_limit, async {
            let server = connect(config, settings, token).await?;
            match server.list_tools(wanted).await {
                Ok(tools) => Ok((server, tools)),
                Err(error) => Err(server.describe_error(error)),
            }
        });
        let (server, tools) = started
            .await
            .unwrap_or_else(|_| Err(no_answer(self.time_limit)))
            .map_err(|message| {
                StartError::Failed(self.secrets.clean(&format!("MCP server {name}: {message}")))
            })?;
        self.by_name.insert(name.into(), server);

        let mut missing = Vec::new();
        for short in wanted {
            let full = format!("{name}__{short}");
            let Some(tool) = tools.get(*short) else {
                missing.push(full);
                continue;
            };
            let mut function = json!({"name": full, "parameters": tool.input_schema});
            if let Some(description) = &tool.description {
                function["description"] = json!(description);
            }
            self.definitions
                .push(json!({"type": "function", "function": function}));
        }
        if !missing.is_empty() {
            return Err(StartError::Settings(format!(
                "allowed_tools: the MCP server {name} doesn't have {}",
                missing.join(", ")
            )));
        }
        Ok(())
    }

    /// Describes the allowed tools for the model.
    pub fn definitions(&self) -> &[Value] {
        &self.definitions
    }

    /// Calls a tool once. The text of an error ends soon after `max` bytes. We never repeat a call, because the first
    /// one may have run.
    pub async fn call(
        &self,
        server: &str,
        tool: &str,
        arguments: Map<String, Value>,
        max: usize,
    ) -> Result<String, String> {
        let server = self
            .by_name
            .get(server)
            .ok_or_else(|| format!("the MCP server {server} doesn't run"))?;
        let params = CallToolRequestParams::new(tool.to_string()).with_arguments(arguments);
        let result = match timeout(self.time_limit, server.service.call_tool_once(params)).await {
            Ok(Ok(CallToolResponse::Complete(result))) => text_of(result),
            Ok(Ok(_)) => Err("the server needs something else first, such as input from a person. This agent can't give it".into()),
            Ok(Err(error)) => Err(server.describe_error(error)),
            Err(_) => Err(no_answer(self.time_limit)),
        };
        result.map_err(|message| match self.secrets.hide(&message, max) {
            (text, false) => text,
            // Hiding can make the text shorter than the limit, so the caller can't see that something is missing.
            (text, true) => format!("{text}\n{TRUNCATED}"),
        })
    }

    /// Stops all servers. A program can end by itself after we closed its stdin, but not for long.
    pub async fn stop(mut self) {
        // All at the same time, so that they share the time.
        for server in self.by_name.values() {
            server.service.cancellation_token().cancel();
        }
        let _ = timeout(STOP_GRACE, async {
            for server in self.by_name.values_mut() {
                let _ = server.service.close().await;
                // Stops the rest of the group right after the wait, because then its ID is free.
                if let Some(mut program) = server.program.take() {
                    let _ = program.child.wait().await;
                }
            }
        })
        .await;
        // Dropping the groups stops what is left.
    }
}

impl Server {
    /// Reads the list of tools and returns the ones that we want, by name. The library has a function for all pages, but
    /// it keeps all tools, and stops after 64 pages.
    async fn list_tools(
        &self,
        wanted: &BTreeSet<&str>,
    ) -> Result<BTreeMap<String, Tool>, ServiceError> {
        // We need the list only once.
        let no_cache = ClientCacheConfig::disabled();
        self.service.set_response_cache_config(no_cache).await;
        let mut tools = BTreeMap::new();
        let mut page = PaginatedRequestParams::default();
        loop {
            let result = self.service.list_tools(Some(page)).await?;
            for tool in result.tools {
                if wanted.contains(&*tool.name) {
                    tools.entry(tool.name.to_string()).or_insert(tool);
                }
            }
            if result.next_cursor.is_none() {
                return Ok(tools);
            }
            page = PaginatedRequestParams::default().with_cursor(result.next_cursor);
        }
    }

    /// Describes why a request failed. After an answer that is too large, it also stops the program, because the next
    /// answer comes only after the rest of this one.
    fn describe_error(&self, error: ServiceError) -> String {
        let mut program = self.program.borrow_mut();
        if program.as_ref().is_some_and(Program::sent_too_much) {
            *program = None;
            return format!("{TOO_LARGE}, so the agent stopped this server");
        }
        match error {
            ServiceError::McpError(error) => error.message.into_owned(),
            ServiceError::TransportSend(error) if !self.is_program => describe_transport(error),
            ServiceError::TransportSend(_) | ServiceError::TransportClosed if self.is_program => {
                "the server doesn't run any more".into()
            }
            // The library reports both in the same way.
            ServiceError::TransportClosed => {
                format!("the connection ended before the answer was complete, or {TOO_LARGE}")
            }
            error => error.to_string(),
        }
    }
}

impl Program {
    fn sent_too_much(&self) -> bool {
        self.too_large.load(Ordering::Relaxed)
    }
}

/// Connects to a server. The library first asks for the newest version of the protocol, and can also use an old one.
/// But it gives up if the server has a list of only old versions. Then we connect again and ask for an old one. No tool
/// has run by then.
async fn connect(
    config: &Config,
    settings: &McpServer,
    token: Option<&str>,
) -> Result<Server, String> {
    let newest = ClientLifecycleMode::Auto {
        preferred_versions: vec![ProtocolVersion::V_2026_07_28],
        legacy_version: Some(OLD_VERSION),
    };
    let result = match connect_once(config, settings, token, newest).await? {
        Err(ClientInitializeError::NoCompatibleProtocolVersion { .. }) => {
            connect_once(config, settings, token, ClientLifecycleMode::Initialize).await?
        }
        result => result,
    };
    result.map_err(describe_start)
}

/// Connects to a server in one way. The outer error is a text that is already complete.
async fn connect_once(
    config: &Config,
    settings: &McpServer,
    token: Option<&str>,
    mode: ClientLifecycleMode,
) -> Result<Result<Server, ClientInitializeError>, String> {
    let info = ClientConfig::new(
        ClientCapabilities::default(),
        Implementation::new("leanvik", env!("CARGO_PKG_VERSION")),
    )
    .with_protocol_version(OLD_VERSION);
    if let Some(url) = &settings.url {
        let http = reqwest::Client::builder()
            // A redirect could send the token to another server.
            .redirect(Policy::none())
            .build()
            .map_err(describe)?;
        let mut options = StreamableHttpClientTransportConfig::with_uri(url.trim())
            // This would repeat a call.
            .reinit_on_expired_session(false)
            .max_sse_event_size(MAX_ANSWER_BYTES)
            .max_json_response_size(MAX_ANSWER_BYTES)
            .max_error_response_size(MAX_ANSWER_BYTES);
        // Otherwise, the library connects again and again in the background.
        options.retry_config = Arc::new(NeverRetry::default());
        options.auth_header = token.map(String::from);
        let transport = StreamableHttpClientTransport::with_client(http, options);
        let service = info.serve_with_lifecycle(transport, mode).await;
        return Ok(service.map(|service| Server {
            service,
            program: RefCell::new(None),
            is_program: false,
        }));
    }

    let (program, transport) = start_program(config, settings, token)?;
    match info.serve_with_lifecycle(transport, mode).await {
        Ok(service) => Ok(Ok(Server {
            service,
            program: RefCell::new(Some(program)),
            is_program: true,
        })),
        Err(_) if program.sent_too_much() => Err(TOO_LARGE.into()),
        Err(
            ClientInitializeError::ConnectionClosed(_)
            | ClientInitializeError::TransportError { .. },
        ) => Err("the program ended before it was ready".into()),
        Err(error) => Ok(Err(error)),
    }
}

type ProgramTransport = AsyncRwTransport<rmcp::RoleClient, Limited, tokio::process::ChildStdin>;

/// Starts a server with stdio. Not with the library's own function: it reads an answer that is too large up to its end,
/// and needs several seconds to stop a program.
fn start_program(
    config: &Config,
    settings: &McpServer,
    token: Option<&str>,
) -> Result<(Program, ProgramTransport), String> {
    let (name, arguments) = settings
        .command
        .as_deref()
        .and_then(<[String]>::split_first)
        .ok_or("it has no command")?;
    let mut command = Command::new(name);
    command
        .args(arguments)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        // It could have secrets.
        .stderr(Stdio::null());
    for variable in config.secret_variables() {
        command.env_remove(variable);
    }
    if let (Some(variable), Some(token)) = (&settings.token_env, token) {
        command.env(variable, token);
    }
    let (mut child, group) = Group::spawn(&mut command).map_err(|error| match error.kind() {
        std::io::ErrorKind::NotFound => "the program doesn't exist".into(),
        _ => format!("starting the program: {error}"),
    })?;
    let (Some(stdin), Some(stdout)) = (child.stdin.take(), child.stdout.take()) else {
        return Err("the program has no stdin or stdout".into());
    };
    let too_large = Arc::new(AtomicBool::new(false));
    let stdout = Limited {
        stdout,
        line: 0,
        too_large: too_large.clone(),
    };
    // One byte more for the line break, so that our own limit always comes first.
    let transport = AsyncRwTransport::new(stdout, stdin).with_max_line_length(MAX_ANSWER_BYTES + 1);
    let program = Program {
        child,
        _group: group,
        too_large,
    };
    Ok((program, transport))
}

/// The output of a server with stdio, where each line is a message. It ends at the first line that is too large.
struct Limited {
    stdout: ChildStdout,
    /// The size of the current line so far.
    line: usize,
    too_large: Arc<AtomicBool>,
}

impl AsyncRead for Limited {
    fn poll_read(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
        buffer: &mut ReadBuf<'_>,
    ) -> Poll<std::io::Result<()>> {
        // Without new bytes, the reader sees the end of the output.
        if self.too_large.load(Ordering::Relaxed) {
            return Poll::Ready(Ok(()));
        }
        let before = buffer.filled().len();
        ready!(Pin::new(&mut self.stdout).poll_read(context, buffer))?;
        for part in buffer.filled()[before..].split_inclusive(|byte| *byte == b'\n') {
            let text = part.strip_suffix(b"\n").unwrap_or(part);
            self.line += text.len();
            if self.line > MAX_ANSWER_BYTES {
                self.too_large.store(true, Ordering::Relaxed);
                buffer.set_filled(before);
                break;
            }
            if text.len() < part.len() {
                self.line = 0;
            }
        }
        Poll::Ready(Ok(()))
    }
}

/// Turns the result of a tool into text. An error is a result that the server marked as one.
fn text_of(result: CallToolResult) -> Result<String, String> {
    let failed = result.is_error == Some(true);
    let text = match result.structured_content {
        Some(data) if result.content.is_empty() => data.to_string(),
        _ => {
            let parts: Vec<String> = result.content.into_iter().map(part_of).collect();
            parts.join("\n")
        }
    };
    if failed { Err(text) } else { Ok(text) }
}

fn part_of(part: ContentBlock) -> String {
    let kind = match part {
        ContentBlock::Text(text) => return text.text,
        ContentBlock::Resource(resource) => match resource.resource {
            ResourceContents::TextResourceContents { text, .. } => return text,
            _ => "resource",
        },
        ContentBlock::Image(_) => "image",
        ContentBlock::Audio(_) => "audio",
        ContentBlock::ResourceLink(_) => "link",
        // The library could get to know more kinds.
        _ => "resource",
    };
    format!("[not shown: {kind}]")
}

fn no_answer(limit: Duration) -> String {
    format!("no answer after {} seconds", limit.as_secs())
}

fn describe_start(error: ClientInitializeError) -> String {
    match error {
        ClientInitializeError::JsonRpcError(error) => error.message.into_owned(),
        ClientInitializeError::TransportError { error, .. } => describe_transport(error),
        // The first error only says that the server is an old one.
        ClientInitializeError::LegacyFallbackFailed { fallback, .. } => describe_start(*fallback),
        ClientInitializeError::NoCompatibleProtocolVersion { .. } => {
            "the server and this agent have no common version of the protocol".into()
        }
        error => error.to_string(),
    }
}

/// Describes an error of HTTP. Never with the address, because errors don't show values from the settings.
fn describe_transport(error: DynamicTransportError) -> String {
    match error
        .error
        .downcast::<StreamableHttpError<reqwest::Error>>()
    {
        Ok(error) => match *error {
            StreamableHttpError::Client(error) if error.is_builder() => {
                "its url isn't valid. It has to start with http:// or https://".into()
            }
            StreamableHttpError::Client(error) => describe(error),
            StreamableHttpError::ResponseBodyTooLarge { .. } => TOO_LARGE.into(),
            StreamableHttpError::AuthRequired(_) => "401 Unauthorized".into(),
            StreamableHttpError::InsufficientScope(_) => "403 Forbidden".into(),
            error => error.to_string(),
        },
        Err(error) => error.to_string(),
    }
}
