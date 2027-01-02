//! Requests to the model server, with the OpenAI-compatible API for chat completions.

use std::error::Error;
use std::ffi::OsString;
use std::time::Duration;

use reqwest::StatusCode;
use reqwest::header::{AUTHORIZATION, HeaderMap, HeaderValue, RETRY_AFTER};
use reqwest::redirect::Policy;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};

use crate::{config, output};

/// How many characters of an error from the server we show.
const MAX_ERROR_CHARS: usize = 1000;
/// The largest answer, in bytes. We stop reading above it.
const MAX_ANSWER_BYTES: usize = 16 << 20;
/// The largest error, in bytes. Hiding the key needs many times its size.
const MAX_ERROR_BYTES: usize = 64 << 10;
/// A shorter key is a dummy for a local server, such as "x". Hiding it would make errors unreadable.
const MIN_SECRET_BYTES: usize = 8;
/// The time limit for the connection alone. Without it, we couldn't tell a timeout before the request was
/// sent from one after it.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);
/// The longest wait before a retry, if the server doesn't ask for a longer one.
const MAX_WAIT: Duration = Duration::from_secs(30);
/// The longest wait that a server can ask for.
const MAX_RETRY_AFTER: Duration = Duration::from_secs(120);

/// How the TLS library starts its error for a certificate that it refuses. reqwest reports it only as a failed
/// connection, and the type of the error would need one more direct dependency.
const REFUSED_CERTIFICATE: &str = "invalid peer certificate";

/// The fields that servers use for the model's reasoning. There is no standard. The last one is a list, and
/// some models check it.
const REASONING_FIELDS: [&str; 3] = ["reasoning_content", "reasoning", "reasoning_details"];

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
        /// The same fields as in `Answer`. "flatten" puts them next to the others.
        #[serde(flatten)]
        reasoning: Map<String, Value>,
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

/// Why an answer ended.
#[derive(Clone, Copy, PartialEq)]
pub enum Finish {
    Complete,
    /// The model reached its output limit.
    CutOff,
    /// The server stopped the answer because of its content.
    Filtered,
}

/// What the model answered.
pub struct Answer {
    pub content: Option<String>,
    pub tool_calls: Vec<ToolCall>,
    /// What the server returned about the model's reasoning, under the names that it used.
    pub reasoning: Map<String, Value>,
    pub finish: Finish,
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
    /// All other fields. We look for the reasoning here.
    #[serde(flatten)]
    other: Map<String, Value>,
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

/// Why a request failed.
#[derive(Debug)]
enum RequestError {
    /// The same request can work later.
    Temporary {
        message: String,
        /// How long the server asks us to wait.
        retry_after: Option<Duration>,
    },
    /// The same request would fail again, or repeating it could cost too much.
    Permanent(String),
}

/// For errors before the answer is complete.
impl From<reqwest::Error> for RequestError {
    fn from(error: reqwest::Error) -> RequestError {
        // A timeout after sending: the model could still be busy with the request.
        let after_sending = error.is_timeout() && !error.is_connect();
        let message = describe(error);
        if after_sending || message.contains(REFUSED_CERTIFICATE) {
            return RequestError::Permanent(message);
        }
        RequestError::Temporary {
            message,
            retry_after: None,
        }
    }
}

/// The connection to one model.
pub struct Client {
    http: reqwest::Client,
    url: String,
    model: String,
    max_retries: u32,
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
        let timeout = Duration::from_secs(settings.timeout_seconds);
        let http = reqwest::Client::builder()
            .default_headers(headers)
            .timeout(timeout)
            // Shorter than the limit for the whole request, or else that one would come first.
            .connect_timeout(CONNECT_TIMEOUT.min(timeout / 2))
            // A redirect could send the messages to another server.
            .redirect(Policy::none())
            .build()
            .map_err(|error| format!("preparing requests to the model: {}", describe(error)))?;
        let base = settings.base_url.trim().trim_end_matches('/');
        Ok(Client {
            http,
            url: format!("{base}/chat/completions"),
            model: settings.name.clone(),
            max_retries: settings.max_retries,
            api_key,
        })
    }

