//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! The Node one-shot lane: runs the bundled apps/mcp runtime as
//! `node <payload>/mcp/app/index.mjs --one-shot <tool>` with the JSON request on
//! stdin, the way apps/mcp-launcher sets it up for the desktop shell. The
//! security flag and its NODE_OPTIONS handling are the shell's
//! (`engine_sidecar_core::op_support`).
//!
//! A tool that needs the Stirling engine spawns an "engine host"; here that is
//! this same binary in attach mode (see `main.rs`), which hands the tool the
//! engine raio-serverd already runs instead of starting a second JVM.

use engine_sidecar_core::op_support::{one_shot_node_options, sanitize_one_shot_failure};
use serde_json::Value;
use std::{
    io::{Read, Write},
    path::{Path, PathBuf},
    process::{Child, Command, ExitStatus, Stdio},
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
    thread,
    time::{Duration, Instant},
};

use crate::tools;

pub const ATTACH_URL_ENV: &str = "RAIO_SERVERD_ATTACH_URL";
pub const LANE_TOKEN_ENV: &str = "RAIO_SERVERD_LANE_TOKEN";

/// Everything a one-shot child needs from the server.
#[derive(Clone, Debug)]
pub struct LaneEnv {
    pub payload_dir: PathBuf,
    pub app_data_dir: PathBuf,
    pub engine_host_bin: Option<PathBuf>,
    pub attach_url: String,
    pub lane_token: String,
    pub max_input_bytes: u64,
}

pub struct OneShot<'a> {
    pub tool: &'a str,
    pub input: &'a Value,
    /// Explicit NODE_OPTIONS base (the shell's heap cap for build_binder and
    /// apply_edits); `None` keeps the ambient NODE_OPTIONS.
    pub node_options: Option<String>,
    /// The shell's deadline for the lanes it runs; `None` for MCP tools, which
    /// run without one in RaioPDF's MCP server too.
    pub timeout: Option<Duration>,
    pub cancel: Arc<AtomicBool>,
}

#[derive(Debug)]
pub enum LaneError {
    /// The runtime is not installed.
    Missing(String),
    /// The child could not be started or read.
    Spawn(String),
    Cancelled,
    TimedOut,
    /// The child exited non-zero; code and message recovered from stderr.
    Failed {
        code: String,
        message: String,
    },
    /// The child exited zero but printed no JSON.
    BadOutput,
}

pub fn run(env: &LaneEnv, request: OneShot<'_>) -> Result<Value, LaneError> {
    let node = tools::node(&env.payload_dir).ok_or_else(|| {
        LaneError::Missing("The bundled Node runtime is missing from the payload.".to_string())
    })?;
    let entrypoint = tools::mcp_entrypoint(&env.payload_dir);
    if !entrypoint.is_file() {
        return Err(LaneError::Missing(
            "The bundled MCP runtime is missing from the payload.".to_string(),
        ));
    }
    let payload = serde_json::to_vec(request.input)
        .map_err(|error| LaneError::Spawn(format!("failed to encode request: {error}")))?;

    // One call at a time per package root: its leftovers are then this call's alone.
    let _package_root = PackageRoot::claim(request.input, &request.cancel)?;
    let package = PackageLeftovers::before(request.input);
    let mut command = build_command(env, &node, &entrypoint, request.tool, request.node_options);
    let child = command
        .spawn()
        .map_err(|error| LaneError::Spawn(format!("failed to start Node: {error}")))?;
    let pid = child.id();
    let output = match drive(child, payload, request.timeout, &request.cancel) {
        Ok(output) => output,
        Err(error) => {
            remove_child_outputs(request.input, pid);
            if let Some(package) = &package {
                package.remove();
            }
            return Err(error);
        }
    };

    if !output.status.success() {
        remove_child_outputs(request.input, pid);
        if let Some(package) = &package {
            package.remove();
        }
        return Err(LaneError::Failed {
            code: stderr_error_code(&output.stderr).unwrap_or_else(|| "OP_FAILED".to_string()),
            message: sanitize_one_shot_failure(&output.stderr),
        });
    }
    parse_stdout(&output.stdout).ok_or(LaneError::BadOutput)
}

