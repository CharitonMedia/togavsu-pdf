//! Commands backing the "Open Raio to AI" preference.
//!
//! The enable flag is a single OS/user-scoped file that the standalone
//! `raiopdf-mcp` connector reads on startup (see `apps/mcp/src/gate.ts`). Both
//! sides MUST agree on the location and the "enabled" markers, so this mirrors
//! `gate.ts` exactly: `($XDG_CONFIG_HOME || $APPDATA || ~/.config)/me.macrify.raiopdf/mcp-enabled`.

use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use engine_sidecar_core::path_ops::PathOpError;
use serde::Serialize;

use crate::{DirectoryGrants, FileGrants};

const FLAG_DIR: &str = "me.macrify.raiopdf";
const FLAG_FILE: &str = "mcp-enabled";
const ENABLED_MARKERS: [&str; 6] = ["1", "true", "enabled", "enable", "on", "yes"];

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct McpStatus {
    enabled: bool,
    path: Option<String>,
}

// Togavsu: the package commands' argument and answer shapes, their one-shot
// translation and the Bates continuation read moved to engine-sidecar-core
// (package_commands) so apps/serverd runs the same conversion. The shell
// imports them back under their old names.
use engine_sidecar_core::package_commands::{
    batch_cleanup_shell_output, filing_packet_shell_output, production_set_one_shot_input,
    production_set_shell_output, read_production_continuation_sync, BatchCleanupOneShotInput,
    BatchCleanupOperations, BatchCleanupShellOutput, FilingPacketOneShotInput,
    FilingPacketShellOutput, FilingPacketSource, FilingPacketSourceGrant,
    ProductionContinuationSummary, ProductionSetOneShotInput, ProductionSetShellArgs,
    ProductionSetShellOutput,
};

#[cfg(test)]
mod production_set_args_fixture {
    //! The shell half of the `build_production_set` IPC seam.
    //!
    //! The fixture read here is generated and asserted by the renderer in
    //! `apps/ui/src/lib/productionSetArgs.test.ts`. Neither side owns the
    //! contract alone: the renderer proves it still emits this shape, and these
    //! tests prove the shell still accepts it and translates it correctly.
    //!
    //! What this catches that nothing else did: a field renamed on either side.
    //! Tauri binds command arguments by name, so a rename used to mean the shell
    //! received `None` and quietly dropped the option — a wrong production with
    //! no error. `deny_unknown_fields` plus this fixture turn that into a
    //! failing test.

    use super::*;

    const FIXTURE: &str = include_str!("../fixtures/production-set-shell-args.json");

    fn parse() -> ProductionSetShellArgs {
        serde_json::from_str(FIXTURE).expect("renderer fixture must deserialize")
    }

    #[test]
    fn accepts_the_renderer_payload() {
        let args = parse();
        assert_eq!(args.sources.len(), 3);
        assert_eq!(args.prefix, "SMITH");
        assert_eq!(args.start, Some(100));
        assert_eq!(args.digits, Some(6));
        assert_eq!(args.duplicate_handling.as_deref(), Some("produce-once"));
        assert_eq!(args.withheld_handling.as_deref(), Some("slip-sheet"));
        assert!(args.include_load_files);
        assert!(args.include_filename_in_privilege_log);
    }

    #[test]
    fn rejects_a_field_the_shell_does_not_know() {
        // `deny_unknown_fields` is the whole point of the struct: a renderer
        // that starts sending an option this build cannot honour must fail
        // loudly rather than have it silently ignored.
        let mut value: serde_json::Value = serde_json::from_str(FIXTURE).unwrap();
        value["someFutureOption"] = serde_json::json!(true);

        let parsed = serde_json::from_value::<ProductionSetShellArgs>(value);
        assert!(
            parsed.is_err(),
            "unknown fields must be rejected, not ignored"
        );
    }

    #[test]
    fn rejects_an_unknown_field_on_a_source_too() {
        // The outer struct guarding itself is not enough: the fields whose
        // silent loss actually costs something -- status, privilegeAsserted,
        // basis -- are on the nested source. A top-level-only guard would let
        // a renamed `privilegeAsserted` become None and put a withheld
        // document out with an empty privilege-log row.
        let mut value: serde_json::Value = serde_json::from_str(FIXTURE).unwrap();
        value["sources"][2]["privilegeAssertedV2"] = serde_json::json!("Attorney-client privilege");

        assert!(
            serde_json::from_value::<ProductionSetShellArgs>(value).is_err(),
            "unknown fields on a source must be rejected, not silently dropped"
        );
    }

    #[test]
    fn a_renamed_privilege_field_does_not_silently_blank_the_log() {
        // Same failure, stated as the outcome that matters.
        let mut value: serde_json::Value = serde_json::from_str(FIXTURE).unwrap();
        let withheld = value["sources"][2].as_object_mut().unwrap();
        let asserted = withheld.remove("privilegeAsserted").unwrap();
        withheld.insert("privilege_asserted".to_string(), asserted);

        assert!(
            serde_json::from_value::<ProductionSetShellArgs>(value).is_err(),
            "a snake_case slip on the renderer must fail, not withhold without a basis"
        );
    }

    #[test]
    fn a_renamed_field_does_not_silently_become_none() {
        // The exact historical failure mode: `continuationOverrideReason`
        // arriving under any other spelling must fail, not quietly disable the
        // override and renumber a production.
        let mut value: serde_json::Value = serde_json::from_str(FIXTURE).unwrap();
        let object = value.as_object_mut().unwrap();
        let reason = object.remove("continuationOverrideReason").unwrap();
        object.insert("continuationOverrideReasonV2".to_string(), reason);

        assert!(serde_json::from_value::<ProductionSetShellArgs>(value).is_err());
    }

