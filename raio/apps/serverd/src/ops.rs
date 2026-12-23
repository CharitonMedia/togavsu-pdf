//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! `POST /ops/{op}`: the desktop shell's path ops (apps/shell `path_ops.rs`)
//! with file grants replaced by paths inside the work folder and output grants
//! replaced by paths inside `output_dir`. Each op runs the same core recipe,
//! the same input-drift checks and the same verification as the shell. An op
//! writes into a private staging folder inside `output_dir` and publishes only
//! after every check passed, without replacing an existing file; on any error
//! or cancel the staging folder is deleted, so no unverified or partial output
//! is ever left where the caller looks.

use engine_sidecar_core::{
    op_support::{
        self, ensure_unchanged, format_node_one_shot_error, node_options_heap_arg, output_name,
        safe_pdf_output_name, sha256_file, snapshot, NodeOneShotError, ALL_FILING_STEPS,
        ERR_FILE_CHANGED, NODE_LANE_HEAP_MB, NODE_SECURITY_FLAG,
    },
    package_commands,
    path_ops::{self as core_ops, OpResult, PathOpError, PathOpsToolchain},
};
use serde::{de::DeserializeOwned, Deserialize};
use serde_json::{json, Value};
use std::{
    collections::BTreeMap,
    fs,
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc::Sender,
        Arc,
    },
    time::Instant,
};

use crate::{
    http::ApiError,
    node_lane::{self, LaneError},
    templates, tools, AppState,
};

/// Every op `/ops/{op}` accepts.
pub const OPS: &[&str] = &[
    "page_count",
    "document_facts",
    "inspect_protection",
    "protect",
    "decrypt",
    "extract_pages",
    "merge",
    "insert_pages",
    "replace_page",
    "split_by_max_bytes",
    "repair",
    "linearize",
    "compress",
    "scrub_metadata",
    "bates_stamp",
    "page_numbers",
    "watermark",
    "sanitize",
    "normalize",
    "ocr",
    "redact_areas",
    "prepare_filing",
    "build_binder",
    "apply_edits",
    "pdfa_convert",
    "replace_text",
    "table_of_authorities",
    "status",
    "render_template",
    // Togavsu: the shell commands that run the same way (docs/contracts/serverd.md).
    "build_production_set",
    "batch_cleanup",
    "build_filing_packet",
    "read_production_continuation",
    "diagnostics_scrub_text",
];

/// Ops whose arguments carry a password: their argument errors never echo
/// values back.
const SECRET_OPS: &[&str] = &["protect", "decrypt", "inspect_protection", "prepare_filing"];

pub const OCR_PROGRESS_EVENT: &str = "raiopdf-ocr-progress";
pub const PROTECT_PROGRESS_EVENT: &str = "raiopdf-protect-progress";

#[derive(Debug, Clone, PartialEq)]
pub struct CallError {
    pub code: String,
    pub message: String,
}

impl CallError {
    pub fn new(code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
        }
    }

    pub fn cancelled() -> Self {
        Self::new(core_ops::ERR_CANCELLED, "Operation was cancelled.")
    }
}

impl From<PathOpError> for CallError {
    fn from(error: PathOpError) -> Self {
        Self::new(error.code, error.message)
    }
}

pub type CallResult = Result<Value, CallError>;

/// What a running call can reach.
pub struct OpEnv {
    pub state: Arc<AppState>,
    pub job_id: String,
    pub cancel: Arc<AtomicBool>,
    pub events: Sender<Value>,
}

impl OpEnv {
    pub fn toolchain(&self) -> PathOpsToolchain {
        tools::toolchain(&self.state.payload_dir)
    }

    pub fn cancelled(&self) -> bool {
        self.cancel.load(Ordering::Relaxed)
    }

    pub fn check_cancelled(&self) -> Result<(), CallError> {
        if self.cancelled() {
            Err(CallError::cancelled())
        } else {
            Ok(())
        }
    }

    pub fn progress(&self, payload: Value) {
        let _ = self.events.send(payload);
    }

    fn ocr_progress_sink(&self) -> impl FnMut(core_ops::OcrProgress) + Send + 'static {
        let events = self.events.clone();
        let job_token = self.job_id.clone();
        move |progress: core_ops::OcrProgress| {
            let _ = events.send(json!({
                "event": OCR_PROGRESS_EVENT,
                "jobToken": job_token,
                "phase": progress.phase,
                "description": progress.description,
                "completed": progress.completed,
                "total": progress.total,
                "unit": progress.unit,
            }));
        }
    }
}

pub type Prepared = Box<dyn FnOnce(&OpEnv) -> CallResult + Send>;

fn parse<T: DeserializeOwned>(op: &str, args: Value) -> Result<T, ApiError> {
    serde_json::from_value(args).map_err(|error| {
        if SECRET_OPS.contains(&op) {
            ApiError::bad_request(format!("Invalid arguments for {op}."))
        } else {
            ApiError::bad_request(format!("Invalid arguments for {op}: {error}"))
        }
    })
}

