//! The API key and the tokens of MCP servers: how we read them, and how we keep them out of errors.

use std::ffi::OsString;

/// The environment variable with the API key.
pub const API_KEY: &str = "LLM_API_KEY";
/// How many characters of an error we show.
const MAX_ERROR_CHARS: usize = 1000;
/// The same in bytes, because a character has at most 4.
const MAX_ERROR_BYTES: usize = 4 * MAX_ERROR_CHARS;
/// A shorter secret is a dummy for a local server, such as "x". Hiding it would make errors unreadable.
const MIN_SECRET_CHARS: usize = 8;
/// How much of a text after the limit we search, for a secret that starts before it. Escaping makes secrets longer.
const MAX_SECRET_BYTES: usize = 64 << 10;

/// Reads a secret from the environment. None means that the variable isn't set or empty, which is the usual way to say
/// "no key".
pub fn read(variable: &str) -> Result<Option<String>, String> {
    std::env::var_os(variable)
        .map(OsString::into_string)
        .transpose()
        .map(|value| value.filter(|value| !value.is_empty()))
        .map_err(|_| format!("{variable} isn't valid UTF-8"))
}

/// Removes spaces and tabs around a secret. HTTP drops the ones at the end anyway.
pub fn trim(secret: &str) -> &str {
    secret.trim_matches([' ', '\t'])
}

/// The values that errors must not show.
pub struct Secrets(Vec<String>);

impl Secrets {
    pub fn new<'a>(values: impl IntoIterator<Item = &'a String>) -> Secrets {
        let values = values.into_iter().map(|value| trim(value));
        Secrets(
            values
                .filter(|value| value.chars().count() >= MIN_SECRET_CHARS)
                .map(String::from)
                .collect(),
        )
    }

    /// Prepares an error for stderr: without secrets, and not too long.
    pub fn clean(&self, message: &str) -> String {
        let (text, _) = self.hide(message, MAX_ERROR_BYTES);
        text.chars().take(MAX_ERROR_CHARS).collect()
    }

    /// Replaces the secrets in the first `max` bytes of a text, also where they are escaped as in JSON, once or several
    /// times. Returns the result, and whether the text was longer. We don't search all of a large text, because that
    /// needs many times its size.
    pub fn hide(&self, text: &str, max: usize) -> (String, bool) {
        let searched = &text[..text.floor_char_boundary(max.saturating_add(MAX_SECRET_BYTES))];
        let end = text.floor_char_boundary(max);
        let mut hidden = String::new();
        let mut done = 0;
        for (start, secret_end) in self.find(searched) {
            if start >= end {
                break;
            }
            // Places can overlap: a secret can be a part of another one, and the same place can be found on several
            // levels, with or without the backslashes before it.
            if start >= done {
                hidden.push_str(&text[done..start]);
                hidden.push_str("[key]");
            }
            done = done.max(secret_end);
        }
        hidden.push_str(text.get(done..end).unwrap_or_default());
        (hidden, end < text.len())
    }

    /// Returns where the secrets are in a text, sorted. We look for them in the text, then undo one level of escaping,
    /// look again, and so on.
    fn find(&self, text: &str) -> Vec<(usize, usize)> {
        let mut found = Vec::new();
        if self.0.is_empty() {
            return found;
        }
        let mut level = text.as_bytes().to_vec();
        // For each byte of `level`, where it starts in the text. At the end, the length of the text.
        let mut starts: Vec<usize> = (0..=text.len()).collect();
        for _ in 0..=ESCAPE_LEVELS {
            for secret in &self.0 {
                for (at, part) in level.windows(secret.len()).enumerate() {
                    if part == secret.as_bytes() {
                        found.push((starts[at], starts[at + secret.len()]));
                    }
                }
            }
            if !unescape(&mut level, &mut starts) {
                break;
            }
        }
        found.sort_unstable();
        found
    }
}

/// How often a text can be escaped so that we still find the key. Each time makes the codes much longer.
const ESCAPE_LEVELS: usize = 16;

/// Undoes one level of escaping, and returns false if there was none.
fn unescape(level: &mut Vec<u8>, starts: &mut Vec<usize>) -> bool {
    let (mut from, mut to) = (0, 0);
    let mut buffer = [0; 4];
    while from < level.len() {
        let (character, size) = match level[from..] {
            [b'\\', b'u', ..] => code(&level[from..]).unwrap_or(('\\', 1)),
            [b'\\', b'b', ..] => ('\u{8}', 2),
            [b'\\', b'f', ..] => ('\u{c}', 2),
            [b'\\', b'n', ..] => ('\n', 2),
            [b'\\', b'r', ..] => ('\r', 2),
            [b'\\', b't', ..] => ('\t', 2),
            [b'\\', byte, ..] if byte.is_ascii() => (byte.into(), 2),
            // This byte can be a part of a character, so it stays as it is.
            [byte, ..] => {
                (level[to], starts[to]) = (byte, starts[from]);
                from += 1;
                to += 1;
                continue;
            }
            [] => break,
        };
        // Never longer than the code, so this doesn't overwrite what we still have to read.
        let start = starts[from];
        for byte in character.encode_utf8(&mut buffer).bytes() {
            (level[to], starts[to]) = (byte, start);
            to += 1;
        }
        from += size;
    }
    starts[to] = starts[from];
    level.truncate(to);
    starts.truncate(to + 1);
    to < from
}

/// Reads a code such as `\u002f`, or two of them for a character that needs both. Returns also the size.
fn code(text: &[u8]) -> Option<(char, usize)> {
    let unit = |at: usize| {
        let digits = text.get(at..at + 6)?.strip_prefix(b"\\u")?;
        u16::from_str_radix(std::str::from_utf8(digits).ok()?, 16).ok()
    };
    let first = unit(0)?;
    if let Some(character) = char::from_u32(first.into()) {
        return Some((character, 6));
    }
    let character = char::decode_utf16([first, unit(6)?]).next()?.ok()?;
    Some((character, 12))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn hide(text: &str, secrets: &[&str]) -> String {
        let secrets = secrets.iter().map(|secret| secret.to_string()).collect();
        Secrets(secrets).hide(text, usize::MAX).0
    }

    fn hide_one(text: &str, secret: &str) -> String {
        hide(text, &[secret])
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
        // One is a part of another one.
        let secrets = ["12345678", "0123456789", "56789abc"];
        assert_eq!(hide("0123456789 12345678 x", &secrets), "[key] [key] x");
        // Two that overlap.
        assert_eq!(hide("x0123456789abcx", &secrets), "x[key]x");
    }

    #[test]
    fn hides_a_secret_at_the_limit() {
        let secrets = Secrets(vec!["12345678".into()]);
        let hide = |text, max| secrets.hide(text, max);
        assert_eq!(hide("ab12345678cd", 5), ("ab[key]".into(), true));
        assert_eq!(hide("ab12345678cd", 2), ("ab".into(), true));
        assert_eq!(hide("ab12345678cd", 11), ("ab[key]c".into(), true));
        assert_eq!(hide("ab12345678cd", 12), ("ab[key]cd".into(), false));
        // Not in the middle of a character.
        assert_eq!(hide("aéé", 2), ("a".into(), true));
    }

    #[test]
    fn short_secrets_are_dummies() {
        let values = ["1234567", "ééééé", " 1234567 ", "12345678"].map(String::from);
        assert_eq!(Secrets::new(&values).0, ["12345678"]);
    }
}
