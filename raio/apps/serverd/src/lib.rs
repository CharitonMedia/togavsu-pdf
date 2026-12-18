//! Togavsu: raio-serverd, the loopback HTTP server inside the Togavsu PDF
//! module image. The module's Go server starts it and is its only client; the
//! contract is `docs/contracts/serverd.md` in github.com/CharitonMedia/togavsu-pdf.
//!
//! It exposes what RaioPDF's Tauri shell did for its UI, reusing
//! `engine-sidecar-core` (path ops, the Stirling `SidecarManager` and its auth
//! proxy) and `diagnostics-core` as libraries:
//!
//! - `/ops/{op}`: the shell's path ops, on files inside the work folder;
//! - `/tools/{tool}`: every RaioPDF MCP tool through the Node one-shot lane;
//! - `/engine/{rest}`: the engine's auth proxy (Stirling and `/local/*`);
//! - `/templates` and the `render_template` op: formbook court templates.
//!
//! RaioPDF is Copyright (c) 2026 Macrify LLC, GPL-3.0-only.

pub mod engine;
pub mod http;
pub mod jail;
pub mod jobs;
pub mod node_lane;
pub mod ops;
pub mod server;
pub mod templates;
pub mod tools;

use serde_json::Value;
use std::{
    path::PathBuf,
    sync::{
        atomic::{AtomicU16, AtomicU64, Ordering},
        Arc, OnceLock,
    },
};

pub const DEFAULT_ENGINE_MAX_HEAP_MB: u32 = 2048;
pub const DEFAULT_ENGINE_IDLE_MINUTES: u64 = 15;
pub const DEFAULT_NODE_LANE_MAX_MB: u64 = 400;
pub const TOKEN_HEADER: &str = "x-raio-serverd-token";
pub const LANE_TOKEN_HEADER: &str = "x-raio-serverd-lane-token";

/// Startup settings (from the environment in `main.rs`, built directly in tests).
#[derive(Clone, Debug)]
pub struct Settings {
    pub token: String,
    pub work_root: PathBuf,
    pub payload_dir: PathBuf,
    /// Engine state and logs; defaults to `<work_root>/engine`.
    pub app_data_dir: Option<PathBuf>,
    pub engine_max_heap_mb: u32,
    pub engine_idle_minutes: u64,
    pub node_lane_max_mb: u64,
    /// The binary Node children run as their engine host (this server in
    /// attach mode). `None` leaves apps/mcp's own lookup in place.
    pub engine_host_bin: Option<PathBuf>,
}

impl Settings {
    /// Read the contract's environment variables.
    pub fn from_env() -> Result<Self, String> {
        let token = std::env::var("RAIO_SERVERD_TOKEN")
            .map_err(|_| "RAIO_SERVERD_TOKEN is required".to_string())?;
        if token.len() != 64 || !token.bytes().all(|byte| byte.is_ascii_hexdigit()) {
            return Err("RAIO_SERVERD_TOKEN must be 64 hex characters".to_string());
        }
        let work_root = std::env::var_os("RAIO_SERVERD_WORK_ROOT")
            .map(PathBuf::from)
            .ok_or_else(|| "RAIO_SERVERD_WORK_ROOT is required".to_string())?;
        let payload_dir = std::env::var_os("RAIO_SERVERD_PAYLOAD_DIR")
            .map(PathBuf::from)
            .ok_or_else(|| "RAIO_SERVERD_PAYLOAD_DIR is required".to_string())?;
        let number = |key: &str, default: u64| -> Result<u64, String> {
            match std::env::var(key) {
                Ok(value) if !value.trim().is_empty() => value
                    .trim()
                    .parse::<u64>()
                    .map_err(|_| format!("{key} must be a whole number")),
                _ => Ok(default),
            }
        };
        let heap = number("RAIO_ENGINE_MAX_HEAP_MB", DEFAULT_ENGINE_MAX_HEAP_MB.into())?;
        Ok(Self {
            token,
            work_root,
            payload_dir,
            app_data_dir: std::env::var_os("RAIOPDF_APP_DATA_DIR").map(PathBuf::from),
            engine_max_heap_mb: u32::try_from(heap)
                .ok()
                .filter(|heap| *heap > 0)
                .ok_or_else(|| "RAIO_ENGINE_MAX_HEAP_MB is out of range".to_string())?,
            engine_idle_minutes: number("RAIO_ENGINE_IDLE_MINUTES", DEFAULT_ENGINE_IDLE_MINUTES)?,
            node_lane_max_mb: number("RAIO_NODE_LANE_MAX_MB", DEFAULT_NODE_LANE_MAX_MB)?,
            engine_host_bin: std::env::current_exe().ok(),
        })
    }
}

