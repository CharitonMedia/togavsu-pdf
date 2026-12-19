//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! The Stirling engine, run by engine-sidecar-core's `SidecarManager` exactly
//! as the desktop does (loopback, per-boot token, the core's GLIBC_TUNABLES
//! for the JVM on Linux, idle shutdown). It starts on the first `/engine`
//! request or engine attach, and `/engine/{rest}` is forwarded to the core's
//! authenticated proxy, which serves Stirling's `/api/v1/*` and the `/local/*`
//! endpoints. raio-serverd adds the proxy token itself.

use engine_sidecar_core::{SidecarConfig, SidecarManager, AUTH_HEADER_NAME};
use std::{
    env,
    io::{self, Read, Write},
    net::{Shutdown, TcpStream},
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicU32, AtomicU64, Ordering},
        Arc, Mutex,
    },
    thread,
};

use crate::http::{ApiError, Request};

pub struct Engine {
    payload_dir: PathBuf,
    app_data_dir: PathBuf,
    heap_mb: AtomicU32,
    idle_minutes: AtomicU64,
    slot: Mutex<Slot>,
    /// The engine side of each proxied request in flight, by a number of its own,
    /// so a stopping server can close them (`close_proxied`).
    proxied: Mutex<Vec<(u64, TcpStream)>>,
    next_proxied: AtomicU64,
}

struct Slot {
    manager: Arc<SidecarManager>,
    heap_mb: u32,
}

impl Engine {
    pub fn new(payload_dir: &Path, app_data_dir: &Path, heap_mb: u32, idle_minutes: u64) -> Self {
        let manager = Arc::new(SidecarManager::new(config(
            payload_dir,
            app_data_dir,
            heap_mb,
            idle_minutes,
        )));
        Self {
            payload_dir: payload_dir.to_path_buf(),
            app_data_dir: app_data_dir.to_path_buf(),
            heap_mb: AtomicU32::new(heap_mb),
            idle_minutes: AtomicU64::new(idle_minutes),
            slot: Mutex::new(Slot { manager, heap_mb }),
            proxied: Mutex::new(Vec::new()),
            next_proxied: AtomicU64::new(0),
        }
    }

    /// Close the engine side of every proxied request in flight. A stopping
    /// server calls this before it waits for `/local/ocr` runs: each run's
    /// disconnect watcher then sees its request end and stops OCRmyPDF, as it
    /// does when a caller goes away.
    pub fn close_proxied(&self) {
        let proxied = self
            .proxied
            .lock()
            .unwrap_or_else(|error| error.into_inner());
        for (_, stream) in proxied.iter() {
            let _ = stream.shutdown(Shutdown::Both);
        }
    }

    fn manager(&self) -> Arc<SidecarManager> {
        Arc::clone(&self.slot.lock().expect("engine slot lock").manager)
    }

    pub fn running(&self) -> bool {
        self.manager()
            .reap_and_get_ready_port()
            .ok()
            .flatten()
            .is_some()
    }

    pub fn heap_mb(&self) -> u32 {
        self.heap_mb.load(Ordering::Relaxed)
    }

    pub fn idle_minutes(&self) -> u64 {
        self.idle_minutes.load(Ordering::Relaxed)
    }

    /// The idle window applies at once; the heap at the next engine start.
    pub fn set_limits(&self, heap_mb: Option<u32>, idle_minutes: Option<u64>) {
        if let Some(heap_mb) = heap_mb {
            self.heap_mb.store(heap_mb, Ordering::Relaxed);
        }
        if let Some(minutes) = idle_minutes {
            self.idle_minutes.store(minutes, Ordering::Relaxed);
            self.manager().set_idle_shutdown_minutes(minutes);
        }
    }

    /// Start the engine if it is not running and return the core proxy's port
    /// and token.
    pub fn ensure_started(&self) -> Result<(u16, String), ApiError> {
        let manager = {
            let mut slot = self.slot.lock().expect("engine slot lock");
            let wanted_heap = self.heap_mb();
            let running = slot
                .manager
                .reap_and_get_ready_port()
                .ok()
                .flatten()
                .is_some();
            if !running && slot.heap_mb != wanted_heap {
                // A stopped engine picks up the new heap: replace the manager.
                slot.manager.shutdown();
                slot.manager = Arc::new(SidecarManager::new(config(
                    &self.payload_dir,
                    &self.app_data_dir,
                    wanted_heap,
                    self.idle_minutes(),
                )));
                slot.heap_mb = wanted_heap;
            }
            Arc::clone(&slot.manager)
        };
        let started = manager
            .engine_start()
            .map_err(|message| ApiError::new(503, "ENGINE_START_FAILED", message))?;
        if started.disabled() {
            return Err(ApiError::new(
                503,
                "ENGINE_UNAVAILABLE",
                "The PDF engine is not installed in the payload.",
            ));
        }
        match (started.port(), started.token()) {
            (Some(port), Some(token)) => Ok((port, token.to_string())),
            _ => Err(ApiError::new(
                503,
                "ENGINE_START_FAILED",
                "The PDF engine started without a proxy.",
            )),
        }
    }