    /// The fixture carries placeholder grants and a Windows-shaped `outputDir`,
    /// because it is a record of the RENDERER's payload shape, not of any real
    /// filesystem. Re-point all three at this run's temp dir so the translation
    /// under test resolves something on every platform — `resolve_output_dir`
    /// walks ancestors until one exists, so a literal `C:/matters/out` is an
    /// error anywhere but Windows.
    fn parse_with_real_grants(
        temp: &std::path::Path,
        file_grants: &FileGrants,
        directory_grants: &DirectoryGrants,
    ) -> ProductionSetShellArgs {
        let mut args = parse();
        let names = ["produced.pdf", "redacted.pdf", "withheld.pdf"];
        for (source, name) in args.sources.iter_mut().zip(names) {
            source.grant = file_grants.grant(temp.join(name)).expect("file grant");
        }
        args.continue_from = Some(
            directory_grants
                .grant(temp.join("prior-production"))
                .expect("directory grant"),
        );
        args.output_dir = temp
            .join("out")
            .to_str()
            .expect("temp dir is utf-8")
            .to_string();
        args
    }

    #[test]
    fn translates_grants_to_paths_and_nests_the_continuation_override() {
        let temp = tempfile::tempdir().expect("tempdir");
        let file_grants = FileGrants::default();
        let directory_grants = DirectoryGrants::default();
        let args = parse_with_real_grants(temp.path(), &file_grants, &directory_grants);

        let input = to_one_shot_input(args, &file_grants, &directory_grants).expect("translation");

        // Grants became real paths, and no grant string survived into the payload.
        assert!(input.sources[0].path.ends_with("produced.pdf"));
        assert!(input
            .continue_from
            .as_deref()
            .unwrap()
            .ends_with("prior-production"));

        // The flat renderer field became the nested one-shot shape.
        let override_reason = input.continuation_override.as_ref().expect("override kept");
        assert_eq!(
            override_reason.reason,
            "Reserved 100 numbers for a rolling production"
        );

        // Per-source choices survive the hop unchanged.
        assert_eq!(input.sources[2].status.as_deref(), Some("withhold"));
        assert_eq!(
            input.sources[2].privilege_asserted.as_deref(),
            Some("Attorney-client privilege")
        );
        // A produced document carries no privilege text.
        assert_eq!(input.sources[0].status, None);
        assert_eq!(input.sources[0].privilege_asserted, None);
    }

    #[test]
    fn serializes_to_the_shape_the_one_shot_connector_expects() {
        let temp = tempfile::tempdir().expect("tempdir");
        let file_grants = FileGrants::default();
        let directory_grants = DirectoryGrants::default();
        let mut args = parse_with_real_grants(temp.path(), &file_grants, &directory_grants);
        // No continuation on this path: the point here is the wire shape.
        args.continue_from = None;

        let input = to_one_shot_input(args, &file_grants, &directory_grants).unwrap();
        let json = serde_json::to_value(&input).unwrap();

        // camelCase on the wire, nested override, and no renderer-only keys.
        assert!(json.get("includeLoadFiles").is_some());
        assert!(json.get("continuationOverride").is_some());
        assert!(json.get("continuationOverrideReason").is_none());
        assert!(json.get("sources").unwrap()[0].get("path").is_some());
        assert!(json.get("sources").unwrap()[0].get("grant").is_none());
    }
}

/// Translate the renderer's grant-shaped arguments into the path-shaped payload
/// the one-shot connector expects.
///
/// Split out of the command so it can be tested without a Tauri runtime: this
/// is where grants become filesystem paths and where the flat
/// `continuationOverrideReason` becomes nested `continuationOverride`. A
/// resolved path never crosses back over IPC to the renderer.
// Togavsu: the translation itself moved to engine-sidecar-core
// (production_set_one_shot_input); the shell passes its grant tables in.
fn to_one_shot_input(
    args: ProductionSetShellArgs,
    file_grants: &FileGrants,
    directory_grants: &DirectoryGrants,
) -> Result<ProductionSetOneShotInput, String> {
    production_set_one_shot_input(
        args,
        resolve_output_dir,
        |grant| resolve_source_path(file_grants, grant),
        |grant| path_to_utf8_string(directory_grants.resolve(grant)?, "Prior production folder"),
    )
}

fn config_root() -> PathBuf {
    if let Some(dir) = std::env::var_os("XDG_CONFIG_HOME") {
        return PathBuf::from(dir);
    }
    if let Some(dir) = std::env::var_os("APPDATA") {
        return PathBuf::from(dir);
    }
    if let Some(home) = std::env::var_os("HOME") {
        return PathBuf::from(home).join(".config");
    }
    std::env::temp_dir()
}

fn flag_path() -> PathBuf {
    config_root().join(FLAG_DIR).join(FLAG_FILE)
}

fn is_enabled() -> bool {
    match fs::read_to_string(flag_path()) {
        Ok(contents) => ENABLED_MARKERS.contains(&contents.trim().to_ascii_lowercase().as_str()),
        Err(_) => false,
    }
}

fn resolve_mcp_binary() -> Option<PathBuf> {
    if let Some(explicit) = std::env::var_os("RAIOPDF_MCP_BIN").map(PathBuf::from) {
        return explicit.exists().then_some(explicit);
    }

    let exe_dir = std::env::current_exe()
        .ok()
        .and_then(|path| path.parent().map(PathBuf::from))?;
    let binary = if cfg!(windows) {
        "raiopdf-mcp.exe"
    } else {
        "raiopdf-mcp"
    };

    [
        exe_dir.join(binary),
        exe_dir.join("resources").join(binary),
        exe_dir.join("binaries").join(binary),
    ]
    .into_iter()
    .find(|candidate| candidate.exists())
}