// ---------------------------------------------------------------------------
// Argument shapes: the Tauri command arguments (camelCase, as the UI sends
// them) with grants holding paths and an `output_dir` for outputs.
// ---------------------------------------------------------------------------

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct InputArgs {
    #[serde(alias = "path")]
    grant: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct SingleArgs {
    #[serde(alias = "path")]
    grant: String,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    password: Option<String>,
    #[serde(default)]
    page_indexes: Option<Vec<u32>>,
    #[serde(default)]
    mode: Option<core_ops::OcrMode>,
    #[serde(default)]
    languages: Option<Vec<String>>,
    #[serde(default)]
    deskew: Option<bool>,
    #[serde(default)]
    options: Option<Value>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct InspectArgs {
    #[serde(alias = "path")]
    grant: String,
    password: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ProtectArgs {
    #[serde(alias = "path", alias = "grant")]
    input_grant: String,
    open_password: String,
    allow_printing: bool,
    allow_copying: bool,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    output_name: Option<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct MergeArgs {
    #[serde(alias = "paths")]
    input_grants: Vec<String>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct InsertArgs {
    #[serde(alias = "path")]
    grant: String,
    insert_grant: String,
    at_index: u32,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ReplaceArgs {
    #[serde(alias = "path")]
    grant: String,
    replacement_grant: String,
    page_index: u32,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct SplitArgs {
    #[serde(alias = "path")]
    grant: String,
    max_bytes: u64,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct RedactArgs {
    #[serde(alias = "path")]
    grant: String,
    areas: Vec<core_ops::RedactArea>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct FilingArgs {
    #[serde(alias = "path")]
    grant: String,
    plan: core_ops::PrepareFilingPlan,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(
    tag = "kind",
    rename_all = "camelCase",
    rename_all_fields = "camelCase"
)]
enum ExhibitArg {
    Bytes {
        bytes: Vec<u8>,
        label: String,
        description: Option<String>,
        source_file_name: Option<String>,
    },
    Grant {
        // The shell's sizeBytes and pageCount are accepted and ignored: the
        // size is read from the file, as the shell does when they differ.
        #[serde(alias = "path")]
        grant: String,
        label: String,
        description: Option<String>,
        source_file_name: Option<String>,
    },
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct BinderArgs {
    #[serde(alias = "path")]
    grant: String,
    exhibits: Vec<ExhibitArg>,
    options: Value,
    output_name: String,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApplyEditsPayloadArg {
    edits: Vec<Value>,
    #[serde(default)]
    apply_options: Option<Value>,
    #[serde(default)]
    flatten: bool,
    output_name: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ApplyEditsArgs {
    #[serde(alias = "path")]
    grant: String,
    payload: ApplyEditsPayloadArg,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct PdfAConvertArgs {
    #[serde(alias = "path")]
    grant: String,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    flavor: Option<String>,
    #[serde(default)]
    strict: Option<bool>,
}

#[derive(Deserialize, serde::Serialize)]
#[serde(rename_all = "camelCase")]
struct ReplaceTextOperationArg {
    find: String,
    replace: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ReplaceTextArgs {
    #[serde(alias = "path")]
    grant: String,
    operations: Vec<ReplaceTextOperationArg>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    whole_word: Option<bool>,
    #[serde(default)]
    page_indexes: Option<Value>,
    #[serde(default)]
    allow_signature_invalidation: Option<bool>,
    #[serde(default, rename = "allowPdfAIdentificationRemoval")]
    allow_pdf_a_identification_removal: Option<bool>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct TableOfAuthoritiesArgs {
    #[serde(alias = "path")]
    grant: String,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    entries: Option<Vec<Value>>,
    #[serde(default)]
    title: Option<String>,
    #[serde(default)]
    passim_threshold: Option<u32>,
    #[serde(default)]
    prepend: Option<bool>,
}

// ---------------------------------------------------------------------------
// Staging and publication
// ---------------------------------------------------------------------------

/// A private folder inside `output_dir` that holds an op's work. Removed when
/// dropped; only [`Stage::publish`] moves a file out of it.
pub struct Stage {
    dir: PathBuf,
    out_dir: PathBuf,
}

impl Stage {
    pub fn new(out_dir: &Path) -> OpResult<Self> {
        let dir = out_dir.join(format!(
            ".raio-stage-{}",
            &engine_sidecar_core::generate_auth_token()[..16]
        ));
        core_ops::create_private_dir(&dir)?;
        Ok(Self {
            dir,
            out_dir: out_dir.to_path_buf(),
        })
    }

    pub fn dir(&self) -> &Path {
        &self.dir
    }

    pub fn path(&self, name: &str) -> PathBuf {
        self.dir.join(name)
    }

    /// Move `staged` (a file in this stage) to `output_dir/<name>`. A hard
    /// link never replaces an existing file, so an output can't clobber one.
    pub fn publish(&self, staged: &Path, name: &str) -> OpResult<PathBuf> {
        let destination = self.out_dir.join(name);
        fs::hard_link(staged, &destination).map_err(|error| {
            if error.kind() == std::io::ErrorKind::AlreadyExists {
                PathOpError {
                    code: core_ops::ERR_INVALID_INPUT,
                    message: format!("An output named {name} already exists in output_dir."),
                }
            } else {
                PathOpError {
                    code: core_ops::ERR_IO,
                    message: format!("could not publish output: {error}"),
                }
            }
        })?;
        let _ = fs::remove_file(staged);
        Ok(destination)
    }
}

impl Drop for Stage {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.dir);
    }
}

fn file_size(path: &Path) -> OpResult<u64> {
    fs::metadata(path)
        .map(|metadata| metadata.len())
        .map_err(|error| PathOpError {
            code: "IO_ERROR",
            message: format!("cannot stat output: {error}"),
        })
}

fn file_name(path: &Path, fallback: &str) -> String {
    path.file_name()
        .and_then(|name| name.to_str())
        .unwrap_or(fallback)
        .to_string()
}

fn op_report(
    op: &str,
    tool: &str,
    started: Instant,
    input_size: u64,
    output_size: u64,
    notes: Vec<String>,
) -> Value {
    json!({
        "op": op,
        "tool": tool,
        "durationMs": started.elapsed().as_millis() as u64,
        "inputSizeBytes": input_size,
        "outputSizeBytes": output_size,
        "notes": notes,
    })
}

fn output_json(path: &Path, name: &str, size: u64, page_count: u32, report: Value) -> Value {
    json!({
        "path": path,
        "name": name,
        "sizeBytes": size,
        "pageCount": page_count,
        "opReport": report,
    })
}

/// The shell's split-part descriptor with the grant replaced by a path.
/// All or nothing: when one part can't be published, the parts this call
/// already published are removed again, so a failed call leaves no output.
/// Files that were in `output_dir` before the call are never touched (publish
/// refuses to replace one).
fn publish_parts(stage: &Stage, parts: Vec<core_ops::SplitPartFile>) -> OpResult<Vec<Value>> {
    let mut published: Vec<PathBuf> = Vec::with_capacity(parts.len());
    let mut descriptors = Vec::with_capacity(parts.len());
    for part in parts {
        let name = file_name(&part.path, "part.pdf");
        let path = match stage.publish(&part.path, &name) {
            Ok(path) => path,
            Err(error) => {
                for path in &published {
                    let _ = fs::remove_file(path);
                }
                return Err(error);
            }
        };
        published.push(path.clone());
        descriptors.push(json!({
            "path": path,
            "name": name,
            "pageIndexes": (part.first_page_index..=part.last_page_index).collect::<Vec<_>>(),
            "byteLength": part.byte_length,
            "oversized": part.oversized,
        }));
    }
    Ok(descriptors)
}

struct OpSpec {
    op_name: &'static str,
    tool: &'static str,
    suffix: &'static str,
    notes: Vec<String>,
}

impl OpSpec {
    fn new(op_name: &'static str, tool: &'static str, suffix: &'static str) -> Self {
        Self {
            op_name,
            tool,
            suffix,
            notes: Vec::new(),
        }
    }

    fn note(mut self, note: &str) -> Self {
        self.notes.push(note.to_string());
        self
    }
}

type SingleOp =
    Box<dyn FnOnce(&OpEnv, &PathOpsToolchain, &Path, &Path, &Path) -> OpResult<()> + Send>;

/// The shell's `run_single_output_op`: snapshot the input, run the op into
/// the stage, verify the input did not change, page-count the output, publish.
fn run_single(env: &OpEnv, input: &Path, out_dir: &Path, spec: OpSpec, op: SingleOp) -> CallResult {
    let toolchain = env.toolchain();
    let stage = Stage::new(out_dir)?;
    let name = output_name(input, spec.suffix);
    let staged = stage.path(&name);
    let before = snapshot(input)?;
    let started = Instant::now();
    op(env, &toolchain, input, &staged, stage.dir())?;
    ensure_unchanged(input, before)?;
    let page_count = core_ops::page_count(&toolchain, &staged)?;
    let size = file_size(&staged)?;
    env.check_cancelled()?;
    let path = stage.publish(&staged, &name)?;
    Ok(output_json(
        &path,
        &name,
        size,
        page_count,
        op_report(
            spec.op_name,
            spec.tool,
            started,
            before.len,
            size,
            spec.notes,
        ),
    ))
}

fn options<T: DeserializeOwned>(op: &str, options: Option<Value>) -> Result<T, ApiError> {
    parse(op, options.unwrap_or(Value::Null))
}

// ---------------------------------------------------------------------------
// Dispatch
// ---------------------------------------------------------------------------

/// Check an op's arguments and paths and return the call to run. Every error
/// here happens before anything runs.
pub fn prepare(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    if !OPS.contains(&op) {
        return Err(ApiError::new(
            404,
            "UNKNOWN_OP",
            format!("Unknown op: {op}"),
        ));
    }
    let jail = &state.jail;
    match op {
        "status" => Ok(Box::new(|env: &OpEnv| Ok(status(env)))),
        "page_count" => {
            let args: InputArgs = parse(op, args)?;
            let input = jail.input_file(&args.grant, "grant")?;
            Ok(Box::new(move |env: &OpEnv| {
                // The tool run can't be interrupted; a call cancelled during it
                // still ends cancelled.
                let page_count = core_ops::page_count(&env.toolchain(), &input);
                env.check_cancelled()?;
                Ok(json!({ "pageCount": page_count? }))
            }))
        }
        "document_facts" => {
            let args: InputArgs = parse(op, args)?;
            let input = jail.input_file(&args.grant, "grant")?;
            Ok(Box::new(move |env: &OpEnv| {
                let facts = core_ops::document_facts(&env.toolchain(), &input);
                env.check_cancelled()?;
                Ok(serde_json::to_value(facts?).unwrap_or(Value::Null))
            }))
        }
        "inspect_protection" => {
            let args: InspectArgs = parse(op, args)?;
            let input = jail.input_file(&args.grant, "grant")?;
            let password = args.password;
            Ok(Box::new(move |env: &OpEnv| {
                let facts = core_ops::inspect_protection(
                    &env.toolchain(),
                    &input,
                    &password,
                    Some(Arc::clone(&env.cancel)),
                )?;
                Ok(serde_json::to_value(facts).unwrap_or(Value::Null))
            }))
        }
        "protect" => prepare_protect(op, args, state),
        "merge" => prepare_merge(op, args, state),
        "insert_pages" => prepare_insert(op, args, state),
        "replace_page" => prepare_replace(op, args, state),
        "split_by_max_bytes" => prepare_split(op, args, state),
        "redact_areas" => prepare_redact(op, args, state),
        "prepare_filing" => prepare_filing(op, args, state),
        "build_binder" => prepare_binder(op, args, state),
        "apply_edits" => prepare_apply_edits(op, args, state),
        "pdfa_convert" => prepare_pdfa_convert(op, args, state),
        "replace_text" => prepare_replace_text(op, args, state),
        "table_of_authorities" => prepare_table_of_authorities(op, args, state),
        "render_template" => templates::prepare_render(args, state),
        "build_production_set" => prepare_production_set(op, args, state),
        "batch_cleanup" => prepare_batch_cleanup(op, args, state),
        "build_filing_packet" => prepare_filing_packet(op, args, state),
        "read_production_continuation" => prepare_continuation(op, args, state),
        "diagnostics_scrub_text" => prepare_scrub(op, args),
        _ => prepare_single(op, args, state),
    }
}

fn prepare_single(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: SingleArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let stamped = "stamped via a generated text overlay + one qpdf --overlay pass";
    let (spec, run): (OpSpec, SingleOp) = match op {
        "decrypt" => {
            let password = args
                .password
                .ok_or_else(|| ApiError::bad_request("Invalid arguments for decrypt."))?;
            (
                OpSpec::new("decrypt", "qpdf", "decrypted"),
                Box::new(move |_env, toolchain, input, output, work_dir| {
                    core_ops::decrypt(toolchain, input, &password, output, work_dir)
                }),
            )
        }
        "extract_pages" => {
            let page_indexes = args.page_indexes.ok_or_else(|| {
                ApiError::bad_request("Invalid arguments for extract_pages: missing pageIndexes")
            })?;
            (
                OpSpec::new("extract_pages", "qpdf", "extract"),
                Box::new(move |_env, toolchain, input, output, _work_dir| {
                    core_ops::extract_pages(toolchain, input, &page_indexes, output)
                }),
            )
        }
        "ocr" => {
            // Older callers omit the mode — default to the text-preserving pass.
            let mode = args.mode.unwrap_or_default();
            let mut ocr_options = core_ops::OcrOptions {
                mode,
                page_indexes: args.page_indexes.unwrap_or_default(),
                ..Default::default()
            };
            if let Some(languages) = args.languages.filter(|languages| !languages.is_empty()) {
                ocr_options.languages = languages;
            }
            if let Some(deskew) = args.deskew {
                ocr_options.deskew = deskew;
            }
            let force_ocr_note = if ocr_options.page_indexes.is_empty() {
                "text layer rebuilt from scratch (--force-ocr); every page is re-rendered"
            } else {
                "text layer rebuilt from scratch (--force-ocr); OCR-selected pages are re-rendered"
            };
            let spec = match mode {
                core_ops::OcrMode::SkipText => OpSpec::new("ocr", "ocrmypdf", "ocr")
                    .note("existing text layers are kept (--skip-text)"),
                core_ops::OcrMode::ForceOcr => {
                    OpSpec::new("ocr", "ocrmypdf", "ocr").note(force_ocr_note)
                }
            };
            (
                spec,
                Box::new(move |env, toolchain, input, output, _work_dir| {
                    core_ops::ocr_with_options_and_progress_cancelable(
                        toolchain,
                        input,
                        output,
                        &ocr_options,
                        env.ocr_progress_sink(),
                        Some(Arc::clone(&env.cancel)),
                    )
                }),
            )
        }
        "bates_stamp" => {
            let stamp: core_ops::BatesStampOptions = options(op, args.options)?;
            (
                OpSpec::new("bates_stamp", "qpdf", "bates").note(stamped),
                Box::new(move |_env, toolchain, input, output, work_dir| {
                    core_ops::bates_stamp(toolchain, input, &stamp, output, work_dir)
                }),
            )
        }
        "page_numbers" => {
            let numbers: core_ops::PageNumbersOptions = options(op, args.options)?;
            (
                OpSpec::new("page_numbers", "qpdf", "numbered").note(stamped),
                Box::new(move |_env, toolchain, input, output, work_dir| {
                    core_ops::page_numbers(toolchain, input, &numbers, output, work_dir)
                }),
            )
        }
        "watermark" => {
            let mark: core_ops::WatermarkOptions = options(op, args.options)?;
            (
                OpSpec::new("watermark", "qpdf", "watermarked").note(stamped),
                Box::new(move |_env, toolchain, input, output, work_dir| {
                    core_ops::watermark(toolchain, input, &mark, output, work_dir)
                }),
            )
        }
        "repair" => (
            OpSpec::new("repair", "qpdf", "repaired"),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::repair(toolchain, input, output)
            }),
        ),
        "linearize" => (
            OpSpec::new("linearize", "qpdf", "linearized"),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::linearize(toolchain, input, output)
            }),
        ),
        "compress" => (
            OpSpec::new("compress", "qpdf", "compressed")
                .note("stream-level recompression; image downsampling is a later variant"),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::compress(toolchain, input, output)
            }),
        ),
        "sanitize" => (
            OpSpec::new("sanitize", "ghostscript", "sanitized").note(
                "pdfwrite rewrite: document JavaScript, embedded files, and launch actions do not survive",
            ),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::sanitize(toolchain, input, output)
            }),
        ),
        "normalize" => (
            OpSpec::new("normalize_to_letter_portrait", "ghostscript", "normalized"),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::normalize_to_letter_portrait(toolchain, input, output)
            }),
        ),
        "scrub_metadata" => (
            OpSpec::new("scrub_metadata", "qpdf", "scrubbed")
                .note("Info dictionary and XMP metadata removed (qpdf retains ModDate)"),
            Box::new(|_env, toolchain, input, output, _work_dir| {
                core_ops::scrub_metadata(toolchain, input, output)
            }),
        ),
        other => {
            return Err(ApiError::new(404, "UNKNOWN_OP", format!("Unknown op: {other}")));
        }
    };
    Ok(Box::new(move |env: &OpEnv| {
        run_single(env, &input, &out_dir, spec, run)
    }))
}

fn prepare_protect(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: ProtectArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.input_grant, "inputGrant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let name = match args.output_name.as_deref() {
        Some(requested) => safe_pdf_output_name(requested, "protected.pdf"),
        None => output_name(&input, "protected"),
    };
    let password = args.open_password;
    let protection = core_ops::ProtectionOptions {
        allow_printing: args.allow_printing,
        allow_copying: args.allow_copying,
    };
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let input_before = snapshot(&input)?;
        let source_sha256 = sha256_file(&input)?;
        if out_dir.join(&name).exists() {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!("An output named {name} already exists in output_dir."),
            ));
        }
        env.progress(json!({
            "event": PROTECT_PROGRESS_EVENT,
            "jobToken": env.job_id,
            "phase": "encrypting",
        }));
        let stage = Stage::new(&out_dir)?;
        let candidate = stage.path("protected.pdf");
        let events = env.events.clone();
        let job_token = env.job_id.clone();
        let verification = core_ops::protect_with_verification_callback(
            &toolchain,
            &input,
            &password,
            &protection,
            &candidate,
            Some(Arc::clone(&env.cancel)),
            move || {
                let _ = events.send(json!({
                    "event": PROTECT_PROGRESS_EVENT,
                    "jobToken": job_token,
                    "phase": "verifying",
                }));
            },
        )?;
        ensure_unchanged(&input, input_before)?;
        if sha256_file(&input)? != source_sha256 {
            return Err(CallError::new(
                ERR_FILE_CHANGED,
                "This file changed on disk — reopen it.",
            ));
        }
        env.check_cancelled()?;
        let path = stage.publish(&candidate, &name)?;
        Ok(json!({
            "path": path,
            "name": name,
            "verification": verification,
        }))
    }))
}