    pub fn shutdown(&self) {
        self.manager().shutdown();
    }

    /// Forward one request to the core's auth proxy and stream the answer back.
    pub fn forward(&self, mut client: TcpStream, request: Request, rest: &str) -> io::Result<()> {
        let (port, token) = match self.ensure_started() {
            Ok(started) => started,
            Err(error) => return crate::http::write_error(&mut client, &error),
        };
        let mut upstream = match TcpStream::connect(("127.0.0.1", port)) {
            Ok(stream) => stream,
            Err(error) => {
                return crate::http::write_error(
                    &mut client,
                    &ApiError::new(502, "ENGINE_UNREACHABLE", error.to_string()),
                )
            }
        };
        let query = request
            .target
            .split_once('?')
            .map(|(_, query)| format!("?{query}"))
            .unwrap_or_default();
        let mut head = format!("{} /{rest}{query} HTTP/1.1\r\n", request.method);
        for (name, value) in &request.headers {
            let lower = name.to_ascii_lowercase();
            // Neither the server's token nor a Togavsu context token goes on.
            if lower == "x-raio-serverd-token"
                || lower.starts_with("x-togavsu-")
                || lower == AUTH_HEADER_NAME
                || lower == "connection"
                || lower == "keep-alive"
            {
                continue;
            }
            head.push_str(&format!("{name}: {value}\r\n"));
        }
        head.push_str(&format!(
            "X-RaioPDF-Auth: {token}\r\nConnection: close\r\n\r\n"
        ));
        upstream.write_all(head.as_bytes())?;
        if !request.buffered_body.is_empty() {
            upstream.write_all(&request.buffered_body)?;
        }

        self.relay(client, upstream)
    }

    /// Stream one proxied request, holding its engine side where `close_proxied`
    /// can reach it until the request ends.
    fn relay(&self, client: TcpStream, upstream: TcpStream) -> io::Result<()> {
        let key = self.next_proxied.fetch_add(1, Ordering::Relaxed);
        if let Ok(stream) = upstream.try_clone() {
            self.proxied
                .lock()
                .unwrap_or_else(|error| error.into_inner())
                .push((key, stream));
        }
        let piped = pipe(client, upstream);
        self.proxied
            .lock()
            .unwrap_or_else(|error| error.into_inner())
            .retain(|(entry, _)| *entry != key);
        piped
    }
}

/// Stream between a client and the engine's proxy until the engine ends its
/// answer. Body bytes still on the wire go straight through; the proxy reads
/// exactly what the request head says. When the client goes away, the engine
/// sees its end of the request close, so a handler that watches for that
/// (`/local/ocr`) stops as it does for a direct caller.
fn pipe(mut client: TcpStream, mut upstream: TcpStream) -> io::Result<()> {
    let mut client_reader = client.try_clone()?;
    let mut upstream_writer = upstream.try_clone()?;
    thread::spawn(move || {
        let _ = io::copy(&mut client_reader, &mut upstream_writer);
        let _ = upstream_writer.shutdown(Shutdown::Write);
    });

    let mut buffer = [0_u8; 64 * 1024];
    loop {
        match upstream.read(&mut buffer) {
            Ok(0) => break,
            Ok(read) => {
                if client.write_all(&buffer[..read]).is_err() {
                    break;
                }
            }
            Err(error) if error.kind() == io::ErrorKind::Interrupted => {}
            Err(_) => break,
        }
    }
    let _ = client.flush();
    let _ = client.shutdown(Shutdown::Write);
    let _ = upstream.shutdown(Shutdown::Both);
    Ok(())
}

