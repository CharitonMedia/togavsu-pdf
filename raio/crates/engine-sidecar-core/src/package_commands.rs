//! Togavsu: the desktop shell's package commands (`build_production_set`,
//! `batch_cleanup`, `build_filing_packet` and `read_production_continuation`
//! in `apps/shell/src-tauri/src/mcp.rs`), moved here from the shell.
//!
//! Their argument and answer shapes, the translation of the renderer's
//! arguments into the one-shot connector's input, the reading of the
//! one-shot's answer, and the Bates continuation read used to live in the
//! shell, tied to Tauri only by location. They moved here unchanged (fields
//! made public, the grant resolvers passed in) so the shell and the Togavsu
//! module's headless server (`apps/serverd`) run the same conversion instead of
//! keeping two copies. The shell imports them back under their old names.

use serde::{Deserialize, Serialize};
use std::{fs, path::Path};

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetSource {
    pub path: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub designation: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub designation_pages: Option<String>,
    /// Recorded in the load file's CUSTODIAN column when `include_load_files`
    /// is set -- see `ProductionSetOneShotInput::include_load_files`. No
    /// desktop UI input in v1: UI-originated builds never set this.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub custodian: Option<String>,
    /// `"produce"` (default), `"produce-redacted"`, or `"withhold"` --
    /// mirrors `packages/production-set`'s `ProductionSourceStatus`;
    /// validated there, not here. `None` means the default.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub status: Option<String>,
    /// The privilege basis asserted -- REQUIRED (package-side, pre-output
    /// error) when `status` is `"withhold"`.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub privilege_asserted: Option<String>,
    /// Free-text description recorded as the draft privilege log's
    /// Description column. Always optional.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub basis: Option<String>,
}

/// What the renderer actually sends: an opaque grant, never a real path. The
/// grant is resolved to a filesystem path only here in Rust, immediately
/// before it's handed to the one-shot subprocess -- the resolved path never
/// crosses back over IPC to the renderer.
/// `deny_unknown_fields` matters MORE here than on the outer args struct: the
/// fields whose silent loss is worst — `status`, `privilegeAsserted`, `basis` —
/// live on this nested type, not the outer one. Without it, renaming
/// `privilegeAsserted` on the renderer leaves `privilege_asserted` as `None`
/// and a withheld document ships with a blank privilege-log row.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ProductionSetSourceGrant {
    pub grant: String,
    pub designation: Option<String>,
    #[serde(default)]
    pub designation_pages: Option<String>,
    /// Package/MCP-level field only -- the desktop UI has no per-file
    /// custodian input in v1, so this is always `None` from the renderer.
    /// Kept here (rather than only on `ProductionSetSource`) so a future UI
    /// input needs no further plumbing change.
    #[serde(default)]
    pub custodian: Option<String>,
    /// See `ProductionSetSource::status`. The desktop UI DOES set this --
    /// the per-file status select in `ProductionSetWorkspace`.
    #[serde(default)]
    pub status: Option<String>,
    /// See `ProductionSetSource::privilege_asserted`. The desktop UI sets
    /// this alongside `status`.
    #[serde(default)]
    pub privilege_asserted: Option<String>,
    /// See `ProductionSetSource::basis`. The desktop UI sets this alongside
    /// `status`.
    #[serde(default)]
    pub basis: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetContinuationOverride {
    pub reason: String,
}