    /// Sends all messages and the definitions of the tools, and returns the model's answer. Repeats the
    /// request after a temporary failure.
    pub async fn ask(&self, messages: &[Message], tools: &[Value]) -> Result<Answer, String> {
        let mut retry = 0;
        loop {
            let (message, retry_after) = match self.request(messages, tools).await {
                Ok(answer) => return Ok(answer),
                Err(RequestError::Temporary {
                    message,
                    retry_after,
                }) if retry < self.max_retries => (message, retry_after),
                Err(RequestError::Temporary { message, .. } | RequestError::Permanent(message)) => {
                    return Err(self.clean(&format!("model server: {message}")));
                }
            };
            let Some(wait) = wait_before(retry, retry_after) else {
                return Err(self.clean(&format!(
                    "model server: it asks to wait longer than {} seconds: {message}",
                    MAX_RETRY_AFTER.as_secs(),
                )));
            };
            let seconds = wait.as_secs();
            output::warning(&format!(
                "{}: trying again in {seconds} {}",
                self.clean(&format!("model server: {message}")),
                if seconds == 1 { "second" } else { "seconds" },
            ));
            tokio::time::sleep(wait).await;
            retry += 1;
        }
    }

    async fn request(&self, messages: &[Message], tools: &[Value]) -> Result<Answer, RequestError> {
        let mut body = json!({"model": self.model, "messages": messages});
        // Some servers refuse an empty list.
        if !tools.is_empty() {
            body["tools"] = tools.into();
        }
        let mut response = self.http.post(&self.url).json(&body).send().await?;
        let status = response.status();
        let retry_after = response.headers().get(RETRY_AFTER).and_then(seconds);
        if !status.is_success() {
            let body = read(&mut response, MAX_ERROR_BYTES).await;
            // The status counts, also if the connection broke before the end of the text. But after a timeout,
            // the same request could take just as long again.
            let timed_out = body.as_ref().is_err_and(reqwest::Error::is_timeout);
            let text = match body {
                Ok(Some(body)) => error_text(&body),
                Ok(None) => TOO_LARGE_ERROR.into(),
                Err(error) => describe(error),
            };
            let message = match text {
                text if text.is_empty() => status.to_string(),
                text => format!("{status}: {text}"),
            };
            if !timed_out && (status.is_server_error() || status == StatusCode::TOO_MANY_REQUESTS) {
                return Err(RequestError::Temporary {
                    message,
                    retry_after,
                });
            }
            return Err(RequestError::Permanent(message));
        }
        let Some(body) = read(&mut response, MAX_ANSWER_BYTES).await? else {
            return Err(RequestError::Permanent(
                "the answer is larger than 16 MiB".into(),
            ));
        };
        self.parse(status, &body, messages.len()).map_err(|text| {
            // The error about a wrong format can have a long text from the answer.
            let too_large = body.len() > MAX_ERROR_BYTES && text.len() > MAX_ERROR_BYTES;
            RequestError::Permanent(if too_large {
                format!("{status}: {TOO_LARGE_ERROR}")
            } else {
                text
            })
        })
    }