fn prepare_merge(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: MergeArgs = parse(op, args)?;
    let inputs = args
        .input_grants
        .iter()
        .map(|grant| state.jail.input_file(grant, "inputGrants"))
        .collect::<Result<Vec<_>, _>>()?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let stage = Stage::new(&out_dir)?;
        let name = "merged.pdf".to_string();
        let staged = stage.path(&name);
        // Snapshot every input up front and re-verify after qpdf finishes, as
        // the shell does, so a moving input can't produce a mixed PDF.
        let snapshots = inputs
            .iter()
            .map(|path| snapshot(path))
            .collect::<OpResult<Vec<_>>>()?;
        let input_size: u64 = snapshots.iter().map(|snapshot| snapshot.len).sum();
        let started = Instant::now();
        core_ops::merge(&toolchain, &inputs, &staged)?;
        for (input, before) in inputs.iter().zip(snapshots) {
            ensure_unchanged(input, before)?;
        }
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(output_json(
            &path,
            &name,
            size,
            page_count,
            op_report("merge", "qpdf", started, input_size, size, Vec::new()),
        ))
    }))
}

fn prepare_insert(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: InsertArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let insert = state.jail.input_file(&args.insert_grant, "insertGrant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let at_index = args.at_index;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "inserted");
        let staged = stage.path(&name);
        let input_before = snapshot(&input)?;
        let insert_before = snapshot(&insert)?;
        let started = Instant::now();
        core_ops::insert_pages(&toolchain, &input, &insert, at_index, &staged)?;
        ensure_unchanged(&input, input_before)?;
        ensure_unchanged(&insert, insert_before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(output_json(
            &path,
            &name,
            size,
            page_count,
            op_report(
                "insert_pages",
                "qpdf",
                started,
                input_before.len + insert_before.len,
                size,
                Vec::new(),
            ),
        ))
    }))
}