pub struct AppState {
    pub token: String,
    pub lane_token: String,
    pub jail: jail::Jail,
    pub payload_dir: PathBuf,
    pub app_data_dir: PathBuf,
    pub engine_host_bin: Option<PathBuf>,
    pub jobs: Arc<jobs::Jobs>,
    pub engine: engine::Engine,
    node_lane_max_mb: AtomicU64,
    port: AtomicU16,
    versions: OnceLock<Value>,
}

impl AppState {
    pub fn new(settings: Settings) -> Result<Self, String> {
        let jail = jail::Jail::new(&settings.work_root)?;
        let app_data_dir = settings
            .app_data_dir
            .clone()
            .unwrap_or_else(|| jail.root().join("engine"));
        std::fs::create_dir_all(&app_data_dir)
            .map_err(|error| format!("engine data folder could not be created: {error}"))?;
        let engine = engine::Engine::new(
            &settings.payload_dir,
            &app_data_dir,
            settings.engine_max_heap_mb,
            settings.engine_idle_minutes,
        );
        Ok(Self {
            token: settings.token,
            lane_token: engine_sidecar_core::generate_auth_token(),
            jail,
            payload_dir: settings.payload_dir,
            app_data_dir,
            engine_host_bin: settings.engine_host_bin,
            jobs: Arc::new(jobs::Jobs::default()),
            engine,
            node_lane_max_mb: AtomicU64::new(settings.node_lane_max_mb),
            port: AtomicU16::new(0),
            versions: OnceLock::new(),
        })
    }

    pub fn node_lane_max_bytes(&self) -> u64 {
        self.node_lane_max_mb
            .load(Ordering::Relaxed)
            .saturating_mul(1024 * 1024)
    }

    pub fn node_lane_max_mb(&self) -> u64 {
        self.node_lane_max_mb.load(Ordering::Relaxed)
    }

    pub fn set_node_lane_max_mb(&self, megabytes: u64) {
        self.node_lane_max_mb.store(megabytes, Ordering::Relaxed);
    }

    pub fn port(&self) -> u16 {
        self.port.load(Ordering::Relaxed)
    }

    pub fn set_port(&self, port: u16) {
        self.port.store(port, Ordering::Relaxed);
    }

    pub fn versions(&self) -> &Value {
        self.versions
            .get_or_init(|| tools::versions(&self.payload_dir))
    }

    pub fn lane_env(&self) -> node_lane::LaneEnv {
        node_lane::LaneEnv {
            payload_dir: self.payload_dir.clone(),
            app_data_dir: self.app_data_dir.clone(),
            engine_host_bin: self.engine_host_bin.clone(),
            attach_url: format!("http://127.0.0.1:{}", self.port()),
            lane_token: self.lane_token.clone(),
            max_input_bytes: self.node_lane_max_bytes(),
        }
    }
}

/// Write one scrubbed log line to stderr.
pub fn log(message: &str) {
    eprintln!(
        "raio-serverd: {}",
        diagnostics_core::scrub_diagnostic_text(message).trim_end()
    );
}