fn build_command(
    env: &LaneEnv,
    node: &Path,
    entrypoint: &Path,
    tool: &str,
    node_options: Option<String>,
) -> Command {
    let mcp_dir = env.payload_dir.join("mcp");
    let mut command = Command::new(node);
    command
        .arg(entrypoint)
        .args(["--one-shot", tool])
        .current_dir(mcp_dir.join("app"))
        .env("NODE_OPTIONS", one_shot_node_options(node_options))
        .env("RAIOPDF_ENGINE_PAYLOAD_DIR", &env.payload_dir)
        .env("RAIOPDF_PDFJS_ASSET_DIR", mcp_dir.join("pdfjs"))
        .env("RAIOPDF_APP_DATA_DIR", &env.app_data_dir)
        .env(
            "RAIOPDF_MCP_MAX_INPUT_BYTES",
            env.max_input_bytes.to_string(),
        )
        .env(ATTACH_URL_ENV, &env.attach_url)
        .env(LANE_TOKEN_ENV, &env.lane_token)
        // The server's own token never reaches a child.
        .env_remove("RAIO_SERVERD_TOKEN")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    if let Some(parent) = env.payload_dir.parent() {
        command.env("RAIOPDF_ENGINE_RESOURCE_DIR", parent);
    }
    if let Some(bin) = env.engine_host_bin.as_ref() {
        command.env("RAIOPDF_ENGINE_HOST_BIN", bin);
    }
    let mut node_path = vec![mcp_dir.join("node_modules")];
    if let Some(existing) = std::env::var_os("NODE_PATH") {
        node_path.extend(std::env::split_paths(&existing));
    }
    if let Ok(value) = std::env::join_paths(node_path) {
        command.env("NODE_PATH", value);
    }
    engine_sidecar_core::configure_child_process(&mut command);
    command
}

struct ChildOutput {
    status: ExitStatus,
    stdout: Vec<u8>,
    stderr: Vec<u8>,
}

/// Write the request from a thread, drain stdout and stderr concurrently (so
/// neither side blocks on a full pipe), and stop the whole process tree on
/// cancel or on the lane's deadline.
fn drive(
    mut child: Child,
    payload: Vec<u8>,
    timeout: Option<Duration>,
    cancel: &Arc<AtomicBool>,
) -> Result<ChildOutput, LaneError> {
    let mut stdin = child.stdin.take().expect("piped stdin");
    let mut stdout = child.stdout.take().expect("piped stdout");
    let mut stderr = child.stderr.take().expect("piped stderr");
    let writer = thread::spawn(move || {
        let _ = stdin.write_all(&payload);
    });
    let out_reader = thread::spawn(move || {
        let mut buffer = Vec::new();
        let _ = stdout.read_to_end(&mut buffer);
        buffer
    });
    let err_reader = thread::spawn(move || {
        let mut buffer = Vec::new();
        let _ = stderr.read_to_end(&mut buffer);
        buffer
    });
    let join = |writer: thread::JoinHandle<()>,
                out_reader: thread::JoinHandle<Vec<u8>>,
                err_reader: thread::JoinHandle<Vec<u8>>| {
        let _ = writer.join();
        (
            out_reader.join().unwrap_or_default(),
            err_reader.join().unwrap_or_default(),
        )
    };

    let started = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                let (stdout, stderr) = join(writer, out_reader, err_reader);
                if cancel.load(Ordering::Relaxed) {
                    return Err(LaneError::Cancelled);
                }
                return Ok(ChildOutput {
                    status,
                    stdout,
                    stderr,
                });
            }
            Ok(None) => {
                let timed_out = timeout.is_some_and(|limit| started.elapsed() >= limit);
                if cancel.load(Ordering::Relaxed) || timed_out {
                    engine_sidecar_core::kill_process_tree(&mut child);
                    let _ = child.wait();
                    let _ = join(writer, out_reader, err_reader);
                    return Err(if timed_out && !cancel.load(Ordering::Relaxed) {
                        LaneError::TimedOut
                    } else {
                        LaneError::Cancelled
                    });
                }
                thread::sleep(Duration::from_millis(100));
            }
            Err(error) => {
                engine_sidecar_core::kill_process_tree(&mut child);
                let _ = child.wait();
                let _ = join(writer, out_reader, err_reader);
                return Err(LaneError::Spawn(format!("failed to poll Node: {error}")));
            }
        }
    }
}