fn prepare_replace(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: ReplaceArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let replacement = state
        .jail
        .input_file(&args.replacement_grant, "replacementGrant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let page_index = args.page_index;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "page-replaced");
        let staged = stage.path(&name);
        let input_before = snapshot(&input)?;
        let replacement_before = snapshot(&replacement)?;
        let started = Instant::now();
        let source_facts =
            op_support::replace_page_preflight(&toolchain, &input, &replacement, page_index)?;
        core_ops::replace_page(&toolchain, &input, &replacement, page_index, &staged)?;
        ensure_unchanged(&input, input_before)?;
        ensure_unchanged(&replacement, replacement_before)?;
        let page_count =
            op_support::replace_page_verify_output(&toolchain, &source_facts, page_index, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(output_json(
            &path,
            &name,
            size,
            page_count,
            op_report(
                "replace_page",
                "qpdf",
                started,
                input_before.len + replacement_before.len,
                size,
                Vec::new(),
            ),
        ))
    }))
}

fn prepare_split(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: SplitArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let max_bytes = args.max_bytes;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let stage = Stage::new(&out_dir)?;
        let before = snapshot(&input)?;
        let started = Instant::now();
        let parts = core_ops::split_by_max_bytes(&toolchain, &input, max_bytes, stage.dir())?;
        ensure_unchanged(&input, before)?;
        env.check_cancelled()?;
        let total_output: u64 = parts.iter().map(|part| part.byte_length).sum();
        let parts = publish_parts(&stage, parts)?;
        Ok(json!({
            "parts": parts,
            "opReport": op_report("split_by_max_bytes", "qpdf", started, before.len, total_output, Vec::new()),
        }))
    }))
}

fn prepare_redact(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: RedactArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let areas = args.areas;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "redacted");
        let staged = stage.path(&name);
        let before = snapshot(&input)?;
        let started = Instant::now();
        // Fail closed: redact_areas deletes its output and errors when the
        // redaction can't be verified; nothing is published in that case.
        let verification =
            core_ops::redact_areas(&toolchain, &input, &areas, &staged, stage.dir())?;
        ensure_unchanged(&input, before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(json!({
            "path": path,
            "name": name,
            "sizeBytes": size,
            "pageCount": page_count,
            "verification": verification,
            "opReport": op_report(
                "redact_areas",
                "qpdf+ghostscript",
                started,
                before.len,
                size,
                vec!["redacted pages are rasterized; run OCR afterwards to restore searchable text on those pages".to_string()],
            ),
        }))
    }))
}

fn prepare_filing(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: FilingArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let plan = args.plan;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        // Intermediates live in a stage that is always deleted; final parts
        // live in a second stage and are published only on success.
        let work = Stage::new(&out_dir)?;
        let parts_stage = Stage::new(&out_dir)?;
        let before = snapshot(&input)?;
        let started = Instant::now();
        let outcome = core_ops::prepare_filing_cancelable(
            &toolchain,
            &input,
            &plan,
            work.dir(),
            parts_stage.dir(),
            env.ocr_progress_sink(),
            Some(Arc::clone(&env.cancel)),
        )?;
        ensure_unchanged(&input, before)?;
        env.check_cancelled()?;
        let total_output: u64 = outcome.parts.iter().map(|part| part.byte_length).sum();
        let parts = publish_parts(&parts_stage, outcome.parts)?;
        Ok(json!({
            "parts": parts,
            "factsReport": outcome.facts_report,
            "steps": outcome.steps,
            "opReport": op_report(
                "prepare_filing",
                "qpdf+ghostscript",
                started,
                before.len,
                total_output,
                vec!["output preflight recomputed from document_facts per part; checks qpdf cannot compute are not evaluated for very large files".to_string()],
            ),
        }))
    }))
}