pub(crate) fn mcp_one_shot_runtime_available(resource_dir: Option<&Path>) -> bool {
    if std::env::var_os("RAIOPDF_MCP_BIN")
        .map(PathBuf::from)
        .is_some_and(|path| path.is_file())
    {
        return true;
    }

    if resolve_mcp_binary().is_none() {
        return false;
    }

    let Some(resource_dir) = resolve_mcp_resource_dir(resource_dir) else {
        return false;
    };
    let payload_dir = resource_dir.join("payload");
    let node = engine_sidecar_core::runtime::find_payload_tool(
        &payload_dir,
        engine_sidecar_core::runtime::PayloadTool::Node,
        engine_sidecar_core::runtime::RuntimePlatform::current(),
    );
    let entrypoint = resource_dir
        .join("payload")
        .join("mcp")
        .join("app")
        .join("index.mjs");
    node.is_some() && entrypoint.is_file()
}

fn resolve_mcp_resource_dir(app_resource_dir: Option<&Path>) -> Option<PathBuf> {
    if let Some(explicit) = std::env::var_os("RAIOPDF_RESOURCE_DIR").map(PathBuf::from) {
        if explicit.join("payload").is_dir() {
            return Some(explicit);
        }
    }

    if let Some(resource_dir) = app_resource_dir {
        if resource_dir.join("payload").is_dir() {
            return Some(resource_dir.to_path_buf());
        }
    }

    let exe_dir = std::env::current_exe()
        .ok()
        .and_then(|path| path.parent().map(PathBuf::from))?;

    let mut candidates = vec![
        exe_dir.clone(),
        exe_dir.join("resources"),
        exe_dir.join("resource"),
        exe_dir.join("Resources"),
        exe_dir.join("_up_"),
        exe_dir.join("_up_").join("resources"),
        exe_dir
            .parent()
            .map(|parent| parent.join("Resources"))
            .unwrap_or_else(|| exe_dir.join("..").join("Resources")),
    ];
    if cfg!(target_os = "linux") {
        candidates.extend(engine_sidecar_core::linux_bundle_resource_dirs(&exe_dir));
    }
    candidates
        .into_iter()
        .find(|candidate| candidate.join("payload").is_dir())
}

#[tauri::command]
pub fn mcp_status() -> McpStatus {
    McpStatus {
        enabled: is_enabled(),
        path: resolve_mcp_binary().map(|path| path.to_string_lossy().into_owned()),
    }
}

#[tauri::command]
pub fn mcp_set_enabled(enabled: bool) -> Result<(), String> {
    let path = flag_path();

    if enabled {
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent)
                .map_err(|error| format!("failed to create MCP config directory: {error}"))?;
        }
        fs::write(&path, "enabled\n")
            .map_err(|error| format!("failed to enable RaioPDF MCP: {error}"))?;
    } else {
        match fs::remove_file(&path) {
            Ok(()) => {}
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
            Err(error) => return Err(format!("failed to disable RaioPDF MCP: {error}")),
        }
    }

    Ok(())
}

/// Deadline for the package one-shot commands, scaled by input volume so a
/// legitimately large job never gets cut short while a wedged child can't
/// hang the app forever. `per_file` carries the per-document cost of the
/// heaviest operation the tool can run (OCR dominates batch cleanup; PDF/A
/// conversion dominates filing packets).
fn package_one_shot_timeout(file_count: usize, total_bytes: u64, per_file: Duration) -> Duration {
    const BASE: Duration = Duration::from_secs(600);
    let per_size = Duration::from_secs(15 * total_bytes.div_ceil(50 * 1024 * 1024));
    BASE + per_file * u32::try_from(file_count).unwrap_or(u32::MAX) + per_size
}

/// Per-file allowance for jobs that can run OCR — matches the OCR toolchain's
/// own 30-minute-per-document ceiling so the deadline never undercuts a
/// legitimate run.
const OCR_PER_FILE_TIMEOUT: Duration = Duration::from_secs(1800);

fn file_size_or_zero(path: &str) -> u64 {
    fs::metadata(path)
        .map(|metadata| metadata.len())
        .unwrap_or(0)
}

/// One-shot children block the calling thread for the whole run, so commands
/// must never execute them inline — a sync `#[tauri::command]` runs on the
/// main/UI thread and would freeze the window for the duration of the job.
async fn run_one_shot_on_blocking_pool<T: Serialize + Send + 'static>(
    tool_name: &'static str,
    input: T,
    timeout: Duration,
) -> Result<Vec<u8>, String> {
    tauri::async_runtime::spawn_blocking(move || {
        run_mcp_one_shot_with_options(
            tool_name,
            &input,
            McpOneShotOptions {
                timeout: Some(timeout),
                node_options: None,
            },
        )
    })
    .await
    .map_err(|error| format!("RaioPDF's background task failed: {error}"))?
}

// ---- Bates continuation ----
//
// Togavsu: the read and its checks (`read_production_continuation_sync`) moved
// to engine-sidecar-core (package_commands).

#[tauri::command]
pub async fn read_production_continuation(
    directory_grant: String,
    directory_grants: tauri::State<'_, DirectoryGrants>,
) -> Result<ProductionContinuationSummary, String> {
    let root = directory_grants.resolve(&directory_grant)?;
    crate::on_command_blocking_pool(move || read_production_continuation_sync(&root)).await
}

