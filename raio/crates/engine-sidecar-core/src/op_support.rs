//! Togavsu: shared path-op support moved here from the desktop shell.
//!
//! The Tauri shell (`apps/shell/src-tauri/src/path_ops.rs` and `mcp.rs`) and the
//! Togavsu module's headless server (`apps/serverd`) both wrap the path ops in
//! this crate. The pieces below used to live in the shell, tied to its Tauri
//! module only by location; they moved here unchanged so both hosts run the same
//! recipes, checks and limits instead of keeping two copies. The shell imports
//! them back under their old names.

use serde::Deserialize;
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::Read,
    path::Path,
    time::{Duration, SystemTime},
};

use crate::path_ops::{self as core_ops, DocumentFacts, OpResult, PathOpError, PathOpsToolchain};

/// The input file changed on disk while the op ran (typed like Phase 1's
/// range-read snapshot error so the UI can share the "reopen it" message).
pub const ERR_FILE_CHANGED: &str = "FILE_CHANGED";

pub const NODE_LANE_MAX_BYTES_ENV: &str = "RAIOPDF_NODE_LANE_MAX_BYTES";
pub const DEFAULT_NODE_LANE_MAX_BYTES: u64 = 400 * 1024 * 1024;
pub const NODE_LANE_HEAP_MB: u64 = 8192;

/// Node hardening flag applied to every one-shot child. It MUST travel via
/// `NODE_OPTIONS`: the launcher execs `node <entrypoint> <args...>`, so any
/// flag passed as a command-line argument lands AFTER the entrypoint where
/// Node treats it as an inert script argument — and it shifts the
/// `--one-shot` marker the runtime dispatches on. Passing it positionally
/// shipped in v0.1.0–v0.1.2 and broke every one-shot tool.
pub const NODE_SECURITY_FLAG: &str = "--disallow-code-generation-from-strings";

/// All `PrepPlanStepId`s from `packages/rules`, whether or not an op
/// implements them. The status response maps each one to its registered op
/// (or null), which is what makes the checklist rule closed-form [R7-1].
pub const ALL_FILING_STEPS: &[&str] = &[
    "remove-encryption",
    "normalize-pages",
    "sanitize-content",
    "scrub-metadata",
    "make-searchable",
    "flatten-forms",
    "convert-pdfa",
    "split-by-size",
];

/// Default large-document threshold: 50 MB. Files at or above this size are
/// opened as range-read grants instead of being materialized in memory.
pub const DEFAULT_LARGE_DOC_THRESHOLD_BYTES: u64 = 52_428_800;

/// The shell owns the threshold; the env override exists so testers can
/// exercise the streamed path with small fixtures. The value is returned with
/// open results so UI and shell always agree.
pub fn large_doc_threshold_bytes() -> u64 {
    threshold_from(
        std::env::var("RAIOPDF_LARGE_DOC_THRESHOLD_BYTES")
            .ok()
            .as_deref(),
    )
}