fn lane_error(op: &str, error: LaneError) -> CallError {
    match error {
        LaneError::Missing(_) => CallError::new(
            core_ops::ERR_TOOLCHAIN_MISSING,
            "RaioPDF's built-in tools could not be started. Reinstall RaioPDF and try again.",
        ),
        LaneError::Cancelled => CallError::cancelled(),
        LaneError::Failed { message, .. } => CallError::new(core_ops::ERR_OP_FAILED, message),
        LaneError::Spawn(message) => CallError::new(core_ops::ERR_OP_FAILED, message),
        LaneError::BadOutput => CallError::new(
            core_ops::ERR_OP_FAILED,
            format!("RaioPDF couldn't finish {op}. Please try again."),
        ),
    }
}

/// The shell's checks on a Node-lane result: `ok`, and the output it wrote is
/// exactly the path asked for.
fn check_lane_output(
    op: &str,
    stdout: Value,
    expected: &Path,
    failure: &str,
) -> Result<(), CallError> {
    #[derive(Deserialize)]
    struct LaneOutput {
        ok: bool,
        error: Option<NodeOneShotError>,
        output: Option<String>,
    }
    let output: LaneOutput = serde_json::from_value(stdout)
        .map_err(|_| CallError::new(core_ops::ERR_OP_FAILED, failure))?;
    if !output.ok {
        return Err(format_node_one_shot_error(op, output.error).into());
    }
    if output.output.as_deref() != Some(expected.to_string_lossy().as_ref()) {
        return Err(CallError::new(core_ops::ERR_OP_FAILED, failure));
    }
    Ok(())
}

/// Togavsu: the shell's lane notes without its `timeout:` line; the server
/// sets no deadline (docs/contracts/serverd.md, "No deadline").
fn lane_notes() -> Vec<String> {
    vec![
        format!("Node heap capped with --max-old-space-size={NODE_LANE_HEAP_MB}"),
        format!("Node flag: {NODE_SECURITY_FLAG}"),
        "no deadline: runs until done or cancelled".to_string(),
    ]
}

fn prepare_binder(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: BinderArgs = parse(op, args)?;
    if args.exhibits.is_empty() {
        return Err(ApiError::bad_request(
            "Add at least one exhibit before combining.",
        ));
    }
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let mut exhibits = Vec::with_capacity(args.exhibits.len());
    for exhibit in args.exhibits {
        exhibits.push(match exhibit {
            ExhibitArg::Grant {
                grant,
                label,
                description,
                source_file_name,
                ..
            } => (
                Some(state.jail.input_file(&grant, "exhibits.grant")?),
                None,
                label,
                description,
                source_file_name,
            ),
            ExhibitArg::Bytes {
                bytes,
                label,
                description,
                source_file_name,
            } => (None, Some(bytes), label, description, source_file_name),
        });
    }
    let output_file = safe_pdf_output_name(&args.output_name, "binder.pdf");
    let options = args.options;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        if !toolchain.node_one_shot {
            return Err(lane_error(
                "build_binder",
                LaneError::Missing(String::new()),
            ));
        }
        if toolchain.qpdf.is_none() {
            return Err(CallError::new(
                core_ops::ERR_TOOLCHAIN_MISSING,
                "A built-in PDF tool is missing from your installation. Reinstall RaioPDF and try again.",
            ));
        }
        let stage = Stage::new(&out_dir)?;
        let staged = stage.path(&output_file);
        let before = snapshot(&input)?;
        let max_input_bytes = env.state.node_lane_max_bytes();
        let started = Instant::now();
        let mut total_input_bytes = before.len;
        let mut watched = vec![(input.clone(), before)];
        let mut lane_exhibits = Vec::with_capacity(exhibits.len());
        for (index, (path, bytes, label, description, source_file_name)) in
            exhibits.into_iter().enumerate()
        {
            let path = match (path, bytes) {
                (Some(path), _) => {
                    let exhibit_before = snapshot(&path)?;
                    total_input_bytes = total_input_bytes.saturating_add(exhibit_before.len);
                    watched.push((path.clone(), exhibit_before));
                    path
                }
                (None, Some(bytes)) => {
                    total_input_bytes = total_input_bytes.saturating_add(bytes.len() as u64);
                    let path = stage.path(&format!("exhibit-{:03}.pdf", index + 1));
                    fs::write(&path, &bytes).map_err(|error| {
                        CallError::new(
                            core_ops::ERR_IO,
                            format!("failed to write exhibit temp file: {error}"),
                        )
                    })?;
                    path
                }
                (None, None) => unreachable!("an exhibit has a path or bytes"),
            };
            let mut exhibit = json!({ "path": path, "label": label });
            if let Some(description) = description {
                exhibit["description"] = json!(description);
            }
            if let Some(source_file_name) = source_file_name {
                exhibit["sourceFileName"] = json!(source_file_name);
            }
            lane_exhibits.push(exhibit);
        }
        if total_input_bytes > max_input_bytes {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!(
                    "This binder is too large for Combine with Exhibits (combined input limit about {} MB). Try fewer exhibits or split the PDFs first.",
                    max_input_bytes / (1024 * 1024)
                ),
            ));
        }
        let request = json!({
            "mainPath": input,
            "exhibits": lane_exhibits,
            "options": options,
            "outputPath": staged,
            "maxInputBytes": max_input_bytes,
        });
        let failure = "RaioPDF couldn't finish building that package. Please try again.";
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: "build_binder",
                input: &request,
                node_options: Some(node_options_heap_arg()),
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| lane_error("build_binder", error))?;
        check_lane_output("build_binder", stdout, &staged, failure)?;
        for (path, before) in watched {
            ensure_unchanged(&path, before)?;
        }
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &output_file)?;
        Ok(output_json(
            &path,
            &output_file,
            size,
            page_count,
            op_report(
                "build_binder",
                "node",
                started,
                total_input_bytes,
                size,
                lane_notes(),
            ),
        ))
    }))
}

// ---------------------------------------------------------------------------
// The shell commands that are not path ops: the package builders, the Bates
// continuation read and the diagnostics scrubber (docs/contracts/serverd.md).
// Each takes the shell command's own arguments with grants and directory
// grants as paths and `output_dir` for `outputDir`, and runs the shell's own
// conversion (engine_sidecar_core::package_commands) to and from the Node
// one-shot lane, with no deadline.
// ---------------------------------------------------------------------------

/// `batch_cleanup`'s Tauri arguments.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct BatchCleanupArgs {
    input_grants: Vec<String>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    #[serde(default)]
    pack_id: Option<String>,
    operations: package_commands::BatchCleanupOperations,
    #[serde(default)]
    firm_pack: Option<Value>,
}

/// `build_filing_packet`'s Tauri arguments.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct FilingPacketArgs {
    sources: Vec<package_commands::FilingPacketSourceGrant>,
    #[serde(rename = "output_dir", alias = "outputDir")]
    output_dir: String,
    pack: String,
    layout_mode: String,
    prefix_filenames: bool,
    #[serde(default)]
    max_file_bytes: Option<u64>,
    #[serde(default)]
    max_envelope_bytes: Option<u64>,
    selected_step_ids: Vec<String>,
    #[serde(default)]
    split_size_mb: Option<f64>,
    #[serde(default)]
    firm_pack: Option<Value>,
}