/// Remove what a stopped or failed child left of its outputs. apps/mcp
/// reserves an output by creating it empty, and writes it through a sibling
/// temporary file named `.<name>.<child pid>.<uuid>.tmp` (paths.ts
/// prepareOutput); a child that is killed never runs its own cleanup. Only a
/// temporary file carrying this child's pid proves the output is this call's,
/// so only those outputs and temporary files are removed: a file that was
/// there before the call, or that another process made, is left alone.
fn remove_child_outputs(input: &Value, pid: u32) {
    let mut dirs: Vec<PathBuf> = Vec::new();
    for key in ["output", "outputPath", "outputDir"] {
        let Some(path) = input.get(key).and_then(Value::as_str).map(Path::new) else {
            continue;
        };
        let dir = if key == "outputDir" {
            Some(path.to_path_buf())
        } else {
            path.parent().map(Path::to_path_buf)
        };
        if let Some(dir) = dir {
            if !dirs.contains(&dir) {
                dirs.push(dir);
            }
        }
    }
    for dir in dirs {
        let Ok(entries) = std::fs::read_dir(&dir) else {
            continue;
        };
        for entry in entries.flatten() {
            let file_name = entry.file_name();
            let Some(output) = file_name
                .to_str()
                .and_then(|name| reserved_output(name, pid))
            else {
                continue;
            };
            let _ = std::fs::remove_file(entry.path());
            let reserved = dir.join(output);
            if std::fs::symlink_metadata(&reserved).is_ok_and(|meta| meta.is_file()) {
                let _ = std::fs::remove_file(reserved);
            }
        }
    }
}

/// The package roots (`outputDir`) of the calls running now. A second call for
/// the same root waits for the first to end, so the lock and staging folders
/// that appear during a call are that call's, and a failed or cancelled call's
/// cleanup can't take another's.
static PACKAGE_ROOTS: std::sync::Mutex<Vec<PathBuf>> = std::sync::Mutex::new(Vec::new());
static PACKAGE_ROOT_FREED: std::sync::Condvar = std::sync::Condvar::new();

struct PackageRoot(Option<PathBuf>);

impl PackageRoot {
    /// Wait until no other call holds this call's package root, then hold it. A
    /// call cancelled while it waits ends cancelled.
    fn claim(input: &Value, cancel: &AtomicBool) -> Result<Self, LaneError> {
        let Some(root) = input
            .get("outputDir")
            .and_then(Value::as_str)
            .map(PathBuf::from)
        else {
            return Ok(Self(None));
        };
        let mut held = PACKAGE_ROOTS
            .lock()
            .unwrap_or_else(|error| error.into_inner());
        while held.contains(&root) {
            if cancel.load(Ordering::Relaxed) {
                return Err(LaneError::Cancelled);
            }
            held = PACKAGE_ROOT_FREED
                .wait_timeout(held, Duration::from_millis(100))
                .unwrap_or_else(|error| error.into_inner())
                .0;
        }
        if cancel.load(Ordering::Relaxed) {
            return Err(LaneError::Cancelled);
        }
        held.push(root.clone());
        Ok(Self(Some(root)))
    }
}

impl Drop for PackageRoot {
    fn drop(&mut self) {
        if let Some(root) = self.0.take() {
            let mut held = PACKAGE_ROOTS
                .lock()
                .unwrap_or_else(|error| error.into_inner());
            held.retain(|path| path != &root);
            PACKAGE_ROOT_FREED.notify_all();
        }
    }
}

/// What a package-writing tool (`@raiopdf/package-writer`, whose package root
/// is the call's `outputDir`) makes beside its package: the lock
/// `.<root>.lock` and staging folders `.<root>.tmp-*`. A killed child never
/// runs the writer's abort, so they stay, and the lock makes a retry fail.
/// They are named for this call's own `outputDir`, and only a session holding
/// the lock makes a staging folder, so what appeared during the call is this
/// call's; what was there before it is left alone.
struct PackageLeftovers {
    parent: PathBuf,
    root: String,
    lock_before: bool,
    stages_before: Vec<std::ffi::OsString>,
}