#[tauri::command]
pub async fn build_production_set(
    args: ProductionSetShellArgs,
    file_grants: tauri::State<'_, FileGrants>,
    directory_grants: tauri::State<'_, DirectoryGrants>,
) -> Result<ProductionSetShellOutput, String> {
    let input = to_one_shot_input(args, &file_grants, &directory_grants)?;
    let file_count = input.sources.len();
    let total_bytes = input
        .sources
        .iter()
        .map(|source| file_size_or_zero(&source.path))
        .sum();
    let timeout = package_one_shot_timeout(file_count, total_bytes, Duration::from_secs(30));
    let stdout = run_one_shot_on_blocking_pool("build_production_set", input, timeout).await?;
    // Togavsu: reading the answer moved to engine-sidecar-core (package_commands).
    production_set_shell_output(&stdout)
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HashFileForGrantOutput {
    sha256: String,
}

/// Streaming SHA-256 of a grant-resolved file, hex-encoded.
///
/// Backs the Production Set UI's advisory add-time duplicate badge for
/// above-threshold (descriptor-kind) sources, whose bytes never load into
/// the WebView -- a bytes-kind source hashes client-side via
/// `crypto.subtle.digest` instead, needing no round trip here. Reuses
/// `path_ops::sha256_file`, the same streaming hasher the protected-output
/// drift guard (`ensure_forbidden_sources_unchanged`) already uses, rather
/// than a second implementation.
///
/// This is advisory only: the production build re-groups duplicates
/// authoritatively from ITS OWN planning-pass hashes
/// (`packages/production-set`), so a stale read here (the file changed
/// between add and build) or a failed one only ever affects the UI badge,
/// never what actually gets produced -- callers should treat any error as
/// "skip the badge for this row," not surface it as a build blocker.
#[tauri::command]
pub async fn hash_file_for_grant(
    grant: String,
    file_grants: tauri::State<'_, FileGrants>,
) -> Result<HashFileForGrantOutput, PathOpError> {
    let path = crate::path_ops::resolve_grant(&file_grants, &grant)?;
    crate::path_ops::on_blocking_pool(move || hash_path_sha256(&path)).await
}

/// The command's actual work, split out so it's testable against a plain
/// `&Path` -- `tauri::State` has no public constructor outside the app
/// manager, so (as with `read_production_continuation_sync` above) the
/// grant-resolution step stays in the thin command and everything after it
/// is a free function.
fn hash_path_sha256(
    path: &Path,
) -> engine_sidecar_core::path_ops::OpResult<HashFileForGrantOutput> {
    crate::path_ops::sha256_file(path).map(|digest| HashFileForGrantOutput {
        sha256: digest.iter().map(|byte| format!("{byte:02x}")).collect(),
    })
}

#[tauri::command]
pub async fn batch_cleanup(
    input_grants: Vec<String>,
    output_dir: String,
    pack_id: Option<String>,
    operations: BatchCleanupOperations,
    file_grants: tauri::State<'_, FileGrants>,
) -> Result<BatchCleanupShellOutput, String> {
    let output_dir = resolve_output_dir(&output_dir)?;
    let inputs = input_grants
        .iter()
        .map(|grant| resolve_source_path(&file_grants, grant))
        .collect::<Result<Vec<_>, String>>()?;
    let file_count = inputs.len();
    let total_bytes = inputs.iter().map(|path| file_size_or_zero(path)).sum();
    // OCR is the open-ended cost: the toolchain itself allows up to 30 minutes
    // per document, so the deadline must never undercut a legitimate run.
    let per_file = if operations.ocr_mode == "off" {
        Duration::from_secs(180)
    } else {
        OCR_PER_FILE_TIMEOUT
    };

    let input = BatchCleanupOneShotInput {
        inputs,
        output_dir,
        pack_id,
        operations,
    };
    let timeout = package_one_shot_timeout(file_count, total_bytes, per_file);
    let stdout = run_one_shot_on_blocking_pool("batch_cleanup", input, timeout).await?;
    // Togavsu: reading the answer moved to engine-sidecar-core (package_commands).
    batch_cleanup_shell_output(&stdout)
}

#[tauri::command]
#[allow(clippy::too_many_arguments)]
pub async fn build_filing_packet(
    sources: Vec<FilingPacketSourceGrant>,
    output_dir: String,
    pack: String,
    layout_mode: String,
    prefix_filenames: bool,
    max_file_bytes: Option<u64>,
    max_envelope_bytes: Option<u64>,
    selected_step_ids: Vec<String>,
    split_size_mb: Option<f64>,
    file_grants: tauri::State<'_, FileGrants>,
) -> Result<FilingPacketShellOutput, String> {
    let output_dir = resolve_output_dir(&output_dir)?;
    let sources = sources
        .into_iter()
        .map(|source| {
            Ok(FilingPacketSource {
                path: resolve_source_path(&file_grants, &source.grant)?,
                display_name: source.display_name,
            })
        })
        .collect::<Result<Vec<_>, String>>()?;
    let file_count = sources.len();
    let total_bytes = sources
        .iter()
        .map(|source| file_size_or_zero(&source.path))
        .sum();

    let input = FilingPacketOneShotInput {
        sources,
        output_dir,
        pack,
        layout_mode,
        prefix_filenames,
        max_file_bytes,
        max_envelope_bytes,
        selected_step_ids,
        split_size_mb,
    };
    // The make-searchable step runs OCR on every source, so it gets the
    // OCR-sized per-file budget; otherwise PDF/A conversion dominates.
    let per_file = if input
        .selected_step_ids
        .iter()
        .any(|id| id == "make-searchable")
    {
        OCR_PER_FILE_TIMEOUT
    } else {
        Duration::from_secs(120)
    };
    let timeout = package_one_shot_timeout(file_count, total_bytes, per_file);
    let stdout = run_one_shot_on_blocking_pool("build_filing_packet", input, timeout).await?;
    // Togavsu: reading the answer moved to engine-sidecar-core (package_commands).
    filing_packet_shell_output(&stdout)
}

fn path_to_utf8_string(path: PathBuf, what: &str) -> Result<String, String> {
    path.into_os_string()
        .into_string()
        .map_err(|_| format!("{what} path is not valid UTF-8"))
}

/// Resolves a renderer-supplied grant to a real filesystem path. The grant
/// registry is the same one backing every other file operation (open, save,
/// range reads) -- an unrecognized or expired grant fails closed rather than
/// falling back to treating the input as a literal path.
fn resolve_source_path(file_grants: &FileGrants, grant: &str) -> Result<String, String> {
    path_to_utf8_string(file_grants.resolve(grant)?, "File grant")
}

/// Validates the output folder in Rust before it's used by any of the
/// one-shot subprocess commands.
///
/// Unlike the other save/export flows that use `validate_output_directory`
/// directly, a fresh (not-yet-existing) package root is a supported input
/// here: `PackageWriter` (`packages/package-writer/src/index.ts`) creates the
/// root and its `upload/`/`raio-manifest/` subdirectories recursively,
/// refusing only an existing *non-empty* root. So rather than requiring the
/// full path to already exist, this walks up to the nearest existing
/// ancestor, validates that ancestor is a real directory, and re-appends
/// whatever trailing segments don't exist yet -- a nonsense path (no existing
/// ancestor at all) still fails fast.
fn resolve_output_dir(output_dir: &str) -> Result<String, String> {
    let path = Path::new(output_dir);

    let mut missing_segments = Vec::new();
    let mut existing_ancestor = path;
    while !existing_ancestor.exists() {
        let name = existing_ancestor.file_name().ok_or_else(|| {
            format!(
                "No existing parent folder found for {}",
                path.to_string_lossy()
            )
        })?;
        missing_segments.push(name.to_os_string());
        existing_ancestor = existing_ancestor.parent().ok_or_else(|| {
            format!(
                "No existing parent folder found for {}",
                path.to_string_lossy()
            )
        })?;
    }

    let mut resolved = crate::validate_output_directory(existing_ancestor)?;
    for segment in missing_segments.into_iter().rev() {
        resolved.push(segment);
    }

    path_to_utf8_string(resolved, "Selected output folder")
}

pub(crate) struct McpOneShotOptions {
    pub timeout: Option<Duration>,
    pub node_options: Option<String>,
}

// Togavsu: the security flag, its NODE_OPTIONS choke point and the failure
// sanitizer moved to engine-sidecar-core (op_support) so apps/serverd shares them.
pub(crate) use engine_sidecar_core::op_support::NODE_SECURITY_FLAG;
use engine_sidecar_core::op_support::{one_shot_node_options, sanitize_one_shot_failure};

/// Build the one-shot child command.
///
/// Extracted from the spawn path purely so the argument ORDER is asserted by a
/// test rather than only described in a comment. `--one-shot <tool>` must be
/// the only arguments and the marker must come first: the launcher execs
/// `node <entrypoint> <args...>`, so anything preceding the marker shifts the
/// token the runtime dispatches on. Passing the hardening flag positionally
/// did exactly that and shipped broken in v0.1.0–v0.1.2, disabling every
/// one-shot tool. A comment did not stop it happening three times; a test can.
fn build_one_shot_command(
    binary: &std::path::Path,
    tool_name: &str,
    node_options: Option<String>,
) -> Command {
    let mut command = Command::new(binary);
    command
        .args(["--one-shot", tool_name])
        .env("NODE_OPTIONS", one_shot_node_options(node_options))
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    engine_sidecar_core::configure_child_process(&mut command);
    command
}

pub(crate) fn run_mcp_one_shot_with_options<T: Serialize>(
    tool_name: &str,
    input: &T,
    options: McpOneShotOptions,
) -> Result<Vec<u8>, String> {
    let binary = resolve_mcp_binary().ok_or_else(|| {
        "RaioPDF's built-in tools are missing. Your installation may be incomplete — reinstall RaioPDF and try again."
            .to_string()
    })?;
    let payload = serde_json::to_vec(input)
        .map_err(|error| format!("failed to encode {tool_name} request: {error}"))?;

    let mut command = build_one_shot_command(&binary, tool_name, options.node_options);

    let child = command.spawn().map_err(|_| {
        "RaioPDF couldn't start its built-in tools. Reinstall RaioPDF and try again.".to_string()
    })?;

    let output = run_one_shot_child(child, payload, tool_name, options.timeout)?;

    if !output.status.success() {
        return Err(sanitize_one_shot_failure(&output.stderr));
    }

    Ok(output.stdout)
}

struct OneShotChildOutput {
    status: std::process::ExitStatus,
    stdout: Vec<u8>,
    stderr: Vec<u8>,
}

/// Drives a spawned one-shot child to completion. The request payload is
/// written from a dedicated thread and stdout/stderr are drained concurrently
/// so neither side can deadlock on a full pipe (a large request plus a chatty
/// child would otherwise block both processes forever), then the optional
/// deadline is enforced against the whole tree.
fn run_one_shot_child(
    mut child: std::process::Child,
    payload: Vec<u8>,
    tool_name: &str,
    timeout: Option<Duration>,
) -> Result<OneShotChildOutput, String> {
    use std::io::Read;

    let mut stdin = child
        .stdin
        .take()
        .ok_or_else(|| "failed to open RaioPDF MCP stdin".to_string())?;
    let mut stdout = child
        .stdout
        .take()
        .ok_or_else(|| "failed to open RaioPDF MCP stdout".to_string())?;
    let mut stderr = child
        .stderr
        .take()
        .ok_or_else(|| "failed to open RaioPDF MCP stderr".to_string())?;

    // Write errors are intentionally ignored: a child that exits before
    // consuming the payload surfaces through its exit status, not the broken
    // pipe. Dropping stdin at thread end delivers EOF.
    let stdin_writer = std::thread::spawn(move || {
        let _ = stdin.write_all(&payload);
    });
    let stdout_reader = std::thread::spawn(move || {
        let mut buffer = Vec::new();
        let _ = stdout.read_to_end(&mut buffer);
        buffer
    });
    let stderr_reader = std::thread::spawn(move || {
        let mut buffer = Vec::new();
        let _ = stderr.read_to_end(&mut buffer);
        buffer
    });
    let started = Instant::now();
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {
                if let Some(timeout) = timeout {
                    if started.elapsed() >= timeout {
                        kill_child_tree(&mut child);
                        let _ = child.wait();
                        join_io(stdin_writer, stdout_reader, stderr_reader);
                        return Err(
                            "That took too long and was stopped. Try again, or with fewer or smaller files."
                                .to_string(),
                        );
                    }
                }
                std::thread::sleep(Duration::from_millis(100));
            }
            Err(error) => {
                kill_child_tree(&mut child);
                let _ = child.wait();
                join_io(stdin_writer, stdout_reader, stderr_reader);
                return Err(format!("failed to poll {tool_name} response: {error}"));
            }
        }
    };

    let (stdout, stderr) = join_io(stdin_writer, stdout_reader, stderr_reader);
    Ok(OneShotChildOutput {
        status,
        stdout,
        stderr,
    })
}