/// `read_production_continuation`'s Tauri argument.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct ContinuationArgs {
    directory_grant: String,
}

#[derive(Deserialize)]
struct ScrubArgs {
    text: String,
}

fn utf8(path: PathBuf, label: &str) -> Result<String, ApiError> {
    path.into_os_string()
        .into_string()
        .map_err(|_| ApiError::bad_request(format!("{label} is not valid UTF-8.")))
}

/// A folder inside the work folder that already exists (a prior package).
fn existing_dir(state: &AppState, raw: &str, label: &str) -> Result<PathBuf, ApiError> {
    let path = state.jail.any_path(raw, label)?;
    match fs::symlink_metadata(&path) {
        Ok(metadata) if metadata.is_dir() => Ok(path),
        Ok(_) => Err(ApiError::bad_request(format!("{label} is not a folder."))),
        Err(_) => Err(ApiError::bad_request(format!("{label} does not exist."))),
    }
}

/// Run one package command's one-shot and read its answer the shell's way.
fn run_package(
    env: &OpEnv,
    tool: &'static str,
    input: Value,
    read: fn(&[u8]) -> Result<Value, String>,
) -> CallResult {
    if !env.toolchain().node_one_shot {
        return Err(lane_error(tool, LaneError::Missing(String::new())));
    }
    let stdout = node_lane::run(
        &env.state.lane_env(),
        node_lane::OneShot {
            tool,
            input: &input,
            node_options: None,
            cancel: Arc::clone(&env.cancel),
        },
    )
    .map_err(|error| lane_error(tool, error))?;
    env.check_cancelled()?;
    let code = stdout
        .get("error")
        .and_then(|error| error.get("code"))
        .and_then(Value::as_str)
        .unwrap_or(core_ops::ERR_OP_FAILED)
        .to_string();
    let bytes = serde_json::to_vec(&stdout).unwrap_or_default();
    read(&bytes).map_err(|message| CallError::new(code, message))
}

fn to_json<T: serde::Serialize>(value: T) -> Value {
    serde_json::to_value(value).unwrap_or(Value::Null)
}

fn prepare_production_set(
    op: &str,
    mut args: Value,
    state: &AppState,
) -> Result<Prepared, ApiError> {
    // The shell's argument struct denies unknown fields; the server's output
    // folder travels as `output_dir`, like every op's.
    if let Some(map) = args.as_object_mut() {
        if let Some(dir) = map.remove("output_dir") {
            map.insert("outputDir".to_string(), dir);
        }
    }
    let args: package_commands::ProductionSetShellArgs = parse(op, args)?;
    // The jail's refusals are all plain 400s; the shell's translation carries
    // their message.
    let message = |error: ApiError| error.message;
    let input = package_commands::production_set_one_shot_input(
        args,
        |dir| {
            state
                .jail
                .output_dir(dir)
                .and_then(|path| utf8(path, "output_dir"))
                .map_err(message)
        },
        |grant| {
            state
                .jail
                .input_file(grant, "sources.grant")
                .and_then(|path| utf8(path, "sources.grant"))
                .map_err(message)
        },
        |grant| {
            existing_dir(state, grant, "continueFrom")
                .and_then(|path| utf8(path, "continueFrom"))
                .map_err(message)
        },
    )
    .map(to_json)
    .map_err(ApiError::bad_request)?;
    Ok(Box::new(move |env: &OpEnv| {
        run_package(env, "build_production_set", input, |stdout| {
            package_commands::production_set_shell_output(stdout).map(to_json)
        })
    }))
}

fn prepare_batch_cleanup(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: BatchCleanupArgs = parse(op, args)?;
    let output_dir = utf8(state.jail.output_dir(&args.output_dir)?, "output_dir")?;
    let inputs = args
        .input_grants
        .iter()
        .map(|grant| utf8(state.jail.input_file(grant, "inputGrants")?, "inputGrants"))
        .collect::<Result<Vec<_>, ApiError>>()?;
    let mut input = to_json(package_commands::BatchCleanupOneShotInput {
        inputs,
        output_dir,
        pack_id: args.pack_id,
        operations: args.operations,
    });
    if let Some(firm_pack) = args.firm_pack {
        input["firmPack"] = firm_pack;
    }
    Ok(Box::new(move |env: &OpEnv| {
        run_package(env, "batch_cleanup", input, |stdout| {
            package_commands::batch_cleanup_shell_output(stdout).map(to_json)
        })
    }))
}

fn prepare_filing_packet(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: FilingPacketArgs = parse(op, args)?;
    let output_dir = utf8(state.jail.output_dir(&args.output_dir)?, "output_dir")?;
    let sources = args
        .sources
        .into_iter()
        .map(|source| {
            Ok(package_commands::FilingPacketSource {
                path: utf8(
                    state.jail.input_file(&source.grant, "sources.grant")?,
                    "sources.grant",
                )?,
                display_name: source.display_name,
            })
        })
        .collect::<Result<Vec<_>, ApiError>>()?;
    let mut input = to_json(package_commands::FilingPacketOneShotInput {
        sources,
        output_dir,
        pack: args.pack,
        layout_mode: args.layout_mode,
        prefix_filenames: args.prefix_filenames,
        max_file_bytes: args.max_file_bytes,
        max_envelope_bytes: args.max_envelope_bytes,
        selected_step_ids: args.selected_step_ids,
        split_size_mb: args.split_size_mb,
    });
    if let Some(firm_pack) = args.firm_pack {
        input["firmPack"] = firm_pack;
    }
    Ok(Box::new(move |env: &OpEnv| {
        run_package(env, "build_filing_packet", input, |stdout| {
            package_commands::filing_packet_shell_output(stdout).map(to_json)
        })
    }))
}

fn prepare_continuation(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: ContinuationArgs = parse(op, args)?;
    let root = state
        .jail
        .any_path(&args.directory_grant, "directoryGrant")?;
    Ok(Box::new(move |env: &OpEnv| {
        let summary = package_commands::read_production_continuation_sync(&root)
            .map_err(|message| CallError::new(core_ops::ERR_INVALID_INPUT, message))?;
        env.check_cancelled()?;
        Ok(to_json(summary))
    }))
}

fn prepare_scrub(op: &str, args: Value) -> Result<Prepared, ApiError> {
    let args: ScrubArgs = parse(op, args)?;
    Ok(Box::new(move |_env: &OpEnv| {
        Ok(json!({ "text": diagnostics_core::scrub_diagnostic_text(&args.text) }))
    }))
}

