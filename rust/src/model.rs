//! Requests to the model server, with the OpenAI-compatible API for chat completions.

use std::error::Error;
use std::ffi::OsString;
use std::time::Duration;

use reqwest::header::{AUTHORIZATION, HeaderMap, HeaderValue};
use reqwest::redirect::Policy;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use crate::config;

/// How many characters of an error from the server we show.
const MAX_ERROR_CHARS: usize = 1000;
/// A shorter key is a dummy for a local server, such as "x". Hiding it would make errors unreadable.
const MIN_SECRET_BYTES: usize = 8;

/// One message of the conversation. The variant becomes the field `role`.
#[derive(Serialize)]
#[serde(tag = "role", rename_all = "lowercase")]
pub enum Message {
    System {
        content: String,
    },
    User {
        content: String,
    },
    Assistant {
        content: Option<String>,
        #[serde(skip_serializing_if = "Vec::is_empty")]
        tool_calls: Vec<ToolCall>,
    },
    /// The result of one tool call.
    Tool {
        tool_call_id: String,
        content: String,
    },
}

/// A tool call, complete enough to send it back in the history.
#[derive(Serialize)]
pub struct ToolCall {
    pub id: String,
    /// Always "function".
    #[serde(rename = "type")]
    pub kind: &'static str,
    pub function: FunctionCall,
}

#[derive(Serialize)]
pub struct FunctionCall {
    pub name: String,
    /// JSON as text. The model writes it, so it can be broken.
    pub arguments: String,
}

/// What the model answered.
pub struct Answer {
    pub content: Option<String>,
    pub tool_calls: Vec<ToolCall>,
    /// The model reached its output limit, so the answer isn't complete.
    pub cut_off: bool,
    pub usage: Usage,
}

/// How many tokens one request used.
#[derive(Default)]
pub struct Usage {
    pub prompt_tokens: u64,
    pub completion_tokens: u64,
}

// The parts of the server's answer that we need. serde ignores all other fields. Not every server follows
// the API exactly, so only the choices and the message are required.
#[derive(Deserialize)]
struct Response {
    choices: Vec<Choice>,
    /// A Value accepts everything, because a wrong number of tokens must not cost us the answer.
    #[serde(default)]
    usage: Value,
}
#[derive(Deserialize)]
struct Choice {
    message: ResponseMessage,
    finish_reason: Option<String>,
}
#[derive(Deserialize)]
struct ResponseMessage {
    content: Option<String>,
    // An Option, because some servers send null instead of leaving it out.
    tool_calls: Option<Vec<ResponseToolCall>>,
}
#[derive(Deserialize)]
struct ResponseToolCall {
    id: Option<String>,
    function: Option<ResponseFunction>,
}
#[derive(Default, Deserialize)]
struct ResponseFunction {
    name: Option<String>,
    arguments: Option<Value>,
}

impl ResponseToolCall {
    /// Fills in what the server left out, so that the model gets an error for its call and the task goes
    /// on. `new_id` is for a call without an ID.
    fn complete(self, new_id: String) -> ToolCall {
        let function = self.function.unwrap_or_default();
        ToolCall {
            id: self.id.filter(|id| !id.is_empty()).unwrap_or(new_id),
            kind: "function",
            function: FunctionCall {
                name: function.name.unwrap_or_default(),
                arguments: match function.arguments {
                    None => "{}".into(),
                    Some(Value::String(text)) => text,
                    // Some servers send the object itself instead of its text.
                    Some(value) => value.to_string(),
                },
            },
        }
    }
}

/// The connection to one model.
pub struct Client {
    http: reqwest::Client,
    url: String,
    model: String,
    /// Only to remove it from errors. The requests get it from `http`.
    api_key: Option<String>,
}