fn join_io(
    stdin_writer: std::thread::JoinHandle<()>,
    stdout_reader: std::thread::JoinHandle<Vec<u8>>,
    stderr_reader: std::thread::JoinHandle<Vec<u8>>,
) -> (Vec<u8>, Vec<u8>) {
    let _ = stdin_writer.join();
    (
        stdout_reader.join().unwrap_or_default(),
        stderr_reader.join().unwrap_or_default(),
    )
}

/// The Node one-shot spawns its own helpers (qpdf, Ghostscript, the engine
/// host); killing only the direct child would orphan them with open handles
/// inside the work dir, so take the whole tree down.
fn kill_child_tree(child: &mut std::process::Child) {
    engine_sidecar_core::kill_process_tree(child);
}

#[cfg(test)]
mod tests {
    use super::{
        build_one_shot_command, hash_path_sha256, one_shot_node_options, package_one_shot_timeout,
        resolve_output_dir, sanitize_one_shot_failure, NODE_SECURITY_FLAG,
    };
    use engine_sidecar_core::package_commands::{
        ProductionSetSource, ProductionSetSourceGrant, ProductionSetStampPlacement,
    };
    use std::fs;
    use std::time::Duration;

    const GENERIC_FAILURE: &str = "RaioPDF couldn't complete that operation. Please try again.";