fn prepare_apply_edits(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    // Edits may carry nested paths (`tempPath`); none may leave the work folder.
    state.jail.check_value_paths(&args)?;
    let args: ApplyEditsArgs = parse(op, args)?;
    if args.payload.edits.is_empty() {
        return Err(ApiError::bad_request("There are no edits to apply."));
    }
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let payload = args.payload;
    let output_file = safe_pdf_output_name(&payload.output_name, "edited.pdf");
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        if !toolchain.node_one_shot {
            return Err(lane_error("apply_edits", LaneError::Missing(String::new())));
        }
        if toolchain.qpdf.is_none() {
            return Err(CallError::new(
                core_ops::ERR_TOOLCHAIN_MISSING,
                "A built-in PDF tool is missing from your installation. Reinstall RaioPDF and try again.",
            ));
        }
        let stage = Stage::new(&out_dir)?;
        let staged = stage.path(&output_file);
        let before = snapshot(&input)?;
        let max_input_bytes = env.state.node_lane_max_bytes();
        if before.len > max_input_bytes {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!(
                    "This PDF is too large to edit (limit about {} MB). Try splitting it first.",
                    max_input_bytes / (1024 * 1024)
                ),
            ));
        }
        let started = Instant::now();
        let mut edits = payload.edits;
        let edit_temp_size =
            op_support::materialize_apply_edit_temp_files(stage.dir(), &mut edits)?;
        let mut request = json!({
            "mainPath": input,
            "edits": edits,
            "flatten": payload.flatten,
            "outputPath": staged,
            "maxInputBytes": max_input_bytes,
        });
        if let Some(apply_options) = payload.apply_options {
            request["applyOptions"] = apply_options;
        }
        let failure = "RaioPDF couldn't finish applying your edits. Please try again.";
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: "apply_edits",
                input: &request,
                node_options: Some(node_options_heap_arg()),
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| lane_error("apply_edits", error))?;
        check_lane_output("apply_edits", stdout, &staged, failure)?;
        ensure_unchanged(&input, before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &output_file)?;
        Ok(output_json(
            &path,
            &output_file,
            size,
            page_count,
            op_report(
                "apply_edits",
                "node",
                started,
                before.len + edit_temp_size,
                size,
                lane_notes(),
            ),
        ))
    }))
}

/// Check a Node-lane op result, preserving specific error codes returned by the
/// one-shot handler (`NO_AUTHORITIES`, `GARBLED_TEXT`, `SIGNED_DOCUMENT`, etc.).
fn check_agent_lane_output(
    op: &str,
    stdout: &Value,
    expected: &Path,
    failure: &str,
) -> Result<(), CallError> {
    if stdout.get("ok").and_then(Value::as_bool) != Some(true) {
        if let Some(error) = stdout.get("error") {
            let code = match error.get("code").and_then(Value::as_str) {
                Some("INVALID_ARGUMENT") | Some("PATH_POLICY") => core_ops::ERR_INVALID_INPUT,
                Some(code) if !code.is_empty() => code,
                _ => core_ops::ERR_OP_FAILED,
            };
            let message = error
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or(failure);
            let full = match error.get("action").and_then(Value::as_str) {
                Some(action) if !action.is_empty() => format!("{message} {action}"),
                _ => message.to_string(),
            };
            return Err(CallError::new(code, full));
        }
        return Err(CallError::new(core_ops::ERR_OP_FAILED, format!("{op} failed")));
    }
    if stdout.get("output").and_then(Value::as_str) != Some(expected.to_string_lossy().as_ref()) {
        return Err(CallError::new(core_ops::ERR_OP_FAILED, failure));
    }
    Ok(())
}

fn prepare_pdfa_convert(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: PdfAConvertArgs = parse(op, args)?;
    let flavor = args.flavor.unwrap_or_else(|| "pdfa-2b".to_string());
    if !matches!(flavor.as_str(), "pdfa-1" | "pdfa-2b" | "pdfa-3b") {
        return Err(ApiError::bad_request(format!(
            "Unsupported PDF/A flavor \"{flavor}\". Choose pdfa-1, pdfa-2b, or pdfa-3b."
        )));
    }
    let strict = args.strict.unwrap_or(false);
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        if !toolchain.node_one_shot {
            return Err(lane_error("pdfa_convert", LaneError::Missing(String::new())));
        }
        if toolchain.qpdf.is_none() {
            return Err(CallError::new(
                core_ops::ERR_TOOLCHAIN_MISSING,
                "A built-in PDF tool is missing from your installation. Reinstall RaioPDF and try again.",
            ));
        }
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "pdfa");
        let staged = stage.path(&name);
        let before = snapshot(&input)?;
        let max_input_bytes = env.state.node_lane_max_bytes();
        if before.len > max_input_bytes {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!(
                    "This PDF is too large for PDF/A conversion (limit about {} MB).",
                    max_input_bytes / (1024 * 1024)
                ),
            ));
        }
        let started = Instant::now();
        let request = json!({
            "inputPath": input,
            "outputPath": staged,
            "flavor": flavor,
            "strict": strict,
            "maxInputBytes": max_input_bytes,
        });
        let failure = "RaioPDF couldn't finish converting to PDF/A. Please try again.";
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: "pdfa_convert",
                input: &request,
                node_options: Some(node_options_heap_arg()),
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| lane_error("pdfa_convert", error))?;
        check_agent_lane_output("pdfa_convert", &stdout, &staged, failure)?;
        ensure_unchanged(&input, before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(json!({
            "path": path,
            "name": name,
            "sizeBytes": size,
            "pageCount": page_count,
            "flavor": flavor,
            "strict": strict,
            "opReport": op_report(
                "pdfa_convert",
                "node+ghostscript",
                started,
                before.len,
                size,
                lane_notes(),
            ),
        }))
    }))
}

fn prepare_replace_text(op: &str, args: Value, state: &AppState) -> Result<Prepared, ApiError> {
    let args: ReplaceTextArgs = parse(op, args)?;
    if args.operations.is_empty() {
        return Err(ApiError::bad_request(
            "replace_text requires at least one replacement operation.",
        ));
    }
    if args.operations.iter().any(|item| item.find.is_empty()) {
        return Err(ApiError::bad_request(
            "Each replace_text operation requires a non-empty find string.",
        ));
    }
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let operations = args.operations;
    let whole_word = args.whole_word;
    let page_indexes = args.page_indexes;
    let allow_signature_invalidation = args.allow_signature_invalidation;
    let allow_pdf_a_identification_removal = args.allow_pdf_a_identification_removal;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        if !toolchain.node_one_shot {
            return Err(lane_error("replace_text", LaneError::Missing(String::new())));
        }
        if toolchain.qpdf.is_none() {
            return Err(CallError::new(
                core_ops::ERR_TOOLCHAIN_MISSING,
                "A built-in PDF tool is missing from your installation. Reinstall RaioPDF and try again.",
            ));
        }
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "text-edited");
        let staged = stage.path(&name);
        let before = snapshot(&input)?;
        let max_input_bytes = env.state.node_lane_max_bytes();
        if before.len > max_input_bytes {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!(
                    "This PDF is too large for replace_text (limit about {} MB).",
                    max_input_bytes / (1024 * 1024)
                ),
            ));
        }
        let started = Instant::now();
        let mut request = json!({
            "inputPath": input,
            "outputPath": staged,
            "operations": operations,
            "maxInputBytes": max_input_bytes,
        });
        if let Some(whole_word) = whole_word {
            request["wholeWord"] = json!(whole_word);
        }
        if let Some(page_indexes) = page_indexes {
            request["pageIndexes"] = page_indexes;
        }
        if let Some(allow) = allow_signature_invalidation {
            request["allowSignatureInvalidation"] = json!(allow);
        }
        if let Some(allow) = allow_pdf_a_identification_removal {
            request["allowPdfAIdentificationRemoval"] = json!(allow);
        }
        let failure = "RaioPDF couldn't finish replacing text. Please try again.";
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: "replace_text",
                input: &request,
                node_options: Some(node_options_heap_arg()),
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| lane_error("replace_text", error))?;
        check_agent_lane_output("replace_text", &stdout, &staged, failure)?;
        let warnings = stdout
            .get("warnings")
            .cloned()
            .unwrap_or_else(|| json!([]));
        ensure_unchanged(&input, before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(json!({
            "path": path,
            "name": name,
            "sizeBytes": size,
            "pageCount": page_count,
            "warnings": warnings,
            "opReport": op_report(
                "replace_text",
                "node+stirling",
                started,
                before.len,
                size,
                lane_notes(),
            ),
        }))
    }))
}

