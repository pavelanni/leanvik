//! The tools for files. They stay inside the workspace.

use std::fs;
use std::io::ErrorKind;
use std::path::{Component, Path, PathBuf};

use serde::Deserialize;
use serde_json::{Value, json};

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WriteArgs {
    path: String,
    content: String,
}

/// The name, the description and the JSON schema of the arguments, for each tool in this file.
pub fn definitions() -> Vec<(&'static str, &'static str, Value)> {
    vec![(
        "write_file",
        "Write a text file in the workspace. Replaces an existing file and creates missing folders.",
        json!({
            "type": "object",
            "properties": {
                "path": {"type": "string", "description": "Path of the file, relative to the workspace"},
                "content": {"type": "string", "description": "The complete new content"},
            },
            "required": ["path", "content"],
            "additionalProperties": false,
        }),
    )]
}

pub fn write_file(root: &Path, args: WriteArgs) -> Result<String, String> {
    let in_path = |error: std::io::Error| format!("{}: {error}", args.path);
    let path = resolve(root, &args.path)?;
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
fn check_regular(path: &Path, name: &str) -> Result<(), String> {
    let metadata = fs::metadata(path).map_err(|error| format!("{name}: {error}"))?;
    if metadata.is_file() {
        Ok(())
    } else {
        Err(format!("{name}: not a regular file"))
    }
}

/// Turns a path from the model into a path without symbolic links, and refuses it if it is outside of
/// `root`. The file itself doesn't have to exist. `root` must be a canonical path.
///
/// `canonicalize` alone isn't enough, because it needs a path that exists.
fn resolve(root: &Path, path: &str) -> Result<PathBuf, String> {
    if path.is_empty() {
        return Err("the path is empty".into());
    }
    let mut resolved = root.to_path_buf();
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
    if resolved.starts_with(root) {
        Ok(resolved)
    } else {
        Err(format!("{path}: outside of the workspace"))
    }
}