/// Everything the renderer sends for a production build, as ONE argument.
///
/// Why a struct rather than 20 positional command parameters: with separate
/// parameters there is no single type to deserialize the renderer's payload
/// into, so nothing can assert that the two sides still agree. Worse, a
/// parameter renamed on this side simply stops matching its key -- Tauri hands
/// the command `None` and the option is dropped **silently**, producing a
/// wrong production with no error anywhere.
///
/// `deny_unknown_fields` is the point of this type, not a nicety: it turns that
/// silent drop into a loud failure. `rename_all = "camelCase"` is mandatory --
/// without it every field fails to bind, which is the same failure this exists
/// to prevent. Same shape as `diagnostics::DiagnosticEvent`, which the renderer
/// likewise sends nested under its parameter name.
///
/// SCOPE -- this is deliberate, not an unfinished migration. `build_filing_packet`,
/// `path_ops::protect_to_target`, and `print::print_pdf` still take positional
/// parameters. The failure this guards needs an `Option<T>` parameter: a renamed
/// REQUIRED param already fails Tauri's deserialize loudly, so only optionals
/// degrade silently. By that measure `build_production_set` (8 optionals, each
/// changing a served legal artifact) was far the worst; `print_pdf` and
/// `build_filing_packet` (3 each -- a dropped `page_indexes` prints the whole
/// document, a dropped `split_size_mb` sends an unsplit filing to the portal)
/// are the next candidates; `protect_to_target` is the weakest despite its
/// subject matter, because its one optional is inconsequential.
///
/// Port one only together with its own fixture test. A `deny_unknown_fields`
/// struct with no fixture behind it is worse than the positional list it
/// replaced: it looks pinned and is not.
///
/// Cost accepted: the field list is now restated in several places (this struct,
/// `to_one_shot_input`, `ProductionSetOneShotInput`, the fixture, and the
/// renderer's `ProductionSetArgs`). That restatement is what makes drift loud,
/// and `#[serde(flatten)]` over a shared struct is not an option -- serde does
/// not support it together with `deny_unknown_fields`. Adding a 19th option is
/// a coordinated multi-file edit by design.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct ProductionSetShellArgs {
    pub sources: Vec<ProductionSetSourceGrant>,
    pub output_dir: String,
    pub prefix: String,
    #[serde(default)]
    pub start: Option<u32>,
    #[serde(default)]
    pub digits: Option<u32>,
    pub include_filename_in_index: bool,
    pub include_index: bool,
    pub combined_pdf: bool,
    #[serde(default)]
    pub volume_size_mb: Option<f64>,
    #[serde(default)]
    pub bates_placement: Option<ProductionSetStampPlacement>,
    #[serde(default)]
    pub designation_placement: Option<ProductionSetStampPlacement>,
    #[serde(default)]
    pub stamp_font_size_pt: Option<f64>,
    /// Directory grant for a prior production package to continue the same
    /// Bates series from -- never a raw path from the renderer, same
    /// discipline as every source grant here.
    #[serde(default)]
    pub continue_from: Option<String>,
    /// Flat on the wire, nested into `continuationOverride { reason }` for the
    /// one-shot payload. This rename is exactly the kind of drift
    /// `to_one_shot_input` exists to pin.
    #[serde(default)]
    pub continuation_override_reason: Option<String>,
    #[serde(default)]
    pub duplicate_handling: Option<String>,
    pub include_load_files: bool,
    pub include_filename_in_privilege_log: bool,
    #[serde(default)]
    pub withheld_handling: Option<String>,
}

/// Translate the renderer's grant-shaped arguments into the path-shaped payload
/// the one-shot connector expects.
///
/// Split out of the command so it can be tested without a Tauri runtime: this
/// is where grants become filesystem paths and where the flat
/// `continuationOverrideReason` becomes nested `continuationOverride`. A
/// resolved path never crosses back over IPC to the renderer.
///
/// Togavsu: the shell's `to_one_shot_input` with its three resolvers passed in
/// (the shell's grant tables and output-folder check, or raio-serverd's work
/// folder jail), so both hosts run this one translation.
pub fn production_set_one_shot_input(
    args: ProductionSetShellArgs,
    resolve_output_dir: impl FnOnce(&str) -> Result<String, String>,
    mut resolve_source_path: impl FnMut(&str) -> Result<String, String>,
    resolve_prior_production: impl FnOnce(&str) -> Result<String, String>,
) -> Result<ProductionSetOneShotInput, String> {
    // Cheapest check first: a bad output folder should fail before N grant
    // lookups, each of which takes the grant-table lock and clones an entry.
    let output_dir = resolve_output_dir(&args.output_dir)?;

    let sources = args
        .sources
        .into_iter()
        .map(|source| {
            Ok(ProductionSetSource {
                path: resolve_source_path(&source.grant)?,
                designation: source.designation,
                designation_pages: source.designation_pages,
                custodian: source.custodian,
                status: source.status,
                privilege_asserted: source.privilege_asserted,
                basis: source.basis,
            })
        })
        .collect::<Result<Vec<_>, String>>()?;

    let continue_from = match args.continue_from {
        Some(grant) => Some(resolve_prior_production(&grant)?),
        None => None,
    };

    Ok(ProductionSetOneShotInput {
        sources,
        output_dir,
        prefix: args.prefix,
        start: args.start,
        digits: args.digits,
        include_filename_in_index: args.include_filename_in_index,
        include_index: args.include_index,
        combined_pdf: args.combined_pdf,
        volume_size_mb: args.volume_size_mb,
        bates_placement: args.bates_placement,
        designation_placement: args.designation_placement,
        stamp_font_size_pt: args.stamp_font_size_pt,
        continue_from,
        continuation_override: args
            .continuation_override_reason
            .map(|reason| ProductionSetContinuationOverride { reason }),
        duplicate_handling: args.duplicate_handling,
        include_load_files: args.include_load_files,
        include_filename_in_privilege_log: args.include_filename_in_privilege_log,
        withheld_handling: args.withheld_handling,
    })
}