    // Togavsu: the continuation read's tests moved with it to
    // engine-sidecar-core (package_commands).

    #[test]
    fn one_shot_marker_is_first_and_alone_on_the_command_line() {
        // Guards the defect that shipped in v0.1.0-v0.1.2: a flag placed before
        // `--one-shot` shifts the token the runtime dispatches on, silently
        // disabling every one-shot tool. Until now the rule lived only in a
        // comment, and it was broken three releases running.
        let command = build_one_shot_command(
            std::path::Path::new("raiopdf-mcp"),
            "build_production_set",
            None,
        );

        let args: Vec<_> = command.get_args().map(|arg| arg.to_owned()).collect();
        assert_eq!(
            args,
            vec!["--one-shot", "build_production_set"],
            "the marker must come first and be the ONLY arguments"
        );
    }

    #[test]
    fn one_shot_hardening_never_rides_on_the_command_line() {
        // The corollary: the security flag must travel via NODE_OPTIONS, never
        // as an argument. This asserts the negative directly.
        let command = build_one_shot_command(
            std::path::Path::new("raiopdf-mcp"),
            "batch_cleanup",
            Some("--max-old-space-size=8192".to_string()),
        );

        assert!(
            !command
                .get_args()
                .any(|arg| arg.to_string_lossy().contains(NODE_SECURITY_FLAG)),
            "hardening flag must not appear as an argument"
        );

        let node_options = command
            .get_envs()
            .find(|(key, _)| *key == std::ffi::OsStr::new("NODE_OPTIONS"))
            .and_then(|(_, value)| value)
            .expect("NODE_OPTIONS must be set on every one-shot child")
            .to_string_lossy()
            .into_owned();

        assert!(node_options.contains(NODE_SECURITY_FLAG));
        assert!(node_options.contains("--max-old-space-size=8192"));
    }

    #[test]
    fn node_security_flag_travels_via_node_options() {
        assert_eq!(one_shot_node_options(None), NODE_SECURITY_FLAG);
        assert_eq!(
            one_shot_node_options(Some("--max-old-space-size=8192".to_string())),
            format!("--max-old-space-size=8192 {NODE_SECURITY_FLAG}")
        );
        // An ambient NODE_OPTIONS that already carries the flag isn't doubled.
        let ambient = format!("--max-old-space-size=8192 {NODE_SECURITY_FLAG}");
        assert_eq!(one_shot_node_options(Some(ambient.clone())), ambient);
    }

    #[test]
    fn package_timeout_scales_with_files_and_bytes() {
        let base = package_one_shot_timeout(0, 0, Duration::from_secs(30));
        assert_eq!(base, Duration::from_secs(600));
        let scaled = package_one_shot_timeout(4, 120 * 1024 * 1024, Duration::from_secs(30));
        // 600 base + 4×30 per-file + 3 chunks × 15s.
        assert_eq!(scaled, Duration::from_secs(600 + 120 + 45));
    }

