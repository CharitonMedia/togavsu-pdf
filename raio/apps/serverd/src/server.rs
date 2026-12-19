//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! Routing, token checks and the NDJSON call driver.

use serde_json::{json, Value};
use std::{
    io,
    net::{TcpListener, TcpStream},
    sync::{atomic::Ordering, mpsc, Arc},
    thread,
};

use crate::{
    http::{self, ApiError, Request},
    jobs, node_lane, ops, templates, AppState, LANE_TOKEN_HEADER, TOKEN_HEADER,
};

/// Bind 127.0.0.1 on a free port and serve on background threads.
pub fn start(state: Arc<AppState>) -> io::Result<u16> {
    let listener = TcpListener::bind(("127.0.0.1", 0))?;
    let port = listener.local_addr()?.port();
    state.set_port(port);
    thread::spawn(move || {
        for stream in listener.incoming() {
            let Ok(stream) = stream else { continue };
            let state = Arc::clone(&state);
            thread::spawn(move || {
                let _ = handle(&state, stream);
            });
        }
    });
    Ok(port)
}

fn token_ok(request: &Request, header: &str, expected: &str) -> bool {
    request.header(header).is_some_and(|value| {
        engine_sidecar_core::constant_time_eq(value.as_bytes(), expected.as_bytes())
    })
}

fn unauthorized() -> ApiError {
    ApiError::new(401, "UNAUTHORIZED", "Missing or wrong raio-serverd token.")
}

fn handle(state: &Arc<AppState>, mut stream: TcpStream) -> io::Result<()> {
    let mut request = match Request::read(&mut stream) {
        Ok(request) => request,
        Err(_) => {
            return http::write_error(&mut stream, &ApiError::bad_request("Malformed request."))
        }
    };

    // Node one-shot children attach to the running engine with the lane token.
    if request.path == "/internal/engine-attach" {
        if request.method != "POST" || !token_ok(&request, LANE_TOKEN_HEADER, &state.lane_token) {
            return refuse(&mut request, &mut stream, &unauthorized());
        }
        return match state.engine.ensure_started() {
            Ok((port, token)) => {
                http::write_json(&mut stream, 200, &json!({ "port": port, "token": token }))
            }
            Err(error) => http::write_error(&mut stream, &error),
        };
    }

    if !token_ok(&request, TOKEN_HEADER, &state.token) {
        return refuse(&mut request, &mut stream, &unauthorized());
    }

    let path = request.path.clone();
    let method = request.method.clone();
    let segments: Vec<&str> = path.trim_start_matches('/').splitn(2, '/').collect();
    match (method.as_str(), segments.as_slice()) {
        ("GET", ["health"]) => {
            let _ = request.read_body(&mut stream);
            let body = json!({
                "ok": true,
                "engine": { "running": state.engine.running() },
                "tools": state.versions(),
            });
            http::write_json(&mut stream, 200, &body)
        }
        ("POST", ["config"]) => {
            let body = match request.json_body(&mut stream) {
                Ok(body) => body,
                Err(error) => return http::write_error(&mut stream, &error),
            };
            match apply_config(state, &body) {
                Ok(()) => http::write_json(&mut stream, 200, &json!({ "ok": true })),
                Err(error) => http::write_error(&mut stream, &error),
            }
        }
        ("GET", ["templates"]) => http::write_json(&mut stream, 200, &templates::list_for(state)),
        ("POST", ["cancel", job_id]) => {
            let _ = request.read_body(&mut stream);
            state.jobs.cancel(job_id);
            http::write_json(&mut stream, 200, &json!({ "ok": true }))
        }
        ("POST", ["ops", op]) => {
            let op = op.to_string();
            call(state, stream, request, CallKind::Op(op))
        }
        ("POST", ["tools", tool]) => {
            let tool = tool.to_string();
            call(state, stream, request, CallKind::Tool(tool))
        }
        (_, ["engine", rest]) if !rest.is_empty() => {
            let rest = rest.to_string();
            state.engine.forward(stream, request, &rest)
        }
        _ => refuse(
            &mut request,
            &mut stream,
            &ApiError::new(404, "NOT_FOUND", format!("No route for {method} {path}")),
        ),
    }
}

/// Answer an error before the body was read. The body is read and dropped
/// first (it has no effect): closing a socket with unread bytes makes the
/// kernel send a reset, which can destroy the answer before the client reads it.
fn refuse(request: &mut Request, stream: &mut TcpStream, error: &ApiError) -> io::Result<()> {
    let _ = request.read_body(stream);
    http::write_error(stream, error)
}

