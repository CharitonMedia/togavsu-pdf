//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! Finding the bundled programs. The payload layout is engine-sidecar-core's
//! (`runtime::find_payload_tool`), plus `typst/` for formbook rendering. When a
//! program is not in the payload, the `RAIOPDF_ENGINE_*` overrides the core
//! already honors are used, then `PATH`. The module image carries qpdf,
//! Ghostscript and Tesseract in the payload, built from RaioPDF's pinned
//! sources, and has none of them on `PATH`.

use engine_sidecar_core::{
    path_ops::PathOpsToolchain,
    runtime::{find_payload_tool, PayloadTool, RuntimePlatform},
};
use serde_json::{json, Value};
use std::{
    env,
    path::{Path, PathBuf},
    process::{Command, Stdio},
};

pub fn which(name: &str) -> Option<PathBuf> {
    let path = env::var_os("PATH")?;
    env::split_paths(&path)
        .map(|dir| dir.join(name))
        .find(|candidate| candidate.is_file())
}

fn env_file(key: &str) -> Option<PathBuf> {
    env::var_os(key)
        .map(PathBuf::from)
        .filter(|path| path.is_file())
}

fn payload_tool(payload: &Path, tool: PayloadTool) -> Option<PathBuf> {
    find_payload_tool(payload, tool, RuntimePlatform::current())
}

/// Make the tools this server finds outside the payload (env overrides or
/// PATH) visible to the shared engine's `/local/*` handlers too. Those use
/// `PathOpsToolchain::discover`, which reads the payload and the
/// `RAIOPDF_ENGINE_*` overrides but not PATH, so a tool installed only on PATH
/// gets its override set here. A tool the payload carries, or an override
/// already set, is left alone. Call before any thread starts.
pub fn export_for_shared_engine(payload: &Path) {
    let resolved = toolchain(payload);
    let bundled = if payload.is_dir() {
        PathOpsToolchain::from_payload_dir(payload)
    } else {
        PathOpsToolchain::default()
    };
    for (key, found, in_payload) in [
        ("RAIOPDF_ENGINE_QPDF", resolved.qpdf, bundled.qpdf),
        (
            "RAIOPDF_ENGINE_GHOSTSCRIPT",
            resolved.ghostscript,
            bundled.ghostscript,
        ),
        (
            "RAIOPDF_ENGINE_OCRMYPDF",
            resolved.ocrmypdf,
            bundled.ocrmypdf,
        ),
    ] {
        if in_payload.is_some() || env_file(key).is_some() {
            continue;
        }
        if let Some(path) = found {
            env::set_var(key, path);
        }
    }
}

/// The path-op toolchain: payload first, then env overrides, then PATH.
pub fn toolchain(payload: &Path) -> PathOpsToolchain {
    let mut toolchain = if payload.is_dir() {
        PathOpsToolchain::from_payload_dir(payload)
    } else {
        PathOpsToolchain::default()
    };
    if toolchain.qpdf.is_none() {
        toolchain.qpdf = env_file("RAIOPDF_ENGINE_QPDF").or_else(|| which("qpdf"));
    }
    if toolchain.ghostscript.is_none() {
        toolchain.ghostscript = env_file("RAIOPDF_ENGINE_GHOSTSCRIPT").or_else(|| which("gs"));
    }
    if toolchain.ocrmypdf.is_none() {
        toolchain.ocrmypdf = env_file("RAIOPDF_ENGINE_OCRMYPDF").or_else(|| which("ocrmypdf"));
        // A plain OCRmyPDF only speaks the CLI contract; use the progress
        // wrapper only when one is named explicitly (as the core does).
        if toolchain.ocrmypdf.is_some() {
            toolchain.ocr_progress = env_file("RAIOPDF_ENGINE_OCR_PROGRESS");
        }
    }
    toolchain
}

pub fn node(payload: &Path) -> Option<PathBuf> {
    payload_tool(payload, PayloadTool::Node)
}

pub fn mcp_entrypoint(payload: &Path) -> PathBuf {
    payload.join("mcp").join("app").join("index.mjs")
}

pub fn typst(payload: &Path) -> Option<PathBuf> {
    [
        payload.join("typst").join("typst"),
        payload.join("typst").join("bin").join("typst"),
    ]
    .into_iter()
    .find(|candidate| candidate.is_file())
    .or_else(|| env_file("RAIOPDF_TYPST"))
    .or_else(|| which("typst"))
}

pub fn formbook_dir(payload: &Path) -> PathBuf {
    payload.join("formbook")
}

fn java(payload: &Path) -> Option<PathBuf> {
    payload_tool(payload, PayloadTool::Java)
        .or_else(|| env_file("RAIOPDF_ENGINE_JAVA"))
        .or_else(|| which("java"))
}

fn tesseract(payload: &Path) -> Option<PathBuf> {
    payload_tool(payload, PayloadTool::Tesseract).or_else(|| which("tesseract"))
}

/// First non-empty line a program prints for its version flag (stdout, then
/// stderr, because `java -version` writes to stderr).
fn version_of(program: Option<PathBuf>, flag: &str) -> Value {
    let Some(program) = program else {
        return Value::Null;
    };
    let output = Command::new(&program)
        .arg(flag)
        .stdin(Stdio::null())
        .output();
    let Ok(output) = output else {
        return Value::Null;
    };
    let text = if output.stdout.iter().any(|byte| !byte.is_ascii_whitespace()) {
        String::from_utf8_lossy(&output.stdout).to_string()
    } else {
        String::from_utf8_lossy(&output.stderr).to_string()
    };
    text.lines()
        .map(str::trim)
        .find(|line| !line.is_empty())
        .map_or(Value::Null, |line| Value::String(line.to_string()))
}

pub fn versions(payload: &Path) -> Value {
    let toolchain = toolchain(payload);
    json!({
        "java": version_of(java(payload), "-version"),
        "qpdf": version_of(toolchain.qpdf, "--version"),
        "gs": version_of(toolchain.ghostscript, "--version"),
        "ocrmypdf": version_of(toolchain.ocrmypdf, "--version"),
        "tesseract": version_of(tesseract(payload), "--version"),
        "node": version_of(node(payload), "--version"),
        "typst": version_of(typst(payload), "--version"),
    })
}