    /// Reads the answer from the body of a response. `messages` is the number of messages so far.
    fn parse(&self, status: StatusCode, body: &[u8], messages: usize) -> Result<Answer, String> {
        let json: Value = serde_json::from_slice(body)
            .map_err(|error| format!("the answer isn't JSON: {error}"))?;
        // Some servers send an error with status 200.
        if json.get("error").is_some_and(|error| !error.is_null()) {
            return Err(if body.len() > MAX_ERROR_BYTES {
                format!("{status}: {TOO_LARGE_ERROR}")
            } else {
                error_text(body)
            });
        }
        let response: Response = serde_json::from_value(json)
            .map_err(|error| format!("the answer has the wrong format: {error}"))?;
        let mut choice = response
            .choices
            .into_iter()
            .next()
            .ok_or("the answer has no choices")?;
        let reasoning = REASONING_FIELDS
            .into_iter()
            .filter_map(|name| Some((name.to_string(), choice.message.other.remove(name)?)))
            .filter(|(_, value)| !value.is_null())
            .collect();
        Ok(Answer {
            reasoning,
            content: choice.message.content,
            tool_calls: choice
                .message
                .tool_calls
                .unwrap_or_default()
                .into_iter()
                .enumerate()
                // The number of messages grows with each step, so the ID is unique in the task.
                .map(|(index, call)| call.complete(format!("call_{messages}_{index}")))
                .collect(),
            finish: match choice.finish_reason.as_deref() {
                Some("length") => Finish::CutOff,
                Some("content_filter") => Finish::Filtered,
                _ => Finish::Complete,
            },
            usage: Usage {
                prompt_tokens: response.usage["prompt_tokens"].as_u64().unwrap_or(0),
                completion_tokens: response.usage["completion_tokens"].as_u64().unwrap_or(0),
            },
        })
    }

    /// Prepares an error for stderr: without the API key, and not too long. Some servers repeat the key.
    fn clean(&self, message: &str) -> String {
        let mut message = message.to_string();
        // Before the cut, which could leave a part of the key.
        if let Some(key) = &self.api_key
            && key.len() >= MIN_SECRET_BYTES
        {
            message = hide(&message, key);
        }
        message.chars().take(MAX_ERROR_CHARS).collect()
    }
}

/// Shown in place of an error that is too large. We don't cut it, because that could leave a part of the key.
const TOO_LARGE_ERROR: &str = "the error is larger than 64 KiB";

/// Reads the body of a response. None means that it has more than `max` bytes.
async fn read(
    response: &mut reqwest::Response,
    max: usize,
) -> Result<Option<Vec<u8>>, reqwest::Error> {
    let mut body = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if chunk.len() > max - body.len() {
            return Ok(None);
        }
        body.extend_from_slice(&chunk);
    }
    Ok(Some(body))
}

/// How long to wait before a retry: twice as long each time, and at least as long as the server asks for.
/// `retry` starts at 0. None means that the server asks for too much.
fn wait_before(retry: u32, retry_after: Option<Duration>) -> Option<Duration> {
    let asked = retry_after.unwrap_or_default();
    if asked > MAX_RETRY_AFTER {
        return None;
    }
    let own = Duration::from_secs(2_u64.saturating_pow(retry)).min(MAX_WAIT);
    Some(own.max(asked))
}

/// Reads the header `Retry-After`, if it is a number of seconds. The other form, a date, is rare.
fn seconds(header: &HeaderValue) -> Option<Duration> {
    let text = header.to_str().ok()?.trim();
    if text.is_empty() || !text.bytes().all(|byte| byte.is_ascii_digit()) {
        return None;
    }
    // Only digits, so an error means that the number is too large.
    Some(Duration::from_secs(text.parse().unwrap_or(u64::MAX)))
}

/// How often a text can be escaped so that we still find the key. Each time makes the codes much longer.
const ESCAPE_LEVELS: usize = 16;

/// Replaces the key, also where it is escaped as in JSON, once or several times. We look for it in the text, then
/// undo one level of escaping, look again, and so on.
fn hide(text: &str, key: &str) -> String {
    let mut level = text.as_bytes().to_vec();
    // For each byte of `level`, where it starts in the text. At the end, the length of the text.
    let mut starts: Vec<usize> = (0..=text.len()).collect();
    let mut found = Vec::new();
    for _ in 0..=ESCAPE_LEVELS {
        for (at, part) in level.windows(key.len()).enumerate() {
            if part == key.as_bytes() {
                found.push((starts[at], starts[at + key.len()]));
            }
        }
        if !unescape(&mut level, &mut starts) {
            break;
        }
    }
    found.sort_unstable();

    let mut hidden = String::new();
    let mut done = 0;
    for (start, end) in found {
        // The same place can be found on several levels, with or without the backslashes before it.
        if start >= done {
            hidden.push_str(&text[done..start]);
            hidden.push_str("[key]");
        }
        done = done.max(end);
    }
    hidden + &text[done..]
}

