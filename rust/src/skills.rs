//! Skills: folders with instructions that the model can read when it needs them.
//!
//! Only the header of each `SKILL.md` is read here. The model reads the rest with `read_file`.

use std::fs::{self, File};
use std::io::Read;
use std::path::{Path, PathBuf};

use yaml_rust2::parser::{Event, Parser};
use yaml_rust2::{ScanError, Yaml, YamlLoader};

use crate::tools::check_regular;

/// The start and the end of the header.
const SEPARATOR: &str = "---";
/// The header has to end in this part of the file. We never read more of it.
const MAX_HEADER_BYTES: u64 = 64 * 1024;
/// How many lists and maps can be inside each other in a header.
const MAX_DEPTH: u32 = 64;

/// What we found in the skills folder.
pub struct Skills {
    /// The canonical path: absolute and without symbolic links.
    pub folder: PathBuf,
    pub list: Vec<Skill>,
    /// One text for each problem.
    pub warnings: Vec<String>,
}

pub struct Skill {
    name: String,
    description: String,
    /// The absolute path of `SKILL.md`.
    path: String,
}

/// Reads the headers of all skills. An error means that the setting is wrong. A problem with one skill is only
/// a warning.
pub fn load(dir: &Path) -> Result<Skills, String> {
    let in_dir = |error| format!("skills_dir: {error}");
    let folder = dir.canonicalize().map_err(in_dir)?;
    let mut names = Vec::new();
    for entry in fs::read_dir(&folder).map_err(in_dir)? {
        names.push(entry.map_err(in_dir)?.file_name());
    }
    names.sort();

    let mut list = Vec::new();
    let mut warnings = Vec::new();
    for name in names {
        // Hidden folders aren't skills, for example .git, or ..data in a volume from Kubernetes.
        let hidden = name.as_encoded_bytes().starts_with(b".");
        // Not is_dir, because it hides a link to a folder that doesn't exist.
        let other_file = fs::metadata(folder.join(&name)).is_ok_and(|entry| !entry.is_dir());
        if hidden || other_file {
            continue;
        }
        // As in the settings, because a person reads it.
        let shown = dir.join(&name).join("SKILL.md").display().to_string();
        match read(&folder, &folder.join(&name).join("SKILL.md"), &shown) {
            Ok(skill) => {
                let name = name.to_string_lossy();
                if skill.name != name {
                    warnings.push(format!(
                        "{shown}: the name \"{}\" differs from the folder \"{name}\"",
                        skill.name
                    ));
                }
                list.push(skill);
            }
            Err(message) => warnings.push(message),
        }
    }
    // By the name that the model sees. Skills with the same name stay in the order of their folders.
    list.sort_by(|a, b| a.name.cmp(&b.name));
    Ok(Skills {
        folder,
        list,
        warnings,
    })
}

/// Reads the header of one skill. Errors start with `shown`.
fn read(folder: &Path, path: &Path, shown: &str) -> Result<Skill, String> {
    let in_file = |message: String| format!("{shown}: {message}");
    // Another path couldn't be in one line of the system prompt.
    let text_path = path
        .to_str()
        .filter(|path| !path.contains(char::is_control))
        .ok_or_else(|| in_file("the path has a line break or another invalid character".into()))?;
    check_regular(path, shown)?;
    let target = path
        .canonicalize()
        .map_err(|error| in_file(error.to_string()))?;
    // The model couldn't read it.
    if !target.starts_with(folder) {
        return Err(in_file(
            "the link leads outside of the skills folder".into(),
        ));
    }
    let mut bytes = Vec::new();
    File::open(&target)
        .and_then(|file| file.take(MAX_HEADER_BYTES).read_to_end(&mut bytes))
        .map_err(|error| in_file(error.to_string()))?;
    let text = String::from_utf8_lossy(&bytes);
    let header =
        header(&text).ok_or_else(|| in_file("no header between two lines with ---".into()))?;
    let documents = load_yaml(header).map_err(|error| in_file(format!("the header: {error}")))?;
    let field = |name: &str| {
        documents
            .first()
            // This is no text if the header isn't a map or doesn't have the field.
            .and_then(|header| text_of(&header[name]))
            .filter(|text| !text.is_empty())
            .ok_or_else(|| in_file(format!("missing {name}")))
    };
    Ok(Skill {
        name: field("name")?,
        description: field("description")?,
        path: text_path.to_string(),
    })
}

/// Finds the header at the start of the text. It includes the first separator, which is valid in YAML, so that
/// the line numbers in errors are right.
fn header(text: &str) -> Option<&str> {
    // Some editors on Windows put this invisible character at the start.
    let text = text.trim_start_matches('\u{feff}');
    let mut end = 0;
    for (index, line) in text.split_inclusive('\n').enumerate() {
        let separator = line.trim_end() == SEPARATOR;
        match index {
            0 if !separator => return None,
            0 => {}
            _ if separator => return Some(&text[..end]),
            _ => {}
        }
        end += line.len();
    }
    None
}

/// Parses the header, but refuses what could end the agent: aliases, because each one becomes a copy, so a few
/// lines could fill the memory, and very deep nesting, because the loader calls itself for each level.
fn load_yaml(header: &str) -> Result<Vec<Yaml>, ScanError> {
    let mut parser = Parser::new_from_str(header);
    let mut depth = 0;
    loop {
        match parser.next_token()? {
            (Event::Alias(_), mark) => {
                return Err(ScanError::new(mark, "an alias isn't allowed"));
            }
            (Event::SequenceStart(..) | Event::MappingStart(..), mark) => {
                depth += 1;
                if depth > MAX_DEPTH {
                    return Err(ScanError::new(mark, "the nesting is too deep"));
                }
            }
            (Event::SequenceEnd | Event::MappingEnd, _) => depth -= 1,
            (Event::StreamEnd, _) => return YamlLoader::load_from_str(header),
            _ => {}
        }
    }
}

/// Returns a value as one line, because line breaks could mess up the list in the system prompt. A name such as
/// 2027 is a number in YAML.
fn text_of(value: &Yaml) -> Option<String> {
    let text = match value {
        Yaml::String(text) | Yaml::Real(text) => text.clone(),
        Yaml::Integer(number) => number.to_string(),
        Yaml::Boolean(value) => value.to_string(),
        _ => return None,
    };
    let words: Vec<_> = text
        .split(|c: char| c.is_whitespace() || c.is_control())
        .filter(|word| !word.is_empty())
        .collect();
    Some(words.join(" "))
}

/// The part of the system prompt that tells the model about the skills. Empty if there are none.
pub fn prompt(skills: &[Skill]) -> String {
    if skills.is_empty() {
        return String::new();
    }
    let mut text = "

# Skills

A skill is a folder with instructions for one kind of task. If a skill fits the task, read its SKILL.md with \
read_file before you start. Paths in a skill are relative to its folder.

"
    .to_string();
    for skill in skills {
        text.push_str(&format!(
            "- {}: {} File: {}\n",
            skill.name, skill.description, skill.path
        ));
    }
    text
}
