//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! The raio-serverd binary as the Go server runs it: environment in, one JSON
//! ready line out, and exit when stdin closes.

mod common;

use common::*;
use std::{
    io::{BufRead, BufReader},
    process::{Command, Stdio},
    time::{Duration, Instant},
};

#[test]
fn prints_the_port_serves_and_exits_when_stdin_closes() {
    let scratch = unique("binary");
    let work = scratch.join("work");
    let payload = scratch.join("payload");
    std::fs::create_dir_all(&work).unwrap();
    std::fs::create_dir_all(&payload).unwrap();
    let mut child = Command::new(env!("CARGO_BIN_EXE_raio-serverd"))
        .env("RAIO_SERVERD_TOKEN", TOKEN)
        .env("RAIO_SERVERD_WORK_ROOT", &work)
        .env("RAIO_SERVERD_PAYLOAD_DIR", &payload)
        .env("RAIO_ENGINE_MAX_HEAP_MB", "1024")
        .env("RAIO_ENGINE_IDLE_MINUTES", "3")
        .env("RAIO_NODE_LANE_MAX_MB", "50")
        .env_remove("RAIO_SERVERD_ATTACH_URL")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .expect("spawn");
    let mut stdout = BufReader::new(child.stdout.take().unwrap());
    let mut line = String::new();
    stdout.read_line(&mut line).unwrap();
    let ready: serde_json::Value = serde_json::from_str(&line).expect("ready line is JSON");
    let port = ready["port"].as_u64().expect("port") as u16;
    assert_eq!(ready.as_object().unwrap().len(), 1, "only the port: {line}");

    let health = get(port, "/health");
    assert_eq!(health.status, 200);
    assert_eq!(request(port, "GET", "/health", None, None).status, 401);
    let status = post(
        port,
        "/ops/status",
        &serde_json::json!({ "job_id": "b1", "args": {} }),
    );
    assert_eq!(
        status.outcome()["result"]["resources"]["nodeLaneMaxBytes"],
        50 * 1024 * 1024
    );

    drop(child.stdin.take());
    let started = Instant::now();
    loop {
        if let Some(status) = child.try_wait().unwrap() {
            assert!(status.success());
            break;
        }
        assert!(
            started.elapsed() < Duration::from_secs(30),
            "exits after stdin closes"
        );
        std::thread::sleep(Duration::from_millis(50));
    }
    let _ = std::fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn stdin_closing_cancels_running_calls_and_waits_for_them() {
    let scratch = unique("binary-stop");
    let work = scratch.join("work");
    std::fs::create_dir_all(work.join("docs")).unwrap();
    // A Node lane child that records its pid and then works until killed.
    let payload = fake_node_payload(&scratch, "echo $$ > \"$here/child.pid\"; sleep 30");
    let mut child = Command::new(env!("CARGO_BIN_EXE_raio-serverd"))
        .env("RAIO_SERVERD_TOKEN", TOKEN)
        .env("RAIO_SERVERD_WORK_ROOT", &work)
        .env("RAIO_SERVERD_PAYLOAD_DIR", &payload)
        .env_remove("RAIO_SERVERD_ATTACH_URL")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .expect("spawn");
    let mut stdout = BufReader::new(child.stdout.take().unwrap());
    let mut line = String::new();
    stdout.read_line(&mut line).unwrap();
    let port = serde_json::from_str::<serde_json::Value>(&line).unwrap()["port"]
        .as_u64()
        .unwrap() as u16;
    let pdf = work.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    let args = serde_json::json!({ "job_id": "s1", "args": { "path": path_str(&pdf) } });
    let call = std::thread::spawn(move || post(port, "/tools/pdf_page_count", &args));
    let pid_file = payload.join("child.pid");
    let started = Instant::now();
    let pid = loop {
        if let Some(pid) = std::fs::read_to_string(&pid_file)
            .ok()
            .filter(|text| text.ends_with('\n'))
        {
            break pid.trim().to_string();
        }
        assert!(
            started.elapsed() < Duration::from_secs(20),
            "the child started"
        );
        std::thread::sleep(Duration::from_millis(20));
    };

    drop(child.stdin.take());
    let status = child.wait().unwrap();
    assert!(status.success());
    // The server ended only after the call: its Node child is gone and its
    // client got the cancelled answer.
    assert!(
        !std::path::Path::new(&format!("/proc/{pid}")).exists(),
        "the Node child outlived the server"
    );
    let response = call.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");
    let _ = std::fs::remove_dir_all(scratch);
}

#[test]
fn refuses_to_start_without_a_valid_token() {
    let scratch = unique("binary-env");
    for token in ["", "short", &"z".repeat(64)] {
        let output = Command::new(env!("CARGO_BIN_EXE_raio-serverd"))
            .env("RAIO_SERVERD_TOKEN", token)
            .env("RAIO_SERVERD_WORK_ROOT", &scratch)
            .env("RAIO_SERVERD_PAYLOAD_DIR", &scratch)
            .env_remove("RAIO_SERVERD_ATTACH_URL")
            .stdin(Stdio::null())
            .output()
            .expect("run");
        assert!(!output.status.success(), "token {token:?} accepted");
        assert!(output.stdout.is_empty(), "no ready line");
    }
    let output = Command::new(env!("CARGO_BIN_EXE_raio-serverd"))
        .env("RAIO_SERVERD_TOKEN", TOKEN)
        .env("RAIO_SERVERD_WORK_ROOT", "relative/path")
        .env("RAIO_SERVERD_PAYLOAD_DIR", &scratch)
        .env_remove("RAIO_SERVERD_ATTACH_URL")
        .stdin(Stdio::null())
        .output()
        .expect("run");
    assert!(!output.status.success());
    let _ = std::fs::remove_dir_all(scratch);
}

#[test]
fn diagnostics_mode_prints_a_scrubbed_payload() {
    let scratch = unique("binary-diag");
    std::fs::write(
        scratch.join("engine.log"),
        "unix:1770000000 engine opened /var/lib/togavsu-pdf/docs/Avery Sample brief.pdf\n",
    )
    .unwrap();
    let output = Command::new(env!("CARGO_BIN_EXE_raio-serverd"))
        .args(["--diagnostics", "--reference", "d-1a2b3c4d"])
        .env("RAIOPDF_APP_DATA_DIR", &scratch)
        .output()
        .expect("run");
    assert!(output.status.success());
    let payload: serde_json::Value = serde_json::from_slice(&output.stdout).expect("JSON");
    assert_eq!(payload["reference"], "d-1a2b3c4d");
    let text = payload.to_string();
    assert!(text.contains("engine.log"));
    assert!(
        !text.contains("Avery Sample brief.pdf"),
        "file names are scrubbed: {text}"
    );
    let _ = std::fs::remove_dir_all(scratch);
}