/// Undoes one level of escaping, and returns false if there was none. A key has only ASCII characters, because it
/// has to be in a header. So codes for other characters stay as they are.
fn unescape(level: &mut Vec<u8>, starts: &mut Vec<usize>) -> bool {
    let (mut from, mut to) = (0, 0);
    while from < level.len() {
        let (byte, size) = match level[from..] {
            [b'\\', b'u', ..] => match ascii_code(&level[from + 2..]) {
                Some(byte) => (byte, 6),
                None => (b'\\', 1),
            },
            [b'\\', b't', ..] => (b'\t', 2),
            [b'\\', byte, ..] => (byte, 2),
            [byte, ..] => (byte, 1),
            [] => break,
        };
        (level[to], starts[to]) = (byte, starts[from]);
        from += size;
        to += 1;
    }
    starts[to] = starts[from];
    level.truncate(to);
    starts.truncate(to + 1);
    to < from
}

/// Reads the four digits of a code such as `\u002f`, if it stands for an ASCII character.
fn ascii_code(digits: &[u8]) -> Option<u8> {
    let digits = std::str::from_utf8(digits.get(..4)?).ok()?;
    let code = u8::from_str_radix(digits, 16).ok()?;
    code.is_ascii().then_some(code)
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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn waits_get_longer() {
        let waits: Vec<_> = (0..7)
            .map(|retry| wait_before(retry, None).unwrap().as_secs())
            .collect();
        assert_eq!(waits, [1, 2, 4, 8, 16, 30, 30]);
        assert_eq!(wait_before(u32::MAX, None), Some(MAX_WAIT));
    }

    #[test]
    fn hides_the_key_in_every_form() {
        let key = r#"a/b"c\d"#;
        for text in [
            r#"a/b"c\d"#,
            r#"a\/b\"c\\d"#,
            r"\u0061\u002F\u0062\u0022\u0063\u005c\u0064",
            // Escaped twice.
            r#"a\\/b\\\"c\\\\d"#,
            r"\\u0061\\u002F\\u0062\\u0022\\u0063\\u005c\\u0064",
            // Escaped twice, and the backslashes are codes too.
            r"\u005cu0061/b\u005c\u0022c\u005c\u005cd",
        ] {
            assert_eq!(hide(&format!("é {text} é"), key), "é [key] é", "{text}");
        }
        // The only control character that a header can have.
        assert_eq!(hide(r"a\tb a\u0009b a\\tb", "a\tb"), "[key] [key] [key]");
        // A key with two backslashes, as it is and escaped.
        assert_eq!(
            hide(r"a\\b a\\\\b a\u005c\u005cb a\b", r"a\\b"),
            r"[key] [key] [key] a\b"
        );
        // Not the time that a comparison from each backslash would need.
        let long = "\\".repeat(1_000_000);
        assert_eq!(hide(&long, key), long);
        for text in [r"a/b", r"a\u002", r"a\u00é", r"\", "é"] {
            assert_eq!(hide(text, key), text);
        }
    }

    #[test]
    fn waits_as_long_as_the_server_asks() {
        let wait = |retry, seconds| wait_before(retry, Some(Duration::from_secs(seconds)));
        assert_eq!(wait(0, 3), Some(Duration::from_secs(3)));
        assert_eq!(wait(3, 1), Some(Duration::from_secs(8)));
        assert_eq!(wait(0, 120), Some(Duration::from_secs(120)));
        assert_eq!(wait(0, 121), None);
    }
}