/// Mirrors `packages/production-set`'s `PdfStampPlacement` (via
/// `@raiopdf/engine-api`) over the Node one-shot JSON boundary. Same shape as
/// `path_ops::BinderStampPlacement` -- kept as its own type rather than
/// shared because the two one-shot input structs are otherwise unrelated.
#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetStampPlacement {
    pub edge: String,
    pub align: String,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetOneShotInput {
    pub sources: Vec<ProductionSetSource>,
    pub output_dir: String,
    pub prefix: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub start: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub digits: Option<u32>,
    pub include_filename_in_index: bool,
    pub include_index: bool,
    pub combined_pdf: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub volume_size_mb: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub bates_placement: Option<ProductionSetStampPlacement>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub designation_placement: Option<ProductionSetStampPlacement>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub stamp_font_size_pt: Option<f64>,
    /// Absolute root of a prior production package to continue the same
    /// Bates series from -- resolved from a directory grant by
    /// `build_production_set` before this is constructed; see
    /// `resolve_source_path` for why the shell never accepts a raw path from
    /// the renderer.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub continue_from: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub continuation_override: Option<ProductionSetContinuationOverride>,
    /// How to handle two or more sources whose bytes hash identical --
    /// `"produce-all"` (default) or `"produce-once"`. Mirrors
    /// `packages/production-set`'s `ProductionDuplicateHandling`; validated
    /// there, not here.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub duplicate_handling: Option<String>,
    /// Writes a litigation load file (`production.dat`) at the package root
    /// when `true`. Mirrors `packages/production-set`'s
    /// `BuildProductionSetInput.includeLoadFiles`; defaults `false` there
    /// too, but always sent explicitly here like `include_index` and
    /// `combined_pdf` above.
    pub include_load_files: bool,
    /// Mirrors `packages/production-set`'s
    /// `BuildProductionSetInput.includeFilenameInPrivilegeLog`; defaults
    /// `true` there too, but always sent explicitly here for the same
    /// reason as `include_load_files` above.
    pub include_filename_in_privilege_log: bool,
    /// How a withheld source's canonical occurrence appears in the produced
    /// set -- `"slip-sheet"` (default) or `"omit"`. Mirrors
    /// `packages/production-set`'s `BuildProductionSetInput.withheldHandling`;
    /// validated there, not here.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub withheld_handling: Option<String>,
}