fn apply_config(state: &AppState, body: &Value) -> Result<(), ApiError> {
    let Some(map) = body.as_object() else {
        return Err(ApiError::bad_request("Config must be a JSON object."));
    };
    let read = |key: &str| -> Result<Option<u64>, ApiError> {
        match map.get(key) {
            None | Some(Value::Null) => Ok(None),
            Some(value) => value
                .as_u64()
                .map(Some)
                .ok_or_else(|| ApiError::bad_request(format!("{key} must be a whole number."))),
        }
    };
    let heap = read("engine_max_heap_mb")?;
    let idle = read("engine_idle_minutes")?;
    let node = read("node_lane_max_mb")?;
    let heap = match heap {
        Some(heap) => Some(
            u32::try_from(heap)
                .ok()
                .filter(|heap| *heap > 0)
                .ok_or_else(|| ApiError::bad_request("engine_max_heap_mb is out of range."))?,
        ),
        None => None,
    };
    if node == Some(0) {
        return Err(ApiError::bad_request(
            "node_lane_max_mb must be above zero.",
        ));
    }
    state.engine.set_limits(heap, idle);
    if let Some(node) = node {
        state.set_node_lane_max_mb(node);
    }
    Ok(())
}

enum CallKind {
    Op(String),
    Tool(String),
}

/// Validate, then stream: errors before the call starts are plain JSON 4xx;
/// after that the answer is NDJSON progress lines and one result or error.
fn call(
    state: &Arc<AppState>,
    mut stream: TcpStream,
    mut request: Request,
    kind: CallKind,
) -> io::Result<()> {
    let body = match request.json_body(&mut stream) {
        Ok(body) => body,
        Err(error) => return http::write_error(&mut stream, &error),
    };
    let job_id = body
        .get("job_id")
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_string();
    if !jobs::valid_job_id(&job_id) {
        return http::write_error(
            &mut stream,
            &ApiError::bad_request("job_id is required (letters, digits, - and _)."),
        );
    }
    let args = body.get("args").cloned().unwrap_or_else(|| json!({}));
    let (label, prepared) = match &kind {
        CallKind::Op(op) => (format!("op {op}"), ops::prepare(op, args, state)),
        CallKind::Tool(tool) => (format!("tool {tool}"), prepare_tool(tool, args, state)),
    };
    let prepared = match prepared {
        Ok(prepared) => prepared,
        Err(error) => {
            crate::log(&format!("{label} job {job_id}: refused {}", error.code));
            return http::write_error(&mut stream, &error);
        }
    };
    let Some(guard) = state.jobs.register(&job_id) else {
        return http::write_error(
            &mut stream,
            &ApiError::new(
                409,
                "INVALID_INPUT",
                "A call with this job_id is already running.",
            ),
        );
    };

    http::write_ndjson_head(&mut stream)?;
    let (events, receiver) = mpsc::channel::<Value>();
    let (done_tx, done_rx) = mpsc::channel::<ops::CallResult>();
    let env = ops::OpEnv {
        state: Arc::clone(state),
        job_id: job_id.clone(),
        cancel: Arc::clone(&guard.flag),
        events,
    };
    let worker = thread::spawn(move || {
        let result = prepared(&env);
        let _ = done_tx.send(result);
    });

    // Forward progress until the worker finishes. A client that goes away
    // cancels the call: noticed when a progress write fails, and by checking
    // the connection on every turn, so calls with no progress (the Node lane,
    // most path ops) are cancelled too.
    let mut client_gone = false;
    let result = loop {
        match done_rx.recv_timeout(std::time::Duration::from_millis(50)) {
            Ok(result) => break result,
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(mpsc::RecvTimeoutError::Disconnected) => {
                break Err(ops::CallError::new(
                    "OP_FAILED",
                    "The call stopped unexpectedly.",
                ))
            }
        }
        while let Ok(progress) = receiver.try_recv() {
            if !client_gone
                && http::write_ndjson_line(&mut stream, &json!({ "progress": progress })).is_err()
            {
                client_gone = true;
                guard.flag.store(true, Ordering::Relaxed);
            }
        }
        if !client_gone && http::client_closed(&stream) {
            client_gone = true;
            guard.flag.store(true, Ordering::Relaxed);
        }
    };
    let _ = worker.join();
    while let Ok(progress) = receiver.try_recv() {
        if !client_gone {
            let _ = http::write_ndjson_line(&mut stream, &json!({ "progress": progress }));
        }
    }
    let line = match result {
        Ok(result) => {
            crate::log(&format!("{label} job {job_id}: ok"));
            json!({ "result": result })
        }
        Err(error) => {
            crate::log(&format!(
                "{label} job {job_id}: {} {}",
                error.code, error.message
            ));
            json!({ "error": { "code": error.code, "message": error.message } })
        }
    };
    if !client_gone {
        let _ = http::write_ndjson_line(&mut stream, &line);
    }
    // The job leaves the registry only now, so a server that is stopping
    // waits for the answer too (Jobs::close_and_wait).
    drop(guard);
    Ok(())
}

