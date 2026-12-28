//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! formbook court templates (`<payload>/formbook`, a subset of
//! github.com/davidawad/formbook). A court folder holds a `court.json`; each
//! document type under it holds `typst/main.typ`, which reads a markdown file
//! whose YAML header carries the case fields (`split-frontmatter` in each
//! template). `GET /templates` lists them; `render_template` runs Typst with
//! the caller's fields as that YAML header and returns the first page (the
//! cover or caption page).
//!
//! The body under the header is the template's own sample reduced to its
//! top-level headings, so a template that requires certain sections still
//! renders, and no text from the sample filing reaches the output.

use serde::Deserialize;
use serde_json::{json, Map, Value};
use std::{
    fs,
    io::Read,
    path::{Component, Path, PathBuf},
    process::{Command, Stdio},
    sync::{atomic::Ordering, Arc},
    thread,
    time::Duration,
};

use crate::{
    http::ApiError,
    ops::{CallError, CallResult, OpEnv, Prepared, Stage},
    tools, AppState,
};

const SAMPLE_INPUT: &str = "input.md";

/// Every court with at least one document type that has a Typst template.
pub fn list(formbook: &Path) -> Vec<Value> {
    let courts_root = formbook.join("courts");
    let mut courts = Vec::new();
    collect_courts(&courts_root, &courts_root, &mut courts);
    courts.sort_by(|left, right| left["court"].as_str().cmp(&right["court"].as_str()));
    courts
}

fn sorted_dirs(dir: &Path) -> Vec<PathBuf> {
    let mut dirs: Vec<PathBuf> = fs::read_dir(dir)
        .into_iter()
        .flatten()
        .flatten()
        .filter(|entry| entry.file_type().is_ok_and(|kind| kind.is_dir()))
        .map(|entry| entry.path())
        .collect();
    dirs.sort();
    dirs
}

fn collect_courts(root: &Path, dir: &Path, out: &mut Vec<Value>) {
    if dir.join("court.json").is_file() {
        let doctypes: Vec<PathBuf> = sorted_dirs(dir)
            .into_iter()
            .filter(|doctype| doctype.join("typst").join("main.typ").is_file())
            .collect();
        if !doctypes.is_empty() {
            let court = dir
                .strip_prefix(root)
                .unwrap_or(dir)
                .to_string_lossy()
                .replace('\\', "/");
            let name = fs::read_to_string(dir.join("court.json"))
                .ok()
                .and_then(|text| serde_json::from_str::<Value>(&text).ok())
                .and_then(|value| {
                    value
                        .get("name")
                        .and_then(Value::as_str)
                        .map(str::to_string)
                })
                .unwrap_or_else(|| court.clone());
            let mut fields: Vec<String> = Vec::new();
            for doctype in &doctypes {
                for field in sample_fields(doctype) {
                    if !fields.contains(&field) {
                        fields.push(field);
                    }
                }
            }
            fields.sort();
            out.push(json!({
                "court": court,
                "name": name,
                "doctypes": doctypes
                    .iter()
                    .filter_map(|doctype| doctype.file_name().and_then(|name| name.to_str()))
                    .collect::<Vec<_>>(),
                "fields": fields,
            }));
        }
    }
    for child in sorted_dirs(dir) {
        collect_courts(root, &child, out);
    }
}

fn sample_file(doctype: &Path) -> Option<PathBuf> {
    let mut samples: Vec<PathBuf> = fs::read_dir(doctype.join("usage"))
        .into_iter()
        .flatten()
        .flatten()
        .map(|entry| entry.path())
        .filter(|path| {
            path.file_name()
                .and_then(|name| name.to_str())
                .is_some_and(|name| name.starts_with("INPUT-") && name.ends_with(".md"))
        })
        .collect();
    samples.sort();
    samples.into_iter().next()
}

