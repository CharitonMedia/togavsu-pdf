//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! Shared helpers for raio-serverd's integration tests: an in-process server
//! on a temporary work folder, a raw HTTP client, and synthetic PDFs.
#![allow(dead_code)]

use raio_serverd::{server, AppState, Settings};
use serde_json::Value;
use std::{
    fs,
    io::{Read, Write},
    net::TcpStream,
    path::{Path, PathBuf},
    sync::Arc,
};

pub const TOKEN: &str = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";

pub struct TestServer {
    pub state: Arc<AppState>,
    pub port: u16,
    pub root: PathBuf,
    pub scratch: PathBuf,
}

impl Drop for TestServer {
    fn drop(&mut self) {
        self.state.engine.shutdown();
        let _ = fs::remove_dir_all(&self.scratch);
    }
}

pub fn unique(name: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!(
        "claude-pdf-serverd-{name}-{}",
        &engine_sidecar_core::generate_auth_token()[..12]
    ));
    fs::create_dir_all(&dir).expect("scratch dir");
    fs::canonicalize(dir).expect("canonical scratch dir")
}

/// Start a server whose payload is `payload` (or an empty folder).
pub fn start(name: &str, payload: Option<&Path>) -> TestServer {
    let scratch = unique(name);
    let root = scratch.join("work");
    fs::create_dir_all(root.join("docs")).unwrap();
    let payload_dir = match payload {
        Some(path) => path.to_path_buf(),
        None => {
            let empty = scratch.join("payload");
            fs::create_dir_all(&empty).unwrap();
            empty
        }
    };
    let state = Arc::new(
        AppState::new(Settings {
            token: TOKEN.to_string(),
            work_root: root.clone(),
            payload_dir,
            app_data_dir: Some(scratch.join("engine")),
            engine_max_heap_mb: 512,
            engine_idle_minutes: 15,
            node_lane_max_mb: 400,
            engine_host_bin: Some(PathBuf::from(env!("CARGO_BIN_EXE_raio-serverd"))),
        })
        .expect("state"),
    );
    let port = server::start(Arc::clone(&state)).expect("start");
    TestServer {
        state,
        port,
        root,
        scratch,
    }
}

pub struct Response {
    pub status: u16,
    pub head: String,
    pub body: String,
}

impl Response {
    pub fn json(&self) -> Value {
        serde_json::from_str(&self.body).unwrap_or_else(|_| panic!("not JSON: {}", self.body))
    }

    /// The NDJSON lines of a call.
    pub fn lines(&self) -> Vec<Value> {
        self.body
            .lines()
            .map(|line| serde_json::from_str(line).unwrap_or_else(|_| panic!("bad line: {line}")))
            .collect()
    }

    /// The single terminal line (`result` or `error`) of a call.
    pub fn outcome(&self) -> Value {
        let lines = self.lines();
        let terminal: Vec<&Value> = lines
            .iter()
            .filter(|line| line.get("result").is_some() || line.get("error").is_some())
            .collect();
        assert_eq!(
            terminal.len(),
            1,
            "exactly one terminal line: {}",
            self.body
        );
        assert!(
            lines.last().unwrap().get("progress").is_none(),
            "terminal line is last: {}",
            self.body
        );
        terminal[0].clone()
    }
}

pub fn request(
    port: u16,
    method: &str,
    path: &str,
    token: Option<&str>,
    body: Option<&Value>,
) -> Response {
    let mut stream = TcpStream::connect(("127.0.0.1", port)).expect("connect");
    let payload = body
        .map(|body| serde_json::to_vec(body).unwrap())
        .unwrap_or_default();
    let mut head = format!("{method} {path} HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n");
    if let Some(token) = token {
        head.push_str(&format!("X-Raio-Serverd-Token: {token}\r\n"));
    }
    if body.is_some() {
        head.push_str(&format!(
            "Content-Type: application/json\r\nContent-Length: {}\r\n",
            payload.len()
        ));
    }
    head.push_str("\r\n");
    stream.write_all(head.as_bytes()).unwrap();
    stream.write_all(&payload).unwrap();
    let mut raw = Vec::new();
    stream.read_to_end(&mut raw).unwrap();
    let text = String::from_utf8_lossy(&raw).to_string();
    let (head, body) = text.split_once("\r\n\r\n").expect("response head");
    let status = head
        .split_whitespace()
        .nth(1)
        .and_then(|code| code.parse().ok())
        .expect("status");
    Response {
        status,
        head: head.to_string(),
        body: body.to_string(),
    }
}