/// Mirrors `packages/production-set`'s `ProductionSetResult.continuation`
/// (via the Node one-shot JSON boundary) and is re-serialized straight back
/// to the renderer on `ProductionSetShellOutput.continuation`.
#[derive(Deserialize, Serialize, Clone)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetContinuationResult {
    pub mode: String,
    pub prior_last_bates: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetOneShotOutput {
    pub ok: bool,
    pub error: Option<ToolError>,
    pub package_root: Option<String>,
    pub outputs: Option<Vec<String>>,
    pub next_number: Option<u32>,
    pub index_pdf: Option<String>,
    #[serde(default)]
    pub continuation: Option<ProductionSetContinuationResult>,
    #[serde(default)]
    pub duplicate_count: Option<u32>,
    #[serde(default)]
    pub load_file_dat: Option<String>,
    #[serde(default)]
    pub withheld_count: Option<u32>,
    #[serde(default)]
    pub redacted_count: Option<u32>,
    #[serde(default)]
    pub privilege_log_location: Option<String>,
    #[serde(default)]
    pub slip_sheet_count: Option<u32>,
}

#[derive(Deserialize)]
pub struct ToolError {
    pub message: String,
    pub action: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionSetShellOutput {
    pub package_root: String,
    pub index_location: Option<String>,
    pub next_number: u32,
    pub file_count: usize,
    pub continuation: Option<ProductionSetContinuationResult>,
    pub duplicate_count: u32,
    pub load_file_dat: Option<String>,
    pub withheld_count: u32,
    pub redacted_count: u32,
    pub privilege_log_location: Option<String>,
    pub slip_sheet_count: u32,
}

/// UI-prefill summary from `read_production_continuation` -- see its doc
/// comment for the verification this represents. Mirrors
/// `packages/production-set`'s `ProductionContinuationSummary`.
#[derive(Serialize, Debug)]
#[serde(rename_all = "camelCase")]
pub struct ProductionContinuationSummary {
    pub prefix: String,
    pub digits: i64,
    pub next_number: i64,
    pub last_bates: String,
    pub created_at: String,
    pub file_count: usize,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct FilingPacketSource {
    pub path: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub display_name: Option<String>,
}

/// Renderer-facing counterpart to `FilingPacketSource` -- carries an opaque
/// grant instead of a path. See `ProductionSetSourceGrant` for why.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FilingPacketSourceGrant {
    pub grant: String,
    pub display_name: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct FilingPacketOneShotInput {
    pub sources: Vec<FilingPacketSource>,
    pub output_dir: String,
    pub pack: String,
    pub layout_mode: String,
    pub prefix_filenames: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_file_bytes: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_envelope_bytes: Option<u64>,
    pub selected_step_ids: Vec<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub split_size_mb: Option<f64>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FilingPacketOneShotOutput {
    pub ok: bool,
    pub error: Option<ToolError>,
    pub package_root: Option<String>,
    pub outputs: Option<Vec<String>>,
    pub manifest_pdf: Option<String>,
    pub packet_json: Option<String>,
    pub combined_pdf: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct FilingPacketShellOutput {
    pub package_root: String,
    pub outputs: Vec<String>,
    pub manifest_pdf: String,
    pub packet_json: String,
    pub combined_pdf: Option<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BatchCleanupOneShotInput {
    pub inputs: Vec<String>,
    pub output_dir: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub pack_id: Option<String>,
    pub operations: BatchCleanupOperations,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BatchCleanupOperations {
    pub ocr_mode: String,
    pub compress: bool,
    pub sanitize: bool,
    pub scrub_metadata: bool,
    pub repair: bool,
    pub split_by_size: bool,
    pub split_size_mb: f64,
    pub normalize_pages: bool,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct BatchCleanupOneShotOutput {
    pub ok: bool,
    pub error: Option<ToolError>,
    pub package_root: Option<String>,
    pub report_pdf: Option<String>,
    pub report_json: Option<String>,
    pub files: Option<Vec<BatchCleanupFileOutput>>,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BatchCleanupFileOutput {
    pub source_filename: String,
    pub status: String,
    pub reason: Option<String>,
    #[serde(default)]
    pub signature_invalidated: bool,
    pub outputs: Vec<String>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BatchCleanupShellOutput {
    pub package_root: String,
    pub report_pdf: String,
    pub report_json: String,
    pub files: Vec<BatchCleanupFileOutput>,
}

// ---- Bates continuation ----
//
// `read_production_continuation` is a fast, synchronous (well, blocking-pool)
// prefill read for the UI form: given a directory grant for a prior
// production package, it parses that package's `raio-manifest/manifest.json`
// and `raio-manifest/production.json` with serde (tolerant -- only the
// fields below are declared, so extra fields in either file are ignored) and
// re-does the cheap verifications. It does NOT spawn the Node one-shot; the
// authoritative check still happens inside `buildProductionSet`
// (`packages/production-set`) at build time via `continueFrom`, which this
// command's caller is expected to also pass through.

const PACKAGE_MANIFEST_RELATIVE: &str = "raio-manifest/manifest.json";
const PRODUCTION_REPORT_RELATIVE: &str = "raio-manifest/production.json";
const PRODUCTION_REPORT_NAME: &str = "production.json";
const NOT_A_PACKAGE_MESSAGE: &str = "This folder doesn't look like a RaioPDF production package.";
const TAMPERED_MESSAGE: &str =
    "This production's Bates report doesn't match the package manifest -- the folder may have \
     changed since it was produced. Verify against the served copy before continuing.";

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestProvenanceForContinuation {
    pub created_at: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ManifestMachineReportEntry {
    pub name: String,
    pub sha256: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PackageManifestForContinuation {
    pub provenance: ManifestProvenanceForContinuation,
    pub machine_reports: Vec<ManifestMachineReportEntry>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionReportFile {
    pub bates_start: String,
    pub bates_end: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProductionReport {
    pub prefix: String,
    pub digits: i64,
    pub first_number: i64,
    pub last_number: i64,
    pub next_number: i64,
    pub files: Vec<ProductionReportFile>,
}

pub fn read_production_continuation_sync(
    root: &Path,
) -> Result<ProductionContinuationSummary, String> {
    let metadata = fs::metadata(root).map_err(|_| NOT_A_PACKAGE_MESSAGE.to_string())?;
    if !metadata.is_dir() {
        return Err("Selected item is not a folder.".to_string());
    }

    let manifest_bytes = fs::read(root.join(PACKAGE_MANIFEST_RELATIVE))
        .map_err(|_| NOT_A_PACKAGE_MESSAGE.to_string())?;
    let manifest: PackageManifestForContinuation =
        serde_json::from_slice(&manifest_bytes).map_err(|_| NOT_A_PACKAGE_MESSAGE.to_string())?;

    let report_entry = manifest
        .machine_reports
        .iter()
        .find(|entry| entry.name == PRODUCTION_REPORT_NAME)
        .ok_or_else(|| {
            "This folder doesn't look like a RaioPDF production package -- it has no Bates \
             continuation report."
                .to_string()
        })?;

    let report_bytes = fs::read(root.join(PRODUCTION_REPORT_RELATIVE)).map_err(|_| {
        "This production's Bates report is missing, even though the package manifest lists it. \
         Verify against the served copy before continuing."
            .to_string()
    })?;

    if sha256_hex(&report_bytes) != report_entry.sha256 {
        return Err(TAMPERED_MESSAGE.to_string());
    }

    let report: ProductionReport = serde_json::from_slice(&report_bytes)
        .map_err(|_| "This production's Bates report could not be read.".to_string())?;

    verify_and_summarize_continuation(&report, manifest.provenance.created_at)
}

/// Re-does the numbering checks `packages/production-set`'s
/// `readProductionContinuation` performs: contiguous, non-overlapping file
/// ranges consistent with the report's own prefix/digit width, and
/// `lastNumber + 1 == nextNumber`.
fn verify_and_summarize_continuation(
    report: &ProductionReport,
    created_at: String,
) -> Result<ProductionContinuationSummary, String> {
    if report.digits < 1 {
        return Err("This production's Bates report has an invalid digit width.".to_string());
    }
    if report.first_number < 0 || report.next_number < 0 {
        return Err("This production's Bates report has an invalid numbering field.".to_string());
    }
    if report.last_number + 1 != report.next_number {
        return Err(
            "This production's Bates report numbering is inconsistent -- its last and next \
             numbers don't line up."
                .to_string(),
        );
    }

    let digits = usize::try_from(report.digits)
        .map_err(|_| "This production's Bates report has an invalid digit width.".to_string())?;
    let mut previous_end: Option<i64> = None;

    for (index, file) in report.files.iter().enumerate() {
        let start = parse_bates_number(&file.bates_start, &report.prefix, digits, index, "start")?;
        let end = parse_bates_number(&file.bates_end, &report.prefix, digits, index, "end")?;
        if end < start {
            return Err(format!(
                "This production's Bates report has an invalid range at file {}.",
                index + 1
            ));
        }

        match previous_end {
            None if start != report.first_number => {
                return Err(
                    "This production's Bates report's first file doesn't match its recorded first \
                     number."
                        .to_string(),
                );
            }
            Some(previous_end_value) if start != previous_end_value + 1 => {
                return Err(format!(
                    "This production's Bates report has a gap or overlap between files {index} and {}.",
                    index + 1
                ));
            }
            _ => {}
        }

        previous_end = Some(end);
    }

    match previous_end {
        None if report.last_number != report.first_number - 1 => {
            return Err("This production's Bates report numbering is inconsistent.".to_string());
        }
        Some(last_end) if last_end != report.last_number => {
            return Err(
                "This production's Bates report's last file doesn't match its recorded last number."
                    .to_string(),
            );
        }
        _ => {}
    }

    Ok(ProductionContinuationSummary {
        prefix: report.prefix.clone(),
        digits: report.digits,
        next_number: report.next_number,
        last_bates: format_bates(&report.prefix, report.last_number, digits),
        created_at,
        file_count: report.files.len(),
    })
}

/// Also doubles as the "digits/prefix consistent across rows" check: a row
/// whose Bates string doesn't start with the report's own prefix, or whose
/// numeric tail isn't exactly `digits` zero-padded digits, fails here.
fn parse_bates_number(
    value: &str,
    prefix: &str,
    digits: usize,
    index: usize,
    which: &str,
) -> Result<i64, String> {
    let Some(numeric) = value.strip_prefix(prefix) else {
        return Err(format!(
            "This production's Bates report has a {which} number at file {} that doesn't match its \
             prefix.",
            index + 1
        ));
    };
    if numeric.len() != digits || !numeric.bytes().all(|byte| byte.is_ascii_digit()) {
        return Err(format!(
            "This production's Bates report has a {which} number at file {} that doesn't match its \
             digit width.",
            index + 1
        ));
    }
    numeric.parse::<i64>().map_err(|_| {
        format!(
            "This production's Bates report has an invalid {which} number at file {}.",
            index + 1
        )
    })
}

fn format_bates(prefix: &str, value: i64, digits: usize) -> String {
    format!("{prefix}{value:0digits$}")
}

pub fn sha256_hex(bytes: &[u8]) -> String {
    use sha2::{Digest, Sha256};

    let mut hasher = Sha256::new();
    hasher.update(bytes);
    hasher
        .finalize()
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}

/// The message every package command answers when the one-shot's answer
/// can't be read or lacks a field the shell needs.
pub const PACKAGE_FAILURE: &str =
    "RaioPDF couldn't finish building that package. Please try again.";

fn package_failure() -> String {
    PACKAGE_FAILURE.to_string()
}

/// Togavsu: the `build_production_set` command's answer, from the one-shot's
/// stdout (moved from the shell command's body).
pub fn production_set_shell_output(stdout: &[u8]) -> Result<ProductionSetShellOutput, String> {
    let output: ProductionSetOneShotOutput =
        serde_json::from_slice(stdout).map_err(|_| package_failure())?;

    if !output.ok {
        return Err(format_tool_error("build_production_set", output.error));
    }

    let package_root = output.package_root.ok_or_else(package_failure)?;
    let next_number = output.next_number.ok_or_else(package_failure)?;
    let file_count = output.outputs.as_ref().map_or(0, Vec::len);

    Ok(ProductionSetShellOutput {
        package_root,
        index_location: output.index_pdf,
        next_number,
        file_count,
        continuation: output.continuation,
        duplicate_count: output.duplicate_count.unwrap_or(0),
        load_file_dat: output.load_file_dat,
        withheld_count: output.withheld_count.unwrap_or(0),
        redacted_count: output.redacted_count.unwrap_or(0),
        privilege_log_location: output.privilege_log_location,
        slip_sheet_count: output.slip_sheet_count.unwrap_or(0),
    })
}

/// Togavsu: the `batch_cleanup` command's answer, from the one-shot's stdout
/// (moved from the shell command's body).
pub fn batch_cleanup_shell_output(stdout: &[u8]) -> Result<BatchCleanupShellOutput, String> {
    let output: BatchCleanupOneShotOutput =
        serde_json::from_slice(stdout).map_err(|_| package_failure())?;

    if !output.ok {
        return Err(format_tool_error("batch_cleanup", output.error));
    }

    Ok(BatchCleanupShellOutput {
        package_root: output.package_root.ok_or_else(package_failure)?,
        report_pdf: output.report_pdf.ok_or_else(package_failure)?,
        report_json: output.report_json.ok_or_else(package_failure)?,
        files: output.files.unwrap_or_default(),
    })
}

/// Togavsu: the `build_filing_packet` command's answer, from the one-shot's
/// stdout (moved from the shell command's body).
pub fn filing_packet_shell_output(stdout: &[u8]) -> Result<FilingPacketShellOutput, String> {
    let output: FilingPacketOneShotOutput =
        serde_json::from_slice(stdout).map_err(|_| package_failure())?;

    if !output.ok {
        return Err(format_tool_error("build_filing_packet", output.error));
    }

    Ok(FilingPacketShellOutput {
        package_root: output.package_root.ok_or_else(package_failure)?,
        outputs: output.outputs.unwrap_or_default(),
        manifest_pdf: output.manifest_pdf.ok_or_else(package_failure)?,
        packet_json: output.packet_json.ok_or_else(package_failure)?,
        combined_pdf: output.combined_pdf,
    })
}

pub fn format_tool_error(tool_name: &str, error: Option<ToolError>) -> String {
    match error {
        Some(error) => match error.action {
            Some(action) => format!("{} {}", error.message, action),
            None => error.message,
        },
        None => format!("{tool_name} failed"),
    }
}

#[cfg(test)]
mod tests {
    use super::{read_production_continuation_sync, sha256_hex};
    use std::fs;

    /// A fresh scratch folder (this crate has no tempfile dependency).
    struct TempDir(std::path::PathBuf);

    impl TempDir {
        fn path(&self) -> &std::path::Path {
            &self.0
        }
    }

    impl Drop for TempDir {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn tempdir() -> TempDir {
        let dir = std::env::temp_dir().join(format!(
            "claude-pdf-continuation-{}-{}",
            std::process::id(),
            &crate::generate_auth_token()[..16]
        ));
        fs::create_dir_all(&dir).expect("tempdir");
        TempDir(dir)
    }

    /// hash) and isolate which verification step fails.
    fn write_continuation_fixture(root: &std::path::Path, report_json: &str, created_at: &str) {
        let manifest_dir = root.join("raio-manifest");
        fs::create_dir_all(&manifest_dir).expect("create raio-manifest dir");
        let report_bytes = report_json.as_bytes();
        fs::write(manifest_dir.join("production.json"), report_bytes)
            .expect("write production.json");
        let sha256 = sha256_hex(report_bytes);
        let manifest_json = format!(
            r#"{{
  "manifestVersion": 1,
  "provenance": {{ "appVersion": "0.1.0", "createdAt": "{created_at}", "confirmCurrentRequirements": "x" }},
  "uploadFiles": [],
  "rootDocuments": [],
  "machineReports": [
    {{ "name": "production.json", "relativePath": "raio-manifest/production.json", "bytes": {}, "sha256": "{sha256}" }}
  ],
  "overrides": [],
  "checks": [],
  "details": {{}}
}}"#,
            report_bytes.len(),
        );
        fs::write(manifest_dir.join("manifest.json"), manifest_json).expect("write manifest.json");
    }

    const VALID_REPORT: &str = r#"{
  "prefix": "SMITH",
  "digits": 6,
  "firstNumber": 1,
  "lastNumber": 5,
  "nextNumber": 6,
  "files": [
    { "batesStart": "SMITH000001", "batesEnd": "SMITH000003" },
    { "batesStart": "SMITH000004", "batesEnd": "SMITH000005" }
  ]
}"#;

    #[test]
    fn reads_and_verifies_a_well_formed_continuation_report() {
        let dir = tempdir();
        write_continuation_fixture(dir.path(), VALID_REPORT, "2026-07-14T10:00:00.000Z");

        let summary = read_production_continuation_sync(dir.path()).expect("valid fixture reads");
        assert_eq!(summary.prefix, "SMITH");
        assert_eq!(summary.digits, 6);
        assert_eq!(summary.next_number, 6);
        assert_eq!(summary.last_bates, "SMITH000005");
        assert_eq!(summary.created_at, "2026-07-14T10:00:00.000Z");
        assert_eq!(summary.file_count, 2);
    }

    #[test]
    fn rejects_a_folder_with_no_manifest() {
        let dir = tempdir();
        let error = read_production_continuation_sync(dir.path()).expect_err("no manifest");
        assert!(
            error.contains("doesn't look like a RaioPDF production package"),
            "{error}"
        );
    }

    #[test]
    fn rejects_a_grant_that_is_not_a_directory() {
        let dir = tempdir();
        let file_path = dir.path().join("not-a-folder.txt");
        fs::write(&file_path, b"not a folder").expect("write file");

        let error = read_production_continuation_sync(&file_path).expect_err("not a directory");
        assert_eq!(error, "Selected item is not a folder.");
    }

    #[test]
    fn rejects_a_report_edited_after_the_manifest_recorded_its_hash() {
        let dir = tempdir();
        write_continuation_fixture(dir.path(), VALID_REPORT, "2026-07-14T10:00:00.000Z");
        // Edit the report bytes on disk WITHOUT touching the manifest's recorded
        // hash -- exactly what a hand-edited package looks like.
        fs::write(
            dir.path().join("raio-manifest").join("production.json"),
            VALID_REPORT.replace("\"nextNumber\": 6", "\"nextNumber\": 999"),
        )
        .expect("tamper with report");

        let error = read_production_continuation_sync(dir.path()).expect_err("tampered report");
        assert!(
            error.contains("doesn't match the package manifest"),
            "{error}"
        );
    }

    #[test]
    fn rejects_overlapping_bates_ranges() {
        let dir = tempdir();
        let report = r#"{
  "prefix": "OVLP",
  "digits": 6,
  "firstNumber": 1,
  "lastNumber": 2,
  "nextNumber": 3,
  "files": [
    { "batesStart": "OVLP000001", "batesEnd": "OVLP000002" },
    { "batesStart": "OVLP000002", "batesEnd": "OVLP000003" }
  ]
}"#;
        write_continuation_fixture(dir.path(), report, "2026-07-14T10:00:00.000Z");

        let error = read_production_continuation_sync(dir.path()).expect_err("overlapping ranges");
        assert!(error.contains("gap or overlap"), "{error}");
    }

    #[test]
    fn rejects_a_last_number_next_number_mismatch() {
        let dir = tempdir();
        let report = VALID_REPORT.replace("\"nextNumber\": 6", "\"nextNumber\": 12");
        write_continuation_fixture(dir.path(), &report, "2026-07-14T10:00:00.000Z");

        let error = read_production_continuation_sync(dir.path())
            .expect_err("lastNumber/nextNumber mismatch");
        assert!(error.contains("don't line up"), "{error}");
    }

    #[test]
    fn rejects_a_prefix_that_does_not_match_a_bates_row() {
        let dir = tempdir();
        let report = VALID_REPORT.replace(
            "\"batesStart\": \"SMITH000001\"",
            "\"batesStart\": \"JONES000001\"",
        );
        write_continuation_fixture(dir.path(), &report, "2026-07-14T10:00:00.000Z");

        let error =
            read_production_continuation_sync(dir.path()).expect_err("prefix drift in a row");
        assert!(error.contains("doesn't match its prefix"), "{error}");
    }
}