/// Split a markdown sample into its YAML header and body.
fn split_frontmatter(text: &str) -> Option<(&str, &str)> {
    let rest = text
        .strip_prefix("---\n")
        .or_else(|| text.strip_prefix("---\r\n"))?;
    let mut offset = 0;
    for line in rest.split_inclusive('\n') {
        if line.trim_end() == "---" {
            return Some((&rest[..offset], &rest[offset + line.len()..]));
        }
        offset += line.len();
    }
    None
}

/// The top-level keys of the sample's YAML header: the fields a template takes.
fn sample_fields(doctype: &Path) -> Vec<String> {
    let Some(text) = sample_file(doctype).and_then(|path| fs::read_to_string(path).ok()) else {
        return Vec::new();
    };
    let Some((header, _)) = split_frontmatter(&text) else {
        return Vec::new();
    };
    header
        .lines()
        .filter(|line| !line.starts_with([' ', '\t', '-', '#']))
        .filter_map(|line| line.split_once(':').map(|(key, _)| key.trim()))
        .filter(|key| {
            !key.is_empty()
                && key
                    .chars()
                    .all(|ch| ch.is_ascii_alphanumeric() || ch == '_' || ch == '-')
        })
        .map(str::to_string)
        .collect()
}

/// The sample body reduced to its top-level headings and the structural
/// markers (`{{name}}`, such as the E.D. Mo. bankruptcy complaint's
/// `{{consent}}`) its template requires, each marker alone in a paragraph
/// where the sample has it. No sample filing text is kept.
fn skeleton_body(doctype: &Path) -> String {
    let Some(text) = sample_file(doctype).and_then(|path| fs::read_to_string(path).ok()) else {
        return String::new();
    };
    let body = split_frontmatter(&text).map_or("", |(_, body)| body);
    let mut out = String::new();
    for line in body.lines() {
        if line.starts_with("# ") {
            out.push_str(line);
            out.push_str("\n\n");
            continue;
        }
        // Togavsu: CA8 puts this required label inline. Keep just the label
        // for the one-page preview, never the sample argument or citations.
        if line.starts_with("**Standard of review.**") {
            out.push_str("**Standard of review.**\n\n");
            continue;
        }
        let markers = structural_markers(line);
        if !markers.is_empty() {
            out.push_str(&markers.join(" "));
            out.push_str("\n\n");
        }
    }
    out
}

/// The `{{name}}` markers in a line (a name of letters, digits and underscores).
fn structural_markers(line: &str) -> Vec<&str> {
    let mut found = Vec::new();
    let mut rest = line;
    while let Some(start) = rest.find("{{") {
        let after = &rest[start + 2..];
        let Some(end) = after.find("}}") else {
            break;
        };
        let name = &after[..end];
        if !name.is_empty()
            && name
                .chars()
                .all(|ch| ch.is_ascii_alphanumeric() || ch == '_')
        {
            found.push(&rest[start..start + 2 + end + 2]);
        }
        rest = &after[end + 2..];
    }
    found
}

/// YAML header text: one `"key": <JSON>` line per field. JSON is YAML flow
/// syntax, so every value (strings, lists, nested maps) parses as written.
pub fn yaml_header(fields: &Map<String, Value>) -> String {
    let mut out = String::from("---\n");
    for (key, value) in fields {
        out.push_str(&serde_json::to_string(key).unwrap_or_default());
        out.push_str(": ");
        out.push_str(&serde_json::to_string(value).unwrap_or_default());
        out.push('\n');
    }
    out.push_str("---\n\n");
    out
}

fn relative_dir(raw: &str, label: &str) -> Result<PathBuf, ApiError> {
    let path = Path::new(raw);
    if raw.is_empty()
        || path.is_absolute()
        || !path
            .components()
            .all(|component| matches!(component, Component::Normal(_)))
    {
        return Err(ApiError::bad_request(format!(
            "{label} must be a folder name under formbook/courts."
        )));
    }
    Ok(path.to_path_buf())
}