    #[test]
    fn recovers_the_structured_child_error_message() {
        let stderr = br#"{"ok":false,"error":{"code":"ENGINE_ERROR","message":"Refusing to create a package in non-empty directory /out.","action":"Confirm RaioPDF's engine payload is installed and try again."}}"#;
        assert_eq!(
            sanitize_one_shot_failure(stderr),
            "Refusing to create a package in non-empty directory /out."
        );
    }

    #[test]
    fn skips_leading_node_warnings_before_the_json_line() {
        let stderr = b"(node:123) ExperimentalWarning: something\n{\"ok\":false,\"error\":{\"code\":\"PATH_POLICY\",\"message\":\"Output folder is not writable.\"}}\n";
        assert_eq!(
            sanitize_one_shot_failure(stderr),
            "Output folder is not writable."
        );
    }

    #[test]
    fn falls_back_to_generic_when_stderr_is_not_structured() {
        assert_eq!(sanitize_one_shot_failure(b""), GENERIC_FAILURE);
        assert_eq!(
            sanitize_one_shot_failure(b"segfault: core dumped"),
            GENERIC_FAILURE
        );
        assert_eq!(
            sanitize_one_shot_failure(br#"{"ok":false,"error":{"code":"ENGINE_ERROR"}}"#),
            GENERIC_FAILURE
        );
    }

    #[test]
    fn accepts_an_output_dir_that_already_exists() {
        let dir = tempfile::tempdir().expect("tempdir");
        let resolved = resolve_output_dir(dir.path().to_str().expect("utf8 tempdir path"))
            .expect("existing directory should resolve");
        assert_eq!(
            std::path::Path::new(&resolved),
            dir.path().canonicalize().unwrap()
        );
    }

    #[test]
    fn accepts_a_not_yet_created_package_root_under_an_existing_parent() {
        let dir = tempfile::tempdir().expect("tempdir");
        let package_root = dir.path().join("Smith Production Set 001");

        let resolved = resolve_output_dir(package_root.to_str().expect("utf8 path"))
            .expect("a fresh package root under an existing parent should resolve");

        assert_eq!(
            std::path::Path::new(&resolved),
            dir.path()
                .canonicalize()
                .unwrap()
                .join("Smith Production Set 001")
        );
        assert!(
            !package_root.exists(),
            "resolving must not create the directory itself"
        );
    }

    #[test]
    fn accepts_multiple_missing_nested_segments_under_an_existing_ancestor() {
        let dir = tempfile::tempdir().expect("tempdir");
        let package_root = dir.path().join("2026").join("Q3").join("Filing Packet");

        let resolved = resolve_output_dir(package_root.to_str().expect("utf8 path"))
            .expect("nested missing segments under an existing ancestor should resolve");

        assert_eq!(
            std::path::Path::new(&resolved),
            dir.path()
                .canonicalize()
                .unwrap()
                .join("2026")
                .join("Q3")
                .join("Filing Packet")
        );
    }

    #[test]
    fn rejects_an_output_dir_whose_existing_ancestor_is_a_file_not_a_directory() {
        let dir = tempfile::tempdir().expect("tempdir");
        let file_path = dir.path().join("not-a-folder.txt");
        std::fs::write(&file_path, b"not a folder").expect("write file");
        let package_root = file_path.join("Package");

        let error = resolve_output_dir(package_root.to_str().expect("utf8 path"))
            .expect_err("a file cannot be treated as a folder ancestor");
        assert!(
            error.contains("not a folder") || error.contains("Failed"),
            "{error}"
        );
    }

    #[test]
    fn production_set_source_grant_deserializes_designation_pages() {
        let json = r#"{"grant":"g1","designation":"Confidential","designationPages":"1-3,7"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.designation_pages.as_deref(), Some("1-3,7"));
    }

    #[test]
    fn production_set_source_grant_defaults_designation_pages_to_none_when_absent() {
        let json = r#"{"grant":"g1","designation":"Confidential"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.designation_pages, None);
    }

    #[test]
    fn production_set_source_grant_deserializes_custodian() {
        let json = r#"{"grant":"g1","designation":"Confidential","custodian":"J. Smith"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.custodian.as_deref(), Some("J. Smith"));
    }

    #[test]
    fn production_set_source_grant_defaults_custodian_to_none_when_absent() {
        let json = r#"{"grant":"g1","designation":"Confidential"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.custodian, None);
    }

    #[test]
    fn production_set_source_serializes_designation_pages_camel_case_and_omits_when_none() {
        let with_range = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: Some("Confidential".to_string()),
            designation_pages: Some("1-3,7".to_string()),
            custodian: None,
            status: None,
            privilege_asserted: None,
            basis: None,
        };
        let json = serde_json::to_string(&with_range).expect("serialize");
        assert!(json.contains(r#""designationPages":"1-3,7""#), "{json}");

        let without_range = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: None,
            designation_pages: None,
            custodian: None,
            status: None,
            privilege_asserted: None,
            basis: None,
        };
        let json = serde_json::to_string(&without_range).expect("serialize");
        assert!(!json.contains("designationPages"), "{json}");
        assert!(!json.contains("designation"), "{json}");
    }

    #[test]
    fn production_set_source_serializes_custodian_camel_case_and_omits_when_none() {
        let with_custodian = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: None,
            designation_pages: None,
            custodian: Some("J. Smith".to_string()),
            status: None,
            privilege_asserted: None,
            basis: None,
        };
        let json = serde_json::to_string(&with_custodian).expect("serialize");
        assert!(json.contains(r#""custodian":"J. Smith""#), "{json}");

        let without_custodian = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: None,
            designation_pages: None,
            custodian: None,
            status: None,
            privilege_asserted: None,
            basis: None,
        };
        let json = serde_json::to_string(&without_custodian).expect("serialize");
        assert!(!json.contains("custodian"), "{json}");
    }

    #[test]
    fn production_set_source_grant_deserializes_status_privilege_asserted_and_basis() {
        let json = r#"{"grant":"g1","status":"withhold","privilegeAsserted":"Attorney-client privilege","basis":"Internal legal memo"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.status.as_deref(), Some("withhold"));
        assert_eq!(
            source.privilege_asserted.as_deref(),
            Some("Attorney-client privilege")
        );
        assert_eq!(source.basis.as_deref(), Some("Internal legal memo"));
    }

    #[test]
    fn production_set_source_grant_defaults_status_privilege_asserted_and_basis_to_none_when_absent(
    ) {
        let json = r#"{"grant":"g1"}"#;
        let source: ProductionSetSourceGrant = serde_json::from_str(json).expect("deserialize");
        assert_eq!(source.status, None);
        assert_eq!(source.privilege_asserted, None);
        assert_eq!(source.basis, None);
    }

    #[test]
    fn production_set_source_serializes_status_privilege_asserted_basis_camel_case_and_omits_when_none(
    ) {
        let withheld = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: None,
            designation_pages: None,
            custodian: None,
            status: Some("withhold".to_string()),
            privilege_asserted: Some("Attorney-client privilege".to_string()),
            basis: Some("Internal legal memo".to_string()),
        };
        let json = serde_json::to_string(&withheld).expect("serialize");
        assert!(json.contains(r#""status":"withhold""#), "{json}");
        assert!(
            json.contains(r#""privilegeAsserted":"Attorney-client privilege""#),
            "{json}"
        );
        assert!(json.contains(r#""basis":"Internal legal memo""#), "{json}");

        let plain = ProductionSetSource {
            path: "/abs/a.pdf".to_string(),
            designation: None,
            designation_pages: None,
            custodian: None,
            status: None,
            privilege_asserted: None,
            basis: None,
        };
        let json = serde_json::to_string(&plain).expect("serialize");
        assert!(!json.contains("status"), "{json}");
        assert!(!json.contains("privilegeAsserted"), "{json}");
        assert!(!json.contains("basis"), "{json}");
    }

    #[test]
    fn production_set_stamp_placement_round_trips_camel_case_edge_and_align() {
        let placement = ProductionSetStampPlacement {
            edge: "header".to_string(),
            align: "left".to_string(),
        };
        let json = serde_json::to_string(&placement).expect("serialize");
        assert_eq!(json, r#"{"edge":"header","align":"left"}"#);

        let parsed: ProductionSetStampPlacement =
            serde_json::from_str(r#"{"edge":"footer","align":"right"}"#).expect("deserialize");
        assert_eq!(parsed.edge, "footer");
        assert_eq!(parsed.align, "right");
    }

    #[test]
    fn hash_path_sha256_streams_a_known_test_vector() {
        let dir = tempfile::tempdir().expect("tempdir");
        let path = dir.path().join("vector.txt");
        // Well-known SHA-256 test vector: sha256("abc") ==
        // ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad.
        fs::write(&path, b"abc").expect("write test vector");

        let output = hash_path_sha256(&path).expect("hash a real file");
        assert_eq!(
            output.sha256,
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
        );
    }

    #[test]
    fn hash_path_sha256_hashes_a_larger_file_across_multiple_read_chunks() {
        // `sha256_file` reads in 1 MiB chunks; exercise more than one chunk
        // so a chunk-boundary bug in the streaming loop would show up here.
        let dir = tempfile::tempdir().expect("tempdir");
        let path = dir.path().join("big.bin");
        let payload = vec![0x5au8; 2 * 1024 * 1024 + 17];
        fs::write(&path, &payload).expect("write large file");

        use sha2::{Digest, Sha256};
        let mut expected_hasher = Sha256::new();
        expected_hasher.update(&payload);
        let expected: String = expected_hasher
            .finalize()
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect();

        let output = hash_path_sha256(&path).expect("hash a real file");
        assert_eq!(output.sha256, expected);
    }

    #[test]
    fn hash_path_sha256_reports_io_error_for_a_missing_file() {
        let dir = tempfile::tempdir().expect("tempdir");
        let path = dir.path().join("does-not-exist.pdf");

        let error = hash_path_sha256(&path).expect_err("missing file should fail");
        assert_eq!(error.code, engine_sidecar_core::path_ops::ERR_IO);
    }

    /// `hash_file_for_grant`'s grant-resolution step is `resolve_grant`, a
    /// two-line wrapper that maps `FileGrants::resolve`'s `String` error
    /// onto `PathOpError { code: "INVALID_INPUT", .. }`. `resolve_grant`
    /// itself takes `tauri::State<'_, FileGrants>`, which has no public
    /// constructor outside the app manager, so it (and the full
    /// `hash_file_for_grant` command) isn't reachable from a unit test --
    /// same boundary `read_production_continuation`/`_sync` above is split
    /// around. What IS directly testable, and is the actual "does an
    /// unknown grant fail" behavior underneath the wrapper, is exercised
    /// here and in `file_grants_resolve_only_shell_owned_paths` (`lib.rs`).
    #[test]
    fn an_unknown_grant_fails_to_resolve() {
        let grants = crate::FileGrants::default();

        assert!(grants.resolve("nonexistent-grant").is_err());
    }
}