pub fn get(port: u16, path: &str) -> Response {
    request(port, "GET", path, Some(TOKEN), None)
}

pub fn post(port: u16, path: &str, body: &Value) -> Response {
    request(port, "POST", path, Some(TOKEN), Some(body))
}

/// A small, valid PDF with `pages` pages of text, built with a correct xref.
pub fn make_pdf(path: &Path, pages: usize) {
    let mut objects: Vec<String> = Vec::new();
    let page_ids: Vec<usize> = (0..pages).map(|index| 4 + index * 2).collect();
    objects.push("<< /Type /Catalog /Pages 2 0 R >>".to_string());
    objects.push(format!(
        "<< /Type /Pages /Kids [{}] /Count {pages} >>",
        page_ids
            .iter()
            .map(|id| format!("{id} 0 R"))
            .collect::<Vec<_>>()
            .join(" ")
    ));
    objects.push("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>".to_string());
    for (index, page_id) in page_ids.iter().enumerate() {
        objects.push(format!(
            "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents {} 0 R >>",
            page_id + 1
        ));
        let text = format!(
            "BT /F1 18 Tf 72 700 Td (Sample v. Placeholder page {}) Tj ET",
            index + 1
        );
        objects.push(format!(
            "<< /Length {} >>\nstream\n{text}\nendstream",
            text.len() + 1
        ));
    }
    let mut out = b"%PDF-1.4\n".to_vec();
    let mut offsets = Vec::new();
    for (index, object) in objects.iter().enumerate() {
        offsets.push(out.len());
        out.extend_from_slice(format!("{} 0 obj\n{object}\nendobj\n", index + 1).as_bytes());
    }
    let xref = out.len();
    out.extend_from_slice(
        format!("xref\n0 {}\n0000000000 65535 f \n", objects.len() + 1).as_bytes(),
    );
    for offset in offsets {
        out.extend_from_slice(format!("{offset:010} 00000 n \n").as_bytes());
    }
    out.extend_from_slice(
        format!(
            "trailer\n<< /Size {} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n",
            objects.len() + 1
        )
        .as_bytes(),
    );
    fs::write(path, out).expect("write pdf");
}

/// Whether a program is on PATH; prints why a test is skipped when it is not.
/// A test whose prerequisite (a program, a payload, a package cache) is missing
/// says so and passes, which proves nothing. With RAIO_SERVERD_TEST_STRICT=1 (a
/// CI job that provides every prerequisite), a missing one fails the test.
pub fn skipped(message: &str) {
    skipped_when(
        std::env::var_os("RAIO_SERVERD_TEST_STRICT").is_some_and(|value| value == "1"),
        message,
    );
}

pub fn skipped_when(strict: bool, message: &str) {
    if strict {
        panic!("{message} (RAIO_SERVERD_TEST_STRICT=1: a missing prerequisite fails)");
    }
    eprintln!("SKIPPED {message}");
}

pub fn have(program: &str, test: &str) -> bool {
    let found = raio_serverd::tools::which(program).is_some();
    if !found {
        skipped(&format!("{test}: `{program}` is not on PATH"));
    }
    found
}

pub fn path_str(path: &Path) -> String {
    path.to_str().unwrap().to_string()
}

/// A payload whose "Node runtime" is a shell script: it records each run in
/// `<payload>/ran.log`, reads the request, then behaves as `behavior` says.
#[cfg(unix)]
pub fn fake_node_payload(scratch: &Path, behavior: &str) -> PathBuf {
    use std::os::unix::fs::PermissionsExt;
    let payload = scratch.join("fake-payload");
    let bin = payload.join("mcp/node/bin");
    fs::create_dir_all(&bin).unwrap();
    fs::create_dir_all(payload.join("mcp/app")).unwrap();
    fs::write(payload.join("mcp/app/index.mjs"), "// fake\n").unwrap();
    let script = format!(
        "#!/bin/sh\nhere=$(cd \"$(dirname \"$0\")/../../..\" && pwd)\necho \"$3\" >> \"$here/ran.log\"\ncat > \"$here/last-request.json\"\n{behavior}\n"
    );
    let node = bin.join("node");
    fs::write(&node, script).unwrap();
    fs::set_permissions(&node, fs::Permissions::from_mode(0o755)).unwrap();
    payload
}