fn copy_dir(from: &Path, to: &Path) -> std::io::Result<()> {
    fs::create_dir_all(to)?;
    for entry in fs::read_dir(from)? {
        let entry = entry?;
        let kind = entry.file_type()?;
        let target = to.join(entry.file_name());
        if kind.is_dir() {
            copy_dir(&entry.path(), &target)?;
        } else if kind.is_file() {
            fs::copy(entry.path(), target)?;
        }
    }
    Ok(())
}

#[derive(Deserialize)]
struct RenderArgs {
    court: String,
    doctype: String,
    part: String,
    fields: Map<String, Value>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

pub fn prepare_render(args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: RenderArgs = serde_json::from_value(args).map_err(|error| {
        ApiError::bad_request(format!("Invalid arguments for render_template: {error}"))
    })?;
    if args.part != "caption" && args.part != "cover" {
        return Err(ApiError::bad_request(
            "part must be \"caption\" or \"cover\".",
        ));
    }
    let court = relative_dir(&args.court, "court")?;
    let doctype = relative_dir(&args.doctype, "doctype")?;
    if doctype.components().count() != 1 {
        return Err(ApiError::bad_request(
            "doctype must be a single folder name.",
        ));
    }
    let formbook = tools::formbook_dir(&state.payload_dir);
    let court_dir = formbook.join("courts").join(&court);
    let doctype_dir = court_dir.join(&doctype);
    if !court_dir.join("court.json").is_file() {
        return Err(ApiError::bad_request(format!(
            "Unknown court: {}",
            args.court
        )));
    }
    if !doctype_dir.join("typst").join("main.typ").is_file() {
        return Err(ApiError::bad_request(format!(
            "{} has no Typst template for {}.",
            args.court, args.doctype
        )));
    }
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let output_name = format!(
        "{}-{}-{}.pdf",
        args.court.replace('/', "-"),
        args.doctype,
        args.part
    );
    let fields = args.fields;
    Ok(Box::new(move |env: &OpEnv| {
        render(
            env,
            &formbook,
            &court,
            &doctype,
            &fields,
            &out_dir,
            &output_name,
        )
    }))
}

fn render(
    env: &OpEnv,
    formbook: &Path,
    court: &Path,
    doctype: &Path,
    fields: &Map<String, Value>,
    out_dir: &Path,
    output_name: &str,
) -> CallResult {
    let typst = tools::typst(&env.state.payload_dir)
        .ok_or_else(|| CallError::new("TOOLCHAIN_MISSING", "Typst is missing from the payload."))?;
    let stage = Stage::new(out_dir)?;
    // Typst reads only inside --root, so the template, formbook's lib/ and the
    // input sit together in the stage.
    let root = stage.path("root");
    let io_error = |error: std::io::Error| CallError::new("IO_ERROR", error.to_string());
    copy_dir(&formbook.join("lib"), &root.join("lib")).map_err(io_error)?;
    let template_dir = root.join("courts").join(court).join(doctype);
    let source_doctype = formbook.join("courts").join(court).join(doctype);
    copy_dir(&source_doctype, &template_dir).map_err(io_error)?;
    let markdown = yaml_header(fields) + &skeleton_body(&source_doctype);
    fs::write(root.join(SAMPLE_INPUT), markdown).map_err(io_error)?;

    let pdf = stage.path(output_name);
    let mut command = Command::new(&typst);
    command
        .arg("compile")
        .arg("--root")
        .arg(&root)
        .arg("--font-path")
        .arg(formbook.join("fonts"))
        .arg("--ignore-system-fonts")
        .arg("--diagnostic-format")
        .arg("short")
        .arg("--pages")
        .arg("1")
        // Typst turns tagging off for a page subset anyway; saying so keeps
        // its warning out of error messages.
        .arg("--no-pdf-tags");
    let packages = env.state.payload_dir.join("typst").join("packages");
    if packages.is_dir() {
        command.arg("--package-cache-path").arg(packages);
    }
    command
        .arg("--input")
        .arg(format!("sample={SAMPLE_INPUT}"))
        .arg(template_dir.join("typst").join("main.typ"))
        .arg(&pdf)
        .current_dir(&root)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped());
    engine_sidecar_core::configure_child_process(&mut command);
    let mut child = command
        .spawn()
        .map_err(|error| CallError::new("OP_FAILED", format!("Typst could not start: {error}")))?;
    let mut stderr = child.stderr.take().expect("piped stderr");
    let reader = thread::spawn(move || {
        let mut text = String::new();
        let _ = stderr.read_to_string(&mut text);
        text
    });
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {
                if env.cancel.load(Ordering::Relaxed) {
                    engine_sidecar_core::kill_process_tree(&mut child);
                    let _ = child.wait();
                    let _ = reader.join();
                    return Err(CallError::cancelled());
                }
                thread::sleep(Duration::from_millis(100));
            }
            Err(error) => {
                engine_sidecar_core::kill_process_tree(&mut child);
                let _ = child.wait();
                return Err(CallError::new("OP_FAILED", error.to_string()));
            }
        }
    };
    let message = reader.join().unwrap_or_default();
    if !status.success() || !pdf.is_file() {
        let root_text = format!("{}/", root.display());
        let message = message.replace(&root_text, "").trim().to_string();
        return Err(CallError::new(
            "OP_FAILED",
            if message.is_empty() {
                "Typst could not render the template.".to_string()
            } else {
                message
            },
        ));
    }
    env.check_cancelled()?;
    let path = stage.publish(&pdf, output_name)?;
    Ok(json!({ "path": path }))
}