/// `/tools/{tool}`: any MCP tool, plus the one-shot-only build_binder and
/// apply_edits, run through the Node lane. Every path field must be inside
/// the work folder; apps/mcp then applies its own path policy.
fn prepare_tool(tool: &str, args: Value, state: &AppState) -> Result<ops::Prepared, ApiError> {
    if !MCP_TOOLS.contains(&tool) {
        return Err(ApiError::new(
            404,
            "UNKNOWN_TOOL",
            format!("Unknown tool: {tool}"),
        ));
    }
    if !args.is_object() {
        return Err(ApiError::bad_request("args must be a JSON object."));
    }
    state.jail.check_value_paths(&args)?;
    let tool = tool.to_string();
    Ok(Box::new(move |env: &ops::OpEnv| {
        let mut args = args;
        // build_binder and apply_edits check sizes only against the request's
        // maxInputBytes (RAIOPDF_MCP_MAX_INPUT_BYTES doesn't reach them), so
        // the server's node_lane_max_mb caps it.
        if matches!(tool.as_str(), "build_binder" | "apply_edits") {
            let limit = env.state.node_lane_max_bytes();
            let asked = args.get("maxInputBytes").and_then(Value::as_u64);
            args["maxInputBytes"] = json!(asked.map_or(limit, |asked| asked.min(limit)));
        }
        let stdout = node_lane::run(
            &env.state.lane_env(),
            node_lane::OneShot {
                tool: &tool,
                input: &args,
                node_options: None,
                timeout: None,
                cancel: Arc::clone(&env.cancel),
            },
        )
        .map_err(|error| match error {
            node_lane::LaneError::Missing(message) => {
                ops::CallError::new("TOOLCHAIN_MISSING", message)
            }
            node_lane::LaneError::Cancelled => ops::CallError::cancelled(),
            node_lane::LaneError::TimedOut => {
                ops::CallError::new("OP_FAILED", "The tool was stopped.")
            }
            node_lane::LaneError::Failed { code, message } => ops::CallError::new(code, message),
            node_lane::LaneError::Spawn(message) => ops::CallError::new("OP_FAILED", message),
            node_lane::LaneError::BadOutput => {
                ops::CallError::new("OP_FAILED", format!("{tool} returned no result."))
            }
        })?;
        if stdout.get("ok") == Some(&Value::Bool(false)) {
            let error = stdout.get("error").cloned().unwrap_or(Value::Null);
            let code = error
                .get("code")
                .and_then(Value::as_str)
                .unwrap_or("OP_FAILED")
                .to_string();
            let message = error
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or("The tool failed.")
                .to_string();
            let message = match error.get("action").and_then(Value::as_str) {
                Some(action) => format!("{message} {action}"),
                None => message,
            };
            return Err(ops::CallError::new(code, message));
        }
        Ok(stdout)
    }))
}

/// The 28 RaioPDF MCP tools plus the one-shot-only build_binder and apply_edits.
pub const MCP_TOOLS: &[&str] = &[
    "raiopdf_health",
    "raiopdf_diagnostics",
    "pdf_page_count",
    "ocr_pdf",
    "merge_pdfs",
    "rotate_pages",
    "compress_pdf",
    "remove_encryption",
    "sanitize_pdf",
    "scrub_metadata",
    "build_exhibit_binder",
    "build_cover_page",
    "detect_authorities",
    "bates_stamp",
    "bates_stamp_folder",
    "build_production_set",
    "batch_cleanup",
    "page_numbers",
    "split_pdf",
    "extract_pages",
    "redact_terms",
    "locate_text",
    "highlight_text",
    "underline_text",
    "strikethrough_text",
    "add_comment",
    "prepare_for_filing",
    "build_filing_packet",
    "build_binder",
    "apply_edits",
];
