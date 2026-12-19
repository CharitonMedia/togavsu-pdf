//! Togavsu: raio-serverd entry point.
//!
//! Three ways to start:
//! - the server (the Go server sets `RAIO_SERVERD_*`; see docs/contracts/serverd.md);
//! - `--diagnostics [--reference <id>]`: print RaioPDF's scrubbed diagnostics
//!   payload, as `raiopdf-engine-host --diagnostics` does (apps/mcp's
//!   `raiopdf_diagnostics` tool calls its engine host this way);
//! - engine-host attach mode (`RAIO_SERVERD_ATTACH_URL` set): what a Node
//!   one-shot child starts as its engine host. It asks the server for the
//!   running engine's proxy port and token, prints the engine host's ready
//!   line, and exits when its stdin closes, so MCP tools share the server's
//!   engine instead of starting another JVM.

use raio_serverd::{node_lane, server, AppState, Settings, LANE_TOKEN_HEADER};
use std::{
    io::{self, BufRead, BufReader, Read, Write},
    net::TcpStream,
    path::PathBuf,
    process::ExitCode,
    sync::Arc,
};

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let result = if args.iter().any(|arg| arg == "--diagnostics") {
        print_diagnostics(&args)
    } else if std::env::var_os(node_lane::ATTACH_URL_ENV).is_some() {
        attach()
    } else {
        serve()
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            let line = serde_json::json!({ "error": error });
            eprintln!("{line}");
            ExitCode::FAILURE
        }
    }
}

fn serve() -> Result<(), String> {
    let settings = Settings::from_env()?;
    // The core's `/local/*` handlers find the payload through this variable,
    // and no child may inherit the server's token.
    std::env::set_var("RAIOPDF_ENGINE_PAYLOAD_DIR", &settings.payload_dir);
    std::env::remove_var("RAIO_SERVERD_TOKEN");
    // The `/local/*` handlers don't search PATH; give them the system tools
    // the server's own ops use.
    raio_serverd::tools::export_for_shared_engine(&settings.payload_dir);
    let state = Arc::new(AppState::new(settings)?);
    let port = server::start(Arc::clone(&state)).map_err(|error| error.to_string())?;
    raio_serverd::log(&format!("listening on 127.0.0.1:{port}"));
    let ready = serde_json::json!({ "port": port });
    let mut stdout = io::stdout();
    writeln!(stdout, "{ready}").map_err(|error| error.to_string())?;
    stdout.flush().map_err(|error| error.to_string())?;

    wait_for_stdin_close();
    raio_serverd::log("stdin closed; stopping");
    // Refuse new calls, cancel the running ones and wait until each has ended:
    // its Node child stopped, its staging removed and its answer written.
    // Returning sooner would end the process with workers mid-call.
    state.jobs.close_and_wait();
    // A Node child's OCR runs in the shared engine's /local/ocr; with the child
    // gone it is cancelled, and this waits until it has stopped.
    // A proxied /engine/local/ocr request belongs to no job, so the close above
    // can't cancel it; closing its engine side does.
    state.engine.close_proxied();
    engine_sidecar_core::wait_for_local_ocr();
    state.engine.shutdown();
    Ok(())
}

fn wait_for_stdin_close() {
    let mut stdin = io::stdin().lock();
    let mut buffer = [0_u8; 1024];
    loop {
        match stdin.read(&mut buffer) {
            Ok(0) => return,
            Ok(_) => {}
            Err(error) if error.kind() == io::ErrorKind::Interrupted => {}
            Err(_) => return,
        }
    }
}

fn attach() -> Result<(), String> {
    let url = std::env::var(node_lane::ATTACH_URL_ENV).unwrap_or_default();
    let token = std::env::var(node_lane::LANE_TOKEN_ENV)
        .map_err(|_| "engine attach token is missing".to_string())?;
    let authority = url
        .strip_prefix("http://")
        .ok_or_else(|| "engine attach URL must be http://127.0.0.1:<port>".to_string())?;
    if !authority.starts_with("127.0.0.1:") {
        return Err("engine attach URL must be loopback".to_string());
    }
    let mut stream = TcpStream::connect(authority).map_err(|error| error.to_string())?;
    write!(
        stream,
        "POST /internal/engine-attach HTTP/1.1\r\nHost: {authority}\r\n{LANE_TOKEN_HEADER}: {token}\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    )
    .map_err(|error| error.to_string())?;
    let mut response = String::new();
    stream
        .read_to_string(&mut response)
        .map_err(|error| error.to_string())?;
    let (head, body) = response
        .split_once("\r\n\r\n")
        .ok_or_else(|| "engine attach answered without a body".to_string())?;
    if !head.starts_with("HTTP/1.1 200") {
        return Err(format!("engine attach failed: {}", body.trim()));
    }
    let ready: serde_json::Value =
        serde_json::from_str(body.trim()).map_err(|error| error.to_string())?;
    let line = serde_json::json!({ "port": ready["port"], "token": ready["token"] });
    let mut stdout = io::stdout();
    writeln!(stdout, "{line}").map_err(|error| error.to_string())?;
    stdout.flush().map_err(|error| error.to_string())?;
    // The engine belongs to the server; the Node child ends this process by
    // closing stdin, as it does with raiopdf-engine-host.
    let _ = BufReader::new(io::stdin().lock()).lines().count();
    Ok(())
}

/// Takes no path argument, like raiopdf-engine-host: only the server's own
/// engine data folder is read, and every log tail is scrubbed.
fn print_diagnostics(args: &[String]) -> Result<(), String> {
    let reference = args
        .iter()
        .position(|arg| arg == "--reference")
        .and_then(|index| args.get(index + 1))
        .map(|value| value.split_whitespace().collect::<Vec<_>>().join(" "));
    let app_data_dir = std::env::var_os("RAIOPDF_APP_DATA_DIR")
        .map(PathBuf::from)
        .ok_or_else(|| "RAIOPDF_APP_DATA_DIR is not set".to_string())?;
    let payload = diagnostics_core::collect_diagnostics_payload(
        &app_data_dir,
        env!("CARGO_PKG_VERSION"),
        reference,
        &[
            diagnostics_core::APP_LOG_FILE_NAME,
            engine_sidecar_core::ENGINE_LOG_FILE_NAME,
        ],
    );
    let line = serde_json::to_string(&payload).map_err(|error| error.to_string())?;
    println!("{line}");
    io::stdout().flush().map_err(|error| error.to_string())
}