/// `GET /templates` for a state.
pub fn list_for(state: &Arc<AppState>) -> Value {
    Value::Array(list(&tools::formbook_dir(&state.payload_dir)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_skeleton_keeps_headings_and_markers_but_no_sample_text() {
        let doctype = std::env::temp_dir().join(format!(
            "claude-pdf-skeleton-{}-{}",
            std::process::id(),
            &engine_sidecar_core::generate_auth_token()[..12]
        ));
        fs::create_dir_all(doctype.join("usage")).expect("usage dir");
        fs::write(
            doctype.join("usage/INPUT-complaint.md"),
            "---\ncase_number: \"1\"\n---\n# JURISDICTION\n\nThis is a core proceeding. {{consent}}\n\nPlaintiff Avery Sample says {not a marker} and {{ spaced }}.\n\n# COUNT I\n\nSample text.\n**Standard of review.** Example argument.\n",
        )
        .expect("sample");
        assert_eq!(
            skeleton_body(&doctype),
            "# JURISDICTION\n\n{{consent}}\n\n# COUNT I\n\n**Standard of review.**\n\n"
        );
        let _ = fs::remove_dir_all(&doctype);
    }

    #[test]
    fn header_is_json_flow_yaml() {
        let mut fields = Map::new();
        fields.insert("case_number".into(), json!("2026-0001"));
        fields.insert(
            "caption".into(),
            json!([{ "names": ["AVERY SAMPLE,"], "designation": "Plaintiff," }]),
        );
        assert_eq!(
            yaml_header(&fields),
            "---\n\"caption\": [{\"designation\":\"Plaintiff,\",\"names\":[\"AVERY SAMPLE,\"]}]\n\"case_number\": \"2026-0001\"\n---\n\n"
        );
    }

    #[test]
    fn frontmatter_split_and_fields() {
        let (header, body) =
            split_frontmatter("---\na: 1\nb:\n  - x\n---\n\n# ONE\ntext\n").expect("split");
        assert_eq!(header, "a: 1\nb:\n  - x\n");
        assert_eq!(body, "\n# ONE\ntext\n");
    }

    #[test]
    fn court_and_doctype_must_be_plain_relative_folders() {
        assert!(relative_dir("eighth-circuit/court-of-appeals", "court").is_ok());
        assert!(relative_dir("../etc", "court").is_err());
        assert!(relative_dir("/etc", "court").is_err());
        assert!(relative_dir("", "court").is_err());
    }
}
