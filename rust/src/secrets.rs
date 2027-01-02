//! The API key and the tokens of MCP servers: how we read them, and how we keep them out of errors.

/// The environment variable with the API key.
pub const API_KEY: &str = "LLM_API_KEY";
/// How many characters of an error we show.
const MAX_ERROR_CHARS: usize = 1000;
/// A shorter secret is a dummy for a local server, such as "x". Hiding it would make errors unreadable.
const MIN_SECRET_BYTES: usize = 8;

/// Reads a secret from the environment. None means that the variable isn't set or empty, which is the usual way to say
/// "no key".
pub fn read(variable: &str) -> Result<Option<String>, String> {
    let Some(value) = std::env::var_os(variable) else {
        return Ok(None);
    };
    let value = value
        .into_string()
        .map_err(|_| format!("{variable} isn't valid UTF-8"))?;
    // HTTP drops spaces at the end anyway. Without them, we find the secret in errors.
    let value = value.trim_matches([' ', '\t']);
    Ok((!value.is_empty()).then(|| value.to_string()))
}

/// The values that errors must not show.
pub struct Secrets(Vec<String>);

impl Secrets {
    pub fn new(values: impl IntoIterator<Item = String>) -> Secrets {
        let mut values: Vec<String> = values
            .into_iter()
            .filter(|value| value.len() >= MIN_SECRET_BYTES)
            .collect();
        // The longest first, because a short one can be a part of it. Otherwise, the rest would stay.
        values.sort_by_key(|value| std::cmp::Reverse(value.len()));
        Secrets(values)
    }

    /// Replaces all secrets in a text. Servers sometimes repeat them.
    pub fn hide(&self, text: &str) -> String {
        self.0
            .iter()
            .fold(text.to_string(), |text, secret| hide_one(&text, secret))
    }

    /// Prepares an error for stderr: without secrets, and not too long.
    pub fn clean(&self, message: &str) -> String {
        // Hide first, because the cut could leave a part of a secret.
        self.hide(message).chars().take(MAX_ERROR_CHARS).collect()
    }
}

/// How often a text can be escaped so that we still find the key. Each time makes the codes much longer.
const ESCAPE_LEVELS: usize = 16;

/// Replaces the key, also where it is escaped as in JSON, once or several times. We look for it in the text, then
/// undo one level of escaping, look again, and so on.
fn hide_one(text: &str, key: &str) -> String {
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

#[cfg(test)]
mod tests {
    use super::*;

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
            assert_eq!(hide_one(&format!("é {text} é"), key), "é [key] é", "{text}");
        }
        // The only control character that a header can have.
        assert_eq!(
            hide_one(r"a\tb a\u0009b a\\tb", "a\tb"),
            "[key] [key] [key]"
        );
        // A key with two backslashes, as it is and escaped.
        assert_eq!(
            hide_one(r"a\\b a\\\\b a\u005c\u005cb a\b", r"a\\b"),
            r"[key] [key] [key] a\b"
        );
        // Not the time that a comparison from each backslash would need.
        let long = "\\".repeat(1_000_000);
        assert_eq!(hide_one(&long, key), long);
        for text in [r"a/b", r"a\u002", r"a\u00é", r"\", "é"] {
            assert_eq!(hide_one(text, key), text);
        }
    }

    #[test]
    fn hides_several_secrets() {
        let secrets = Secrets::new(["12345678", "short", "0123456789"].map(String::from));
        assert_eq!(
            secrets.hide("0123456789 12345678 short"),
            "[key] [key] short"
        );
    }
}