impl PackageLeftovers {
    fn before(input: &Value) -> Option<Self> {
        let out = Path::new(input.get("outputDir")?.as_str()?);
        let parent = out.parent()?.to_path_buf();
        let root = out.file_name()?.to_str()?.to_string();
        let lock_before = parent.join(format!(".{root}.lock")).exists();
        let stages_before = Self::stages(&parent, &root);
        Some(Self {
            parent,
            root,
            lock_before,
            stages_before,
        })
    }

    fn stages(parent: &Path, root: &str) -> Vec<std::ffi::OsString> {
        let prefix = format!(".{root}.tmp-");
        std::fs::read_dir(parent)
            .map(|entries| {
                entries
                    .flatten()
                    .map(|entry| entry.file_name())
                    .filter(|name| name.to_str().is_some_and(|name| name.starts_with(&prefix)))
                    .collect()
            })
            .unwrap_or_default()
    }

    /// Remove the lock and staging folders this call's child left.
    fn remove(&self) {
        for stage in Self::stages(&self.parent, &self.root) {
            if !self.stages_before.contains(&stage) {
                let _ = std::fs::remove_dir_all(self.parent.join(stage));
            }
        }
        if !self.lock_before {
            let _ = std::fs::remove_dir_all(self.parent.join(format!(".{}.lock", self.root)));
        }
    }
}

/// For `.<name>.<pid>.<uuid>.tmp` with this pid, the output `<name>`.
fn reserved_output(file_name: &str, pid: u32) -> Option<&str> {
    let rest = file_name.strip_prefix('.')?.strip_suffix(".tmp")?;
    let (rest, uuid) = rest.rsplit_once('.')?;
    let (output, owner) = rest.rsplit_once('.')?;
    let uuid_like = uuid.len() == 36
        && uuid
            .bytes()
            .all(|byte| byte.is_ascii_hexdigit() || byte == b'-');
    (uuid_like && owner == pid.to_string() && !output.is_empty() && !output.contains('/'))
        .then_some(output)
}

/// The child prints one JSON line on success; tolerate anything before it.
pub fn parse_stdout(stdout: &[u8]) -> Option<Value> {
    let text = std::str::from_utf8(stdout).ok()?;
    if let Ok(value) = serde_json::from_str::<Value>(text.trim()) {
        return Some(value);
    }
    text.lines()
        .rev()
        .map(str::trim)
        .filter(|line| !line.is_empty())
        .find_map(|line| serde_json::from_str::<Value>(line).ok())
}

fn stderr_error_code(stderr: &[u8]) -> Option<String> {
    let text = std::str::from_utf8(stderr).ok()?;
    text.lines().rev().find_map(|line| {
        serde_json::from_str::<Value>(line.trim())
            .ok()?
            .get("error")?
            .get("code")?
            .as_str()
            .map(str::to_string)
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn stdout_parsing_skips_leading_noise() {
        assert_eq!(
            parse_stdout(b"warning: something\n{\"ok\":true}\n"),
            Some(serde_json::json!({ "ok": true }))
        );
        assert_eq!(parse_stdout(b"not json"), None);
    }

    #[test]
    fn reserved_outputs_are_matched_by_this_childs_pid_only() {
        let uuid = "0190f1e2-7c3a-4b4e-9d1f-2a3b4c5d6e7f";
        assert_eq!(
            reserved_output(&format!(".brief.v2.pdf.4242.{uuid}.tmp"), 4242),
            Some("brief.v2.pdf")
        );
        assert_eq!(
            reserved_output(&format!(".brief.pdf.4243.{uuid}.tmp"), 4242),
            None
        );
        assert_eq!(
            reserved_output(".brief.pdf.4242.not-a-uuid.tmp", 4242),
            None
        );
        assert_eq!(reserved_output("brief.pdf", 4242), None);
        assert_eq!(reserved_output(&format!("..4242.{uuid}.tmp"), 4242), None);
    }

    #[test]
    fn stderr_error_code_is_recovered() {
        let stderr = b"(node:1) Warning\n{\"ok\":false,\"error\":{\"code\":\"PATH_POLICY\",\"message\":\"x\"}}\n";
        assert_eq!(stderr_error_code(stderr).as_deref(), Some("PATH_POLICY"));
    }
}