impl Client {
    pub fn new(settings: &config::Model, api_key: Option<OsString>) -> Result<Client, String> {
        // An empty variable is the usual way to say "no key".
        let api_key = api_key
            .map(OsString::into_string)
            .transpose()
            .map_err(|_| "LLM_API_KEY isn't valid UTF-8")?
            // HTTP drops spaces at the end anyway. Without them, we find the key in errors.
            .map(|key| key.trim_matches([' ', '\t']).to_string())
            .filter(|key| !key.is_empty());
        let mut headers = HeaderMap::new();
        if let Some(key) = &api_key {
            let mut value = HeaderValue::from_str(&format!("Bearer {key}"))
                .map_err(|_| "LLM_API_KEY has a character that can't be in a header")?;
            // Keeps the key out of debug output.
            value.set_sensitive(true);
            headers.insert(AUTHORIZATION, value);
        }
        let http = reqwest::Client::builder()
            .default_headers(headers)
            .timeout(Duration::from_secs(settings.timeout_seconds))
            // A redirect could send the messages to another server.
            .redirect(Policy::none())
            .build()
            .map_err(|error| format!("preparing requests to the model: {}", describe(error)))?;
        let base = settings.base_url.trim().trim_end_matches('/');
        Ok(Client {
            http,
            url: format!("{base}/chat/completions"),
            model: settings.name.clone(),
            api_key,
        })
    }

    /// Sends all messages and the definitions of the tools, and returns the model's answer.
    pub async fn ask(&self, messages: &[Message], tools: &[Value]) -> Result<Answer, String> {
        self.request(messages, tools)
            .await
            .map_err(|message| self.clean(format!("model server: {message}")))
    }

    async fn request(&self, messages: &[Message], tools: &[Value]) -> Result<Answer, String> {
        let mut body = json!({"model": self.model, "messages": messages});
        // Some servers refuse an empty list.
        if !tools.is_empty() {
            body["tools"] = tools.into();
        }
        let response = self
            .http
            .post(&self.url)
            .json(&body)
            .send()
            .await
            .map_err(describe)?;
        let status = response.status();
        let body = response.bytes().await.map_err(describe)?;
        if !status.is_success() {
            return Err(format!("{status}: {}", error_text(&body)));
        }

        let json: Value = serde_json::from_slice(&body)
            .map_err(|error| format!("the answer isn't JSON: {error}"))?;
        // Some servers send an error with status 200.
        if json.get("error").is_some_and(|error| !error.is_null()) {
            return Err(error_text(&body));
        }
        let response: Response = serde_json::from_value(json)
            .map_err(|error| format!("the answer has the wrong format: {error}"))?;
        let choice = response
            .choices
            .into_iter()
            .next()
            .ok_or("the answer has no choices")?;
        Ok(Answer {
            content: choice.message.content,
            tool_calls: choice
                .message
                .tool_calls
                .unwrap_or_default()
                .into_iter()
                .enumerate()
                // The number of messages grows with each step, so the ID is unique in the task.
                .map(|(index, call)| call.complete(format!("call_{}_{index}", messages.len())))
                .collect(),
            cut_off: choice.finish_reason.as_deref() == Some("length"),
            usage: Usage {
                prompt_tokens: response.usage["prompt_tokens"].as_u64().unwrap_or(0),
                completion_tokens: response.usage["completion_tokens"].as_u64().unwrap_or(0),
            },
        })
    }

    /// Prepares an error for stderr: without the API key, and not too long. Some servers repeat the key.
    fn clean(&self, mut message: String) -> String {
        // Before the cut, which could leave a part of the key.
        if let Some(key) = &self.api_key
            && key.len() >= MIN_SECRET_BYTES
        {
            message = message.replace(key, "[key]");
        }
        message.chars().take(MAX_ERROR_CHARS).collect()
    }
}

/// Finds the message in the body of an error: `error.message` if it is JSON in OpenAI's format, or else the
/// whole body.
fn error_text(body: &[u8]) -> String {
    match serde_json::from_slice::<Value>(body) {
        Ok(json) => match json["error"]["message"].as_str() {
            Some(message) => message.to_string(),
            // Not the original text: it could have the key in an escaped form, which we wouldn't find.
            None => json.to_string(),
        },
        Err(_) => String::from_utf8_lossy(body).into_owned(),
    }
}

/// Describes a failed request with all its causes, because reqwest's own text often has only "error
/// sending request". Without the address, because errors never show values from the settings.
fn describe(error: reqwest::Error) -> String {
    let error = error.without_url();
    let mut text = error.to_string();
    let mut source = error.source();
    while let Some(cause) = source {
        text.push_str(&format!(": {cause}"));
        source = cause.source();
    }
    text
}
