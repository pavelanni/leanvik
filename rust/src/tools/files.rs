//! The tools for files. They stay inside the workspace. Reading also works in the skills folder.

use std::fs::{self, File};
use std::io::{BufRead, BufReader, ErrorKind, Read};
use std::path::{Component, Path, PathBuf};

use serde::Deserialize;
use serde_json::{Value, json};

use super::TRUNCATED;

/// The space at the end of a page for both markers. With the largest offset, they need 52 bytes.
const MARKER_BYTES: usize = 64;

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ReadArgs {
    path: String,
    /// The first line, starting at 1.
    offset: Option<u64>,
    /// The largest number of lines.
    limit: Option<u64>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WriteArgs {
    path: String,
    content: String,
}

/// The name, the description and the JSON schema of the arguments, for each tool in this file.
pub fn definitions(skills: bool) -> Vec<(&'static str, String, Value)> {
    let place = if skills {
        "in the workspace or in the folder of a skill"
    } else {
        "in the workspace"
    };
    vec![
        (
            "read_file",
            format!("Read a text file {place}. Large files come in pages: the last line of a result says how to get the next page."),
            json!({
                "type": "object",
                "properties": {
                    "path": {"type": "string", "description": "Path of the file, absolute or relative to the workspace"},
                    "offset": {"type": "integer", "minimum": 1, "description": "First line to read, starting at 1"},
                    "limit": {"type": "integer", "minimum": 1, "description": "Largest number of lines to read"},
                },
                "required": ["path"],
                "additionalProperties": false,
            }),
        ),
        (
            "write_file",
            "Write a text file in the workspace. Replaces an existing file and creates missing folders.".into(),
            json!({
                "type": "object",
                "properties": {
                    "path": {"type": "string", "description": "Path of the file, relative to the workspace"},
                    "content": {"type": "string", "description": "The complete new content"},
                },
                "required": ["path", "content"],
                "additionalProperties": false,
            }),
        ),
    ]
}

/// Returns one page of a file, with at most `max` bytes including the markers. Never has more than one page
/// in memory, however large the file or a line is.
pub fn read_file(
    workspace: &Path,
    skills: Option<&Path>,
    args: ReadArgs,
    max: usize,
) -> Result<String, String> {
    let in_path = |error: std::io::Error| format!("{}: {error}", args.path);
    let offset = args.offset.unwrap_or(1);
    let limit = args.limit.unwrap_or(u64::MAX);
    if offset == 0 || limit == 0 {
        return Err("offset and limit must be at least 1".into());
    }
    let path = resolve(workspace, skills, &args.path)?;
    check_regular(&path, &args.path)?;
    let mut file = BufReader::new(File::open(&path).map_err(in_path)?);

    for line in 1..offset {
        // 0 bytes means that there is no such line.
        if file.skip_until(b'\n').map_err(in_path)? == 0 {
            return Err(after_end(&args.path, line - 1));
        }
    }
    if offset > 1 && file.fill_buf().map_err(in_path)?.is_empty() {
        return Err(after_end(&args.path, offset - 1));
    }

    let room = max.saturating_sub(MARKER_BYTES);
    let mut page = String::new();
    let mut truncated = false;
    let mut next = offset;
    while next - offset < limit {
        let left = room.saturating_sub(page.len());
        // A little more than fits: enough to see that it doesn't fit, and to have the whole character at
        // the cut.
        let mut bytes = Vec::new();
        file.by_ref()
            .take(left as u64 + 4)
            .read_until(b'\n', &mut bytes)
            .map_err(in_path)?;
        if bytes.is_empty() {
            return Ok(page);
        }
        // Measured after this step, because the replacement for a wrong byte is longer than the byte.
        let line = String::from_utf8_lossy(&bytes);
        // If only the line break of the first line is over, it can use the space for the markers.
        let only_line_break = page.is_empty() && line.len() == left + 1 && line.ends_with('\n');
        if line.len() <= left || only_line_break {
            page.push_str(&line);
            next += 1;
            continue;
        }
        // The line doesn't fit, so the next page starts with it. But if it is alone on this page, it
        // doesn't fit on any page, so cut it.
        if page.is_empty() {
            page.push_str(&line[..line.floor_char_boundary(left)]);
            truncated = true;
            next += 1;
            if !bytes.ends_with(b"\n") {
                file.skip_until(b'\n').map_err(in_path)?;
            }
        }
        break;
    }

    if truncated {
        page.push('\n');
        page.push_str(TRUNCATED);
    }
    // A line that didn't fit is already read, so there is more, even if nothing comes after it.
    let line_left = !truncated && next - offset < limit;
    if line_left || !file.fill_buf().map_err(in_path)?.is_empty() {
        if !page.ends_with('\n') {
            page.push('\n');
        }
        page.push_str(&format!("[next page: offset={next}]"));
    }
    Ok(page)
}

fn after_end(path: &str, lines: u64) -> String {
    let word = if lines == 1 { "line" } else { "lines" };
    format!("{path}: offset is after the end, the file has {lines} {word}")
}

pub fn write_file(
    workspace: &Path,
    skills: Option<&Path>,
    args: WriteArgs,
) -> Result<String, String> {
    let in_path = |error: std::io::Error| format!("{}: {error}", args.path);
    let path = resolve(workspace, None, &args.path)?;
    // The skills folder can be inside the workspace. Changed skills would change later tasks.
    if skills.is_some_and(|skills| path.starts_with(skills)) {
        return Err(format!(
            "{}: the skills folder is only for reading",
            args.path
        ));
    }
    if path.exists() {
        check_regular(&path, &args.path)?;
    }
    if let Some(folder) = path.parent() {
        fs::create_dir_all(folder).map_err(in_path)?;
    }
    fs::write(&path, &args.content).map_err(in_path)?;
    Ok(format!(
        "wrote {} bytes to {}",
        args.content.len(),
        args.path
    ))
}

/// Refuses everything that isn't a file, before we open it. Opening a named pipe would wait until another
/// program opens it too.
pub fn check_regular(path: &Path, name: &str) -> Result<(), String> {
    let metadata = fs::metadata(path).map_err(|error| format!("{name}: {error}"))?;
    if metadata.is_file() {
        Ok(())
    } else {
        Err(format!("{name}: not a regular file"))
    }
}

/// Turns a path from the model into a path without symbolic links, and refuses it if it is outside of
/// the workspace and of the skills folder. The file itself doesn't have to exist. Both folders must be
/// canonical paths. A relative path always starts in the workspace.
///
/// `canonicalize` alone isn't enough, because it needs a path that exists.
fn resolve(workspace: &Path, skills: Option<&Path>, path: &str) -> Result<PathBuf, String> {
    if path.is_empty() {
        return Err("the path is empty".into());
    }
    let mut resolved = workspace.to_path_buf();
    for component in Path::new(path).components() {
        match component {
            Component::Prefix(_) | Component::CurDir => {}
            // An absolute path starts again at "/".
            Component::RootDir => resolved = PathBuf::from("/"),
            // Right also after a link, because the link is already replaced by its target.
            Component::ParentDir => {
                resolved.pop();
            }
            Component::Normal(name) => {
                resolved.push(name);
                match fs::symlink_metadata(&resolved) {
                    // Follows links. Fails for a link without a target, which write would create.
                    Ok(_) => {
                        resolved = resolved
                            .canonicalize()
                            .map_err(|error| format!("{path}: {error}"))?;
                    }
                    // Nothing is there, so it can't be a link.
                    Err(error) if error.kind() == ErrorKind::NotFound => {}
                    Err(error) => return Err(format!("{path}: {error}")),
                }
            }
        }
    }
    // Compares whole names, so "/work2" isn't inside "/work".
    if resolved.starts_with(workspace) || skills.is_some_and(|skills| resolved.starts_with(skills))
    {
        return Ok(resolved);
    }
    Err(match skills {
        Some(_) => format!("{path}: outside of the workspace and the skills folder"),
        None => format!("{path}: outside of the workspace"),
    })
}