fn config(
    payload_dir: &Path,
    app_data_dir: &Path,
    heap_mb: u32,
    idle_minutes: u64,
) -> SidecarConfig {
    let mut vars: Vec<(std::ffi::OsString, std::ffi::OsString)> = env::vars_os()
        .filter(|(key, _)| key != "RAIOPDF_ENGINE_PAYLOAD_DIR")
        .collect();
    vars.push((
        "RAIOPDF_ENGINE_PAYLOAD_DIR".into(),
        payload_dir.as_os_str().to_os_string(),
    ));
    SidecarConfig::from_env_vars_with_roots(vars, app_data_dir.to_path_buf(), None, None, None)
        .with_engine_max_heap_mb(heap_mb)
        .with_idle_shutdown_minutes(idle_minutes)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;

    /// A connected pair of sockets: (the side the test holds, the side the proxy holds).
    fn pair() -> (TcpStream, TcpStream) {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind");
        let outer = TcpStream::connect(listener.local_addr().expect("addr")).expect("connect");
        let (inner, _) = listener.accept().expect("accept");
        (outer, inner)
    }

    #[test]
    fn a_caller_that_goes_away_ends_the_engines_side_of_its_request() {
        let (mut caller, client) = pair();
        let (mut engine, upstream) = pair();
        let proxy = thread::spawn(move || pipe(client, upstream));
        caller.write_all(b"request body").expect("send");
        drop(caller);
        // The engine reads the request to its end: the caller's leaving reaches it.
        let mut got = Vec::new();
        engine.read_to_end(&mut got).expect("engine read");
        assert_eq!(got, b"request body");
        drop(engine);
        proxy.join().expect("proxy thread").expect("pipe");
    }

    #[test]
    fn a_stopping_server_closes_the_engine_side_of_proxied_requests() {
        let root = env::temp_dir().join(format!(
            "claude-pdf-engine-close-{}-{}",
            std::process::id(),
            &engine_sidecar_core::generate_auth_token()[..12]
        ));
        let engine = Arc::new(Engine::new(
            &root.join("payload"),
            &root.join("data"),
            512,
            15,
        ));
        let (mut caller, client) = pair();
        let (mut upstream_end, upstream) = pair();
        let relaying = Arc::clone(&engine);
        let proxy = thread::spawn(move || relaying.relay(client, upstream));
        caller.write_all(b"ocr request").expect("send");
        let mut got = [0_u8; 11];
        upstream_end.read_exact(&mut got).expect("engine read");

        // Failure path: while the server runs, the engine side stays open.
        upstream_end
            .set_read_timeout(Some(std::time::Duration::from_millis(300)))
            .expect("timeout");
        let mut byte = [0_u8; 1];
        assert!(
            upstream_end.read(&mut byte).is_err(),
            "the engine side is still open"
        );

        engine.close_proxied();
        upstream_end
            .set_read_timeout(Some(std::time::Duration::from_secs(5)))
            .expect("timeout");
        assert_eq!(
            upstream_end
                .read(&mut byte)
                .expect("engine sees the request end"),
            0
        );
        drop(upstream_end);
        proxy.join().expect("proxy thread").expect("relay");
        assert!(engine.proxied.lock().expect("proxied").is_empty());
        drop(caller);
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn a_caller_that_stays_gets_the_engines_answer() {
        let (mut caller, client) = pair();
        let (mut engine, upstream) = pair();
        let proxy = thread::spawn(move || pipe(client, upstream));
        caller.write_all(b"request body").expect("send");
        let mut got = [0_u8; 12];
        engine.read_exact(&mut got).expect("engine read");
        assert_eq!(&got, b"request body");
        engine.write_all(b"answer").expect("answer");
        drop(engine);
        let mut answer = Vec::new();
        caller.read_to_end(&mut answer).expect("caller read");
        assert_eq!(answer, b"answer");
        proxy.join().expect("proxy thread").expect("pipe");
    }

    #[test]
    fn the_jvm_gets_the_configured_heap_and_the_linux_loader_tunable() {
        let root = env::temp_dir().join(format!(
            "claude-pdf-engine-spec-{}",
            engine_sidecar_core::generate_auth_token()
        ));
        let payload = root.join("payload");
        std::fs::create_dir_all(payload.join("engine")).unwrap();
        std::fs::write(payload.join("engine/stirling.jar"), b"jar").unwrap();
        let configured = config(&payload, &root.join("app"), 768, 15);
        assert!(!configured.disabled());
        let spec = engine_sidecar_core::engine_spawn_spec(&configured, 41234).expect("spec");
        assert!(
            spec.args.iter().any(|arg| arg == "-Xmx768m"),
            "{:?}",
            spec.args
        );
        assert!(
            spec.args.iter().any(|arg| arg == "-Xms128m"),
            "{:?}",
            spec.args
        );
        // A heap below the usual initial size starts at that heap instead: the
        // JVM refuses an initial heap above its maximum.
        let small = config(&payload, &root.join("app"), 64, 15);
        let spec = engine_sidecar_core::engine_spawn_spec(&small, 41234).expect("spec");
        assert!(
            spec.args.iter().any(|arg| arg == "-Xms64m"),
            "{:?}",
            spec.args
        );
        assert!(
            spec.args.iter().any(|arg| arg == "-Xmx64m"),
            "{:?}",
            spec.args
        );
        assert!(spec
            .args
            .iter()
            .any(|arg| arg == "--server.address=127.0.0.1"));
        if cfg!(target_os = "linux") {
            let tunables = spec
                .envs
                .iter()
                .find(|(key, _)| key == "GLIBC_TUNABLES")
                .map(|(_, value)| value.to_string_lossy().to_string())
                .expect("GLIBC_TUNABLES set for the JVM");
            assert!(tunables.contains("glibc.rtld.execstack=2"));
        }
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn engine_is_unavailable_without_a_payload() {
        let root = env::temp_dir().join(format!(
            "claude-pdf-engine-{}",
            engine_sidecar_core::generate_auth_token()
        ));
        let engine = Engine::new(&root.join("payload"), &root.join("app"), 512, 15);
        assert!(!engine.running());
        let error = engine.ensure_started().expect_err("no payload");
        assert_eq!(error.status, 503);
        assert_eq!(error.code, "ENGINE_UNAVAILABLE");
        engine.set_limits(Some(1024), Some(5));
        assert_eq!(engine.heap_mb(), 1024);
        assert_eq!(engine.idle_minutes(), 5);
        engine.shutdown();
        let _ = std::fs::remove_dir_all(root);
    }
}