pub fn threshold_from(override_value: Option<&str>) -> u64 {
    override_value
        .and_then(|value| value.trim().parse::<u64>().ok())
        .filter(|value| *value > 0)
        .unwrap_or(DEFAULT_LARGE_DOC_THRESHOLD_BYTES)
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub struct InputSnapshot {
    pub len: u64,
    pub modified: Option<SystemTime>,
}

pub fn snapshot(path: &Path) -> OpResult<InputSnapshot> {
    let metadata = fs::metadata(path).map_err(|error| PathOpError {
        code: "IO_ERROR",
        message: format!("cannot stat input {}: {error}", path.display()),
    })?;
    Ok(InputSnapshot {
        len: metadata.len(),
        modified: metadata.modified().ok(),
    })
}

pub fn ensure_unchanged(path: &Path, before: InputSnapshot) -> OpResult<()> {
    let after = snapshot(path)?;
    if after != before {
        return Err(PathOpError {
            code: ERR_FILE_CHANGED,
            message: "This file changed on disk while the operation ran — reopen it.".to_string(),
        });
    }
    Ok(())
}

pub fn output_name(input: &Path, suffix: &str) -> String {
    let stem = input
        .file_stem()
        .and_then(|stem| stem.to_str())
        .unwrap_or("document");
    format!("{stem}-{suffix}.pdf")
}

/// The file name a Node-lane op writes: the caller's name reduced to its last
/// component, `fallback` when empty, and always ending in `.pdf`.
pub fn safe_pdf_output_name(requested: &str, fallback: &str) -> String {
    let base_output_name = Path::new(requested)
        .file_name()
        .and_then(|name| name.to_str())
        .filter(|name| !name.is_empty())
        .unwrap_or(fallback);
    if base_output_name.to_ascii_lowercase().ends_with(".pdf") {
        base_output_name.to_string()
    } else {
        format!("{base_output_name}.pdf")
    }
}

/// Streaming SHA-256 of a file, used to prove a source did not change.
pub fn sha256_file(path: &Path) -> OpResult<[u8; 32]> {
    let mut file = fs::File::open(path).map_err(|error| PathOpError {
        code: core_ops::ERR_IO,
        message: format!("could not read file for verification: {error}"),
    })?;
    let mut digest = Sha256::new();
    let mut buffer = [0_u8; 1024 * 1024];
    loop {
        let read = file.read(&mut buffer).map_err(|error| PathOpError {
            code: core_ops::ERR_IO,
            message: format!("could not hash file for verification: {error}"),
        })?;
        if read == 0 {
            break;
        }
        digest.update(&buffer[..read]);
    }
    Ok(digest.finalize().into())
}

pub fn node_lane_max_bytes() -> u64 {
    std::env::var(NODE_LANE_MAX_BYTES_ENV)
        .ok()
        .and_then(|value| value.parse::<u64>().ok())
        .filter(|value| *value > 0)
        .unwrap_or(DEFAULT_NODE_LANE_MAX_BYTES)
}

pub fn node_lane_timeout(input_size_bytes: u64) -> Duration {
    let chunks = input_size_bytes.div_ceil(50 * 1024 * 1024);
    Duration::from_secs(60 + chunks * 15)
}

pub fn node_options_heap_arg() -> String {
    // Only the lane-specific heap cap lives here; the security flag is owned
    // by the one-shot spawn choke point (`one_shot_node_options`), which
    // appends it to whatever this produces.
    let heap = format!("--max-old-space-size={NODE_LANE_HEAP_MB}");
    match std::env::var("NODE_OPTIONS") {
        Ok(existing) if !existing.trim().is_empty() => format!("{existing} {heap}"),
        _ => heap,
    }
}

/// This spawn choke point is the single owner of the security flag — callers
/// never add it themselves. The ambient-`NODE_OPTIONS` dedup below only guards
/// against a user's own environment already carrying the flag.
pub fn one_shot_node_options(explicit: Option<String>) -> String {
    let base = explicit.unwrap_or_else(|| match std::env::var("NODE_OPTIONS") {
        Ok(existing) if !existing.trim().is_empty() => existing,
        _ => String::new(),
    });
    if base
        .split_whitespace()
        .any(|flag| flag == NODE_SECURITY_FLAG)
    {
        base
    } else if base.is_empty() {
        NODE_SECURITY_FLAG.to_string()
    } else {
        format!("{base} {NODE_SECURITY_FLAG}")
    }
}

/// On a tool failure the one-shot MCP runtime writes a structured
/// `{ "ok": false, "error": { "code", "message", "action" } }` blob to stderr
/// (see apps/mcp `runOneShot` → `toolError`). Many of those failures are
/// user-correctable — a non-empty output folder, an unwritable destination — so
/// surfacing only a generic "please try again" strips the actionable guidance
/// and the retry can't succeed. Recover the child's `error.message` (which the
/// UI's `formatWorkflowError` then maps to friendly text) and fall back to the
/// generic line only when stderr isn't the expected shape.
pub fn sanitize_one_shot_failure(stderr: &[u8]) -> String {
    const GENERIC: &str = "RaioPDF couldn't complete that operation. Please try again.";
    let Ok(text) = std::str::from_utf8(stderr) else {
        return GENERIC.to_string();
    };
    // The structured payload is a single JSON line, but tolerate leading Node
    // warnings by scanning for the last line that parses with an error message.
    for line in text.lines().rev() {
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        let Ok(value) = serde_json::from_str::<serde_json::Value>(line) else {
            continue;
        };
        if let Some(message) = value
            .get("error")
            .and_then(|error| error.get("message"))
            .and_then(serde_json::Value::as_str)
            .map(str::trim)
            .filter(|message| !message.is_empty())
        {
            return message.to_string();
        }
    }
    GENERIC.to_string()
}

/// The `error` object a Node one-shot result carries when `ok` is false.
#[derive(Debug, Deserialize)]
pub struct NodeOneShotError {
    pub code: Option<String>,
    pub message: String,
    pub action: Option<String>,
}

pub fn format_node_one_shot_error(op: &str, error: Option<NodeOneShotError>) -> PathOpError {
    let Some(error) = error else {
        return PathOpError {
            code: core_ops::ERR_OP_FAILED,
            message: format!("{op} failed"),
        };
    };
    let message = match error.action {
        Some(action) => format!("{} {}", error.message, action),
        None => error.message,
    };
    let code = match error.code.as_deref() {
        Some("INVALID_ARGUMENT") => core_ops::ERR_INVALID_INPUT,
        Some("PATH_POLICY") => core_ops::ERR_INVALID_INPUT,
        _ => core_ops::ERR_OP_FAILED,
    };
    PathOpError { code, message }
}

/// Write the image and signature bytes of `apply_edits` entries to temp files in
/// `work_dir` and replace each `bytes` array with `{ "tempPath": ... }`, the
/// shape the Node one-shot `apply_edits` reads. Returns the bytes written.
pub fn materialize_apply_edit_temp_files(work_dir: &Path, edits: &mut [Value]) -> OpResult<u64> {
    let mut temp_size = 0_u64;

    for (index, edit) in edits.iter_mut().enumerate() {
        let object = edit.as_object_mut().ok_or_else(|| PathOpError {
            code: core_ops::ERR_INVALID_INPUT,
            message: "apply_edits edit entries must be objects".to_string(),
        })?;
        let edit_type = object
            .get("type")
            .and_then(Value::as_str)
            .ok_or_else(|| PathOpError {
                code: core_ops::ERR_INVALID_INPUT,
                message: "apply_edits edit entries must include a type".to_string(),
            })?
            .to_string();

        if edit_type != "image" && edit_type != "signature" {
            continue;
        }

        let bytes_value = object.remove("bytes").ok_or_else(|| PathOpError {
            code: core_ops::ERR_INVALID_INPUT,
            message: format!("{edit_type} edits must include bytes"),
        })?;
        let bytes: Vec<u8> = serde_json::from_value(bytes_value).map_err(|error| PathOpError {
            code: core_ops::ERR_INVALID_INPUT,
            message: format!("{edit_type} edit bytes must be a byte array: {error}"),
        })?;
        let extension = object
            .get("format")
            .and_then(Value::as_str)
            .filter(|format| *format == "jpeg" || *format == "png")
            .unwrap_or("bin");
        let temp_path = work_dir.join(format!("edit-{:03}.{extension}", index + 1));
        fs::write(&temp_path, &bytes).map_err(|error| PathOpError {
            code: core_ops::ERR_IO,
            message: format!("failed to write {edit_type} temp file: {error}"),
        })?;
        temp_size += bytes.len() as u64;
        let temp_path = temp_path
            .into_os_string()
            .into_string()
            .map_err(|_| PathOpError {
                code: core_ops::ERR_INVALID_INPUT,
                message: "Edit temp path is not valid UTF-8".to_string(),
            })?;
        object.insert(
            "bytes".to_string(),
            serde_json::json!({ "tempPath": temp_path }),
        );
    }

    Ok(temp_size)
}

/// The checks the selected-page editor runs before `replace_page`: refuse
/// documents whose other structures this version cannot prove it preserves,
/// and refuse a replacement whose geometry differs from the source page.
/// Returns the source facts for [`replace_page_verify_output`].
pub fn replace_page_preflight(
    toolchain: &PathOpsToolchain,
    input: &Path,
    replacement: &Path,
    page_index: u32,
) -> OpResult<DocumentFacts> {
    let invalid = |message: &str| PathOpError {
        code: core_ops::ERR_INVALID_INPUT,
        message: message.to_string(),
    };
    let source_facts = core_ops::document_facts(toolchain, input)?;
    if source_facts.encrypted {
        return Err(invalid(
            "Selected-page editing is unavailable for encrypted PDFs.",
        ));
    }
    if source_facts.pdfa_claimed {
        return Err(invalid("Selected-page editing is unavailable for PDF/A files because the page replacement cannot preserve the archival claim."));
    }
    let signatures = &source_facts.signature_detection;
    if signatures.standard_acro_form_signature_count > 0
        || signatures.has_byte_range_or_contents_markers
        || signatures.has_certification_dictionary
    {
        return Err(invalid(
            "Selected-page editing is unavailable for signed PDFs.",
        ));
    }
    let unsupported_structure = if source_facts.has_acro_form {
        Some("forms")
    } else if source_facts.has_tagged_structure {
        Some("tagged document structure")
    } else if source_facts.has_embedded_files {
        Some("embedded attachments")
    } else if source_facts.has_annotations {
        Some("page annotations")
    } else {
        None
    };
    if let Some(label) = unsupported_structure {
        return Err(invalid(&format!("Selected-page editing is unavailable for PDFs with {label}; this version cannot verify their preservation.")));
    }
    let source_page = source_facts
        .pages
        .get(page_index as usize)
        .ok_or_else(|| invalid("selected page is outside the document"))?;
    let replacement_facts = core_ops::document_facts(toolchain, replacement)?;
    let replacement_page = replacement_facts
        .pages
        .first()
        .ok_or_else(|| invalid("replacement PDF has no page"))?;
    if replacement_facts.page_count != 1
        || replacement_page.media_box != source_page.media_box
        || replacement_page.rotate != source_page.rotate
    {
        return Err(invalid(
            "The edited page no longer matches the source page geometry.",
        ));
    }
    Ok(source_facts)
}

/// The checks the selected-page editor runs on the `replace_page` output:
/// same page count, and the edited page keeps the source geometry. Returns
/// the output page count.
pub fn replace_page_verify_output(
    toolchain: &PathOpsToolchain,
    source_facts: &DocumentFacts,
    page_index: u32,
    output_path: &Path,
) -> OpResult<u32> {
    let failed = |message: &str| PathOpError {
        code: core_ops::ERR_OP_FAILED,
        message: message.to_string(),
    };
    let source_page = source_facts
        .pages
        .get(page_index as usize)
        .ok_or_else(|| failed("The completed PDF is missing the edited page."))?;
    let output_facts = core_ops::document_facts(toolchain, output_path)?;
    if output_facts.page_count != source_facts.page_count {
        return Err(failed("The completed PDF has an unexpected page count."));
    }
    let output_page = output_facts
        .pages
        .get(page_index as usize)
        .ok_or_else(|| failed("The completed PDF is missing the edited page."))?;
    if output_page.media_box != source_page.media_box || output_page.rotate != source_page.rotate {
        return Err(failed(
            "The completed PDF changed the edited page geometry.",
        ));
    }
    Ok(output_facts.page_count)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn safe_output_name_keeps_only_the_last_component_and_adds_pdf() {
        assert_eq!(
            safe_pdf_output_name("../../etc/passwd", "x.pdf"),
            "passwd.pdf"
        );
        assert_eq!(safe_pdf_output_name("", "binder.pdf"), "binder.pdf");
        assert_eq!(
            safe_pdf_output_name("Binder.PDF", "binder.pdf"),
            "Binder.PDF"
        );
    }

    #[test]
    fn one_shot_error_codes_map_to_path_op_codes() {
        let error = format_node_one_shot_error(
            "build_binder",
            Some(NodeOneShotError {
                code: Some("PATH_POLICY".to_string()),
                message: "Path contains a symlink component.".to_string(),
                action: Some("Choose the real path.".to_string()),
            }),
        );
        assert_eq!(error.code, core_ops::ERR_INVALID_INPUT);
        assert_eq!(
            error.message,
            "Path contains a symlink component. Choose the real path."
        );
        assert_eq!(
            format_node_one_shot_error("apply_edits", None).code,
            core_ops::ERR_OP_FAILED
        );
    }

    #[test]
    fn ensure_unchanged_detects_a_length_change() {
        // Togavsu: scratch folders carry AGENTS.md's claude-pdf- prefix.
        let dir =
            std::env::temp_dir().join(format!("claude-pdf-op-support-{}", std::process::id()));
        assert!(dir
            .file_name()
            .and_then(|name| name.to_str())
            .is_some_and(|name| name.starts_with("claude-pdf-")));
        fs::create_dir_all(&dir).expect("dir");
        let file = dir.join("a.pdf");
        fs::write(&file, b"one").expect("write");
        let before = snapshot(&file).expect("snapshot");
        fs::write(&file, b"three").expect("rewrite");
        assert_eq!(
            ensure_unchanged(&file, before).expect_err("changed").code,
            ERR_FILE_CHANGED
        );
        fs::remove_dir_all(dir).expect("cleanup");
    }
}