fn prepare_table_of_authorities(
    op: &str,
    args: Value,
    state: &AppState,
) -> Result<Prepared, ApiError> {
    let args: TableOfAuthoritiesArgs = parse(op, args)?;
    let input = state.jail.input_file(&args.grant, "grant")?;
    let out_dir = state.jail.output_dir(&args.output_dir)?;
    let entries = args.entries;
    let title = args.title;
    let passim_threshold = args.passim_threshold;
    let prepend = args.prepend;
    Ok(Box::new(move |env: &OpEnv| {
        let toolchain = env.toolchain();
        if !toolchain.node_one_shot {
            return Err(lane_error(
                "table_of_authorities",
                LaneError::Missing(String::new()),
            ));
        }
        if toolchain.qpdf.is_none() {
            return Err(CallError::new(
                core_ops::ERR_TOOLCHAIN_MISSING,
                "A built-in PDF tool is missing from your installation. Reinstall RaioPDF and try again.",
            ));
        }
        let stage = Stage::new(&out_dir)?;
        let name = output_name(&input, "table-of-authorities");
        let staged = stage.path(&name);
        let before = snapshot(&input)?;
        let max_input_bytes = env.state.node_lane_max_bytes();
        if before.len > max_input_bytes {
            return Err(CallError::new(
                core_ops::ERR_INVALID_INPUT,
                format!(
                    "This PDF is too large for table_of_authorities (limit about {} MB).",
                    max_input_bytes / (1024 * 1024)
                ),
            ));
        }
        let started = Instant::now();
        let mut request = json!({
            "inputPath": input,
            "outputPath": staged,
            "maxInputBytes": max_input_bytes,
        });
        if let Some(entries) = entries {
            request["entries"] = Value::Array(entries);
        }
        if let Some(title) = title {
            request["title"] = json!(title);
        }
        if let Some(passim_threshold) = passim_threshold {
            request["passimThreshold"] = json!(passim_threshold);
        }
        if let Some(prepend) = prepend {
            request["prepend"] = json!(prepend);
        }
        let failure = "RaioPDF couldn't finish building the Table of Authorities. Please try again.";
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: "table_of_authorities",
                input: &request,
                node_options: Some(node_options_heap_arg()),
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| lane_error("table_of_authorities", error))?;
        check_agent_lane_output("table_of_authorities", &stdout, &staged, failure)?;
        let authority_count = stdout
            .get("authorityCount")
            .and_then(Value::as_u64)
            .unwrap_or(0);
        let prepended = stdout
            .get("prepended")
            .and_then(Value::as_bool)
            .unwrap_or(false);
        ensure_unchanged(&input, before)?;
        let page_count = core_ops::page_count(&toolchain, &staged)?;
        let size = file_size(&staged)?;
        env.check_cancelled()?;
        let path = stage.publish(&staged, &name)?;
        Ok(json!({
            "path": path,
            "name": name,
            "sizeBytes": size,
            "pageCount": page_count,
            "authorityCount": authority_count,
            "prepended": prepended,
            "opReport": op_report(
                "table_of_authorities",
                "node",
                started,
                before.len,
                size,
                lane_notes(),
            ),
        }))
    }))
}

/// The shell's `path_ops_status`, for this server's toolchain and limits.
fn status(env: &OpEnv) -> Value {
    let toolchain = env.toolchain();
    let max_input_bytes = env.state.node_lane_max_bytes();
    let ops: Vec<Value> = core_ops::registry(&toolchain)
        .into_iter()
        .map(|mut op| {
            if op.name == "build_binder" || op.name == "apply_edits" {
                op.max_input_bytes = Some(max_input_bytes);
            }
            serde_json::to_value(op).unwrap_or(Value::Null)
        })
        .collect();
    let mut filing_steps: BTreeMap<&'static str, Option<&'static str>> = BTreeMap::new();
    for step in ALL_FILING_STEPS {
        let implementing_op = core_ops::OP_DESCRIPTORS
            .iter()
            .find(|descriptor| descriptor.filing_step == Some(step))
            .map(|descriptor| descriptor.name);
        filing_steps.insert(step, implementing_op);
    }
    json!({
        "ops": ops,
        "toolchain": {
            "qpdf": toolchain.qpdf.is_some(),
            "ghostscript": toolchain.ghostscript.is_some(),
            "ocrmypdf": toolchain.ocrmypdf.is_some(),
            "node": toolchain.node_one_shot,
        },
        "resources": {
            "largeDocThresholdBytes": op_support::large_doc_threshold_bytes(),
            "nodeLaneMaxBytes": max_input_bytes,
            "tempDirAvailableBytes": fs2_available(env.state.jail.root()),
        },
        "filingSteps": filing_steps,
    })
}

fn fs2_available(path: &Path) -> Option<u64> {
    fs2::available_space(path).ok()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_out(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "claude-pdf-ops-{name}-{}-{}",
            std::process::id(),
            &engine_sidecar_core::generate_auth_token()[..16]
        ));
        fs::create_dir_all(&dir).expect("output dir");
        dir
    }

    fn staged_parts(stage: &Stage, count: u32) -> Vec<core_ops::SplitPartFile> {
        (1..=count)
            .map(|index| {
                let path = stage.path(&format!("part-{index:03}.pdf"));
                fs::write(&path, format!("new part {index}")).expect("staged part");
                core_ops::SplitPartFile {
                    path,
                    first_page_index: index - 1,
                    last_page_index: index - 1,
                    byte_length: 10,
                    oversized: false,
                }
            })
            .collect()
    }

    fn names(dir: &Path) -> Vec<String> {
        let mut names: Vec<String> = fs::read_dir(dir)
            .expect("read output dir")
            .flatten()
            .map(|entry| entry.file_name().to_string_lossy().to_string())
            .filter(|name| !name.starts_with(".raio-stage-"))
            .collect();
        names.sort();
        names
    }

    #[test]
    fn publish_parts_publishes_every_part() {
        let out = temp_out("publish-all");
        let stage = Stage::new(&out).expect("stage");
        let parts = publish_parts(&stage, staged_parts(&stage, 3)).expect("published");
        assert_eq!(parts.len(), 3);
        assert_eq!(
            names(&out),
            ["part-001.pdf", "part-002.pdf", "part-003.pdf"]
        );
        drop(stage);
        fs::remove_dir_all(&out).expect("cleanup");
    }

    #[test]
    fn publish_parts_rolls_back_this_calls_parts_and_keeps_existing_files() {
        let out = temp_out("publish-rollback");
        fs::write(out.join("part-002.pdf"), "already there").expect("existing file");
        let stage = Stage::new(&out).expect("stage");
        let error = publish_parts(&stage, staged_parts(&stage, 3)).expect_err("conflict");
        assert_eq!(error.code, core_ops::ERR_INVALID_INPUT);
        // part-001 was published by this call and is removed again; the file
        // that was there before stays as it was.
        assert_eq!(names(&out), ["part-002.pdf"]);
        assert_eq!(
            fs::read_to_string(out.join("part-002.pdf")).expect("existing file"),
            "already there"
        );
        drop(stage);
        fs::remove_dir_all(&out).expect("cleanup");
    }
}
