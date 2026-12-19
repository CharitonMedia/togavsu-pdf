//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! raio-serverd contract tests that need no external PDF tools.

mod common;

use common::*;
use serde_json::json;
use std::{fs, thread, time::Duration};

#[test]
fn missing_or_wrong_token_is_401_with_no_effect() {
    let server = start("auth", None);
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    let out_dir = server.root.join("jobs/auth");
    let routes = [
        ("GET", "/health"),
        ("GET", "/templates"),
        ("POST", "/config"),
        ("POST", "/ops/status"),
        ("POST", "/ops/repair"),
        ("POST", "/tools/pdf_page_count"),
        ("POST", "/cancel/job-1"),
        ("GET", "/engine/api/v1/info/status"),
        ("POST", "/internal/engine-attach"),
    ];
    let body = json!({
        "job_id": "job-1",
        "args": { "grant": path_str(&pdf), "output_dir": path_str(&out_dir) },
        "node_lane_max_mb": 1,
    });
    for (method, route) in routes {
        for token in [None, Some("wrong"), Some(&TOKEN[..63])] {
            let response = request(server.port, method, route, token, Some(&body));
            assert_eq!(response.status, 401, "{method} {route} with {token:?}");
            assert_eq!(response.json()["error"]["code"], "UNAUTHORIZED");
        }
    }
    // No effect: the config did not change and nothing was written.
    assert_eq!(server.state.node_lane_max_mb(), 400);
    assert!(!out_dir.exists());
    // The server token does not open the lane-only attach route either.
    let attach = request(
        server.port,
        "POST",
        "/internal/engine-attach",
        Some(TOKEN),
        None,
    );
    assert_eq!(attach.status, 401);
}

#[test]
fn health_reports_engine_and_tools() {
    let server = start("health", None);
    let response = get(server.port, "/health");
    assert_eq!(response.status, 200);
    let health = response.json();
    assert_eq!(health["ok"], true);
    assert_eq!(health["engine"]["running"], false);
    for tool in [
        "java",
        "qpdf",
        "gs",
        "ocrmypdf",
        "tesseract",
        "node",
        "typst",
    ] {
        assert!(health["tools"].get(tool).is_some(), "tools.{tool} present");
    }
}

#[test]
fn config_applies_limits_and_refuses_bad_values() {
    let server = start("config", None);
    let ok = post(
        server.port,
        "/config",
        &json!({ "engine_max_heap_mb": 1024, "engine_idle_minutes": 5, "node_lane_max_mb": 123 }),
    );
    assert_eq!(ok.status, 200);
    assert_eq!(ok.json(), json!({ "ok": true }));
    assert_eq!(server.state.engine.heap_mb(), 1024);
    assert_eq!(server.state.engine.idle_minutes(), 5);
    assert_eq!(server.state.node_lane_max_mb(), 123);

    for bad in [
        json!({ "engine_max_heap_mb": "big" }),
        json!({ "engine_max_heap_mb": 0 }),
        json!({ "node_lane_max_mb": 0 }),
        json!({ "engine_idle_minutes": -1 }),
        json!([1, 2]),
    ] {
        let response = post(server.port, "/config", &bad);
        assert_eq!(response.status, 400, "{bad}");
        assert_eq!(response.json()["error"]["code"], "INVALID_INPUT");
    }
    assert_eq!(server.state.node_lane_max_mb(), 123);

    // The node lane limit shows in the status op.
    let status = post(
        server.port,
        "/ops/status",
        &json!({ "job_id": "s1", "args": {} }),
    );
    assert_eq!(
        status.outcome()["result"]["resources"]["nodeLaneMaxBytes"],
        123 * 1024 * 1024
    );
}

#[test]
fn ndjson_framing_for_results_and_errors() {
    let server = start("ndjson", None);
    let status = post(
        server.port,
        "/ops/status",
        &json!({ "job_id": "frame-1", "args": {} }),
    );
    assert_eq!(status.status, 200);
    assert!(status
        .head
        .to_ascii_lowercase()
        .contains("content-type: application/x-ndjson"));
    assert!(
        status.body.ends_with('\n'),
        "every line ends with a newline"
    );
    let result = status.outcome();
    let report = &result["result"];
    assert!(report["ops"].as_array().unwrap().len() > 10);
    assert!(report["filingSteps"].get("split-by-size").is_some());
    assert!(report["toolchain"].get("qpdf").is_some());

    // An op that starts and fails ends with one error line, still 200.
    let not_pdf = server.root.join("docs/not.pdf");
    fs::write(&not_pdf, b"this is not a pdf").unwrap();
    let failed = post(
        server.port,
        "/ops/page_count",
        &json!({ "job_id": "frame-2", "args": { "grant": path_str(&not_pdf) } }),
    );
    assert_eq!(failed.status, 200);
    let outcome = failed.outcome();
    assert!(outcome["error"]["code"].is_string());
    assert!(outcome["error"]["message"].is_string());
}

#[test]
fn unknown_op_tool_and_route_are_404_before_anything_runs() {
    let server = start("unknown", None);
    let op = post(
        server.port,
        "/ops/format_disk",
        &json!({ "job_id": "u1", "args": {} }),
    );
    assert_eq!(op.status, 404);
    assert_eq!(op.json()["error"]["code"], "UNKNOWN_OP");
    let tool = post(
        server.port,
        "/tools/format_disk",
        &json!({ "job_id": "u2", "args": {} }),
    );
    assert_eq!(tool.status, 404);
    assert_eq!(tool.json()["error"]["code"], "UNKNOWN_TOOL");
    let route = get(server.port, "/nope");
    assert_eq!(route.status, 404);
}

#[test]
fn calls_need_a_job_id_and_valid_args() {
    let server = start("jobid", None);
    for body in [
        json!({ "args": {} }),
        json!({ "job_id": "", "args": {} }),
        json!({ "job_id": "../x", "args": {} }),
    ] {
        let response = post(server.port, "/ops/status", &body);
        assert_eq!(response.status, 400, "{body}");
    }
    let bad_args = post(
        server.port,
        "/ops/extract_pages",
        &json!({ "job_id": "a1", "args": { "grant": 7 } }),
    );
    assert_eq!(bad_args.status, 400);
    assert_eq!(bad_args.json()["error"]["code"], "INVALID_INPUT");
}

#[test]
fn passwords_are_never_echoed_in_argument_errors() {
    let server = start("secret", None);
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    let response = post(
        server.port,
        "/ops/protect",
        &json!({ "job_id": "p1", "args": {
            "inputGrant": path_str(&pdf),
            "openPassword": "hunter2-correct-horse",
            "allowPrinting": "hunter2-correct-horse",
            "allowCopying": false,
            "output_dir": path_str(&server.root.join("jobs/p1")),
        }}),
    );
    assert_eq!(response.status, 400);
    assert!(!response.body.contains("hunter2"));
}

#[test]
fn path_jail_refuses_escapes_and_runs_nothing() {
    let scratch = unique("jail-payload");
    let payload = fake_node_payload(&scratch, "echo '{\"ok\":true}'");
    let server = start("jail", Some(&payload));
    let inside = server.root.join("docs/a.pdf");
    make_pdf(&inside, 1);
    let outside = scratch.join("outside.pdf");
    make_pdf(&outside, 1);
    #[cfg(unix)]
    std::os::unix::fs::symlink(&scratch, server.root.join("docs/escape")).unwrap();

    let escapes = [
        path_str(&outside),
        "/etc/hosts".to_string(),
        format!("{}/docs/../../outside.pdf", server.root.display()),
        format!("{}/docs/escape/outside.pdf", server.root.display()),
        "docs/a.pdf".to_string(),
    ];
    for (index, bad) in escapes.iter().enumerate() {
        // A path op with an input outside the jail.
        let out_dir = server.root.join(format!("jobs/op-{index}"));
        let op = post(
            server.port,
            "/ops/repair",
            &json!({ "job_id": format!("op-{index}"), "args": { "grant": bad, "output_dir": path_str(&out_dir) } }),
        );
        assert_eq!(op.status, 400, "{bad}");
        assert_eq!(op.json()["error"]["code"], "INVALID_INPUT");
        assert!(!out_dir.exists(), "output_dir not created for {bad}");

        // A path op with an output folder outside the jail.
        let op = post(
            server.port,
            "/ops/repair",
            &json!({ "job_id": format!("out-{index}"), "args": { "grant": path_str(&inside), "output_dir": bad } }),
        );
        assert_eq!(op.status, 400, "output_dir {bad}");

        // A tool with a path field (top level or nested) outside the jail.
        for args in [
            json!({ "path": bad }),
            json!({ "input": path_str(&inside), "output": bad, "pages": [0] }),
            json!({ "sources": [{ "path": bad }], "outputDir": path_str(&server.root.join("jobs/x")), "prefix": "S" }),
        ] {
            let tool = post(
                server.port,
                "/tools/pdf_page_count",
                &json!({ "job_id": format!("tool-{index}"), "args": args }),
            );
            assert_eq!(tool.status, 400, "{args}");
            assert_eq!(tool.json()["error"]["code"], "INVALID_INPUT");
        }
    }
    assert!(
        !payload.join("ran.log").exists(),
        "no Node child ran for a refused call"
    );
    // The jail did not create anything outside the work folder.
    assert!(!scratch.join("jobs").exists());

    // Control: a path inside the jail does run.
    let ok = post(
        server.port,
        "/tools/pdf_page_count",
        &json!({ "job_id": "inside", "args": { "path": path_str(&inside) } }),
    );
    assert_eq!(ok.status, 200);
    assert_eq!(ok.outcome()["result"]["ok"], true);
    assert_eq!(
        fs::read_to_string(payload.join("ran.log")).unwrap(),
        "pdf_page_count\n"
    );
    let _ = fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn tools_run_the_one_shot_lane_and_map_its_results() {
    let scratch = unique("lane");
    let payload = fake_node_payload(
        &scratch,
        r#"case "$3" in
  pdf_page_count) echo '{"ok":true,"pageCount":3}' ;;
  split_pdf) echo '{"ok":false,"error":{"code":"PATH_POLICY","message":"Output path already exists.","action":"Choose a new path."}}' ;;
  ocr_pdf) echo '{"ok":false,"error":{"code":"ENGINE_ERROR","message":"engine down"}}' >&2; exit 1 ;;
  *) echo 'not json' ;;
esac"#,
    );
    let server = start("lane", Some(&payload));
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 3);

    let ok = post(
        server.port,
        "/tools/pdf_page_count",
        &json!({ "job_id": "t1", "args": { "path": path_str(&pdf) } }),
    );
    assert_eq!(
        ok.outcome(),
        json!({ "result": { "ok": true, "pageCount": 3 } })
    );
    // The child got the args as its stdin request.
    let sent: serde_json::Value =
        serde_json::from_str(&fs::read_to_string(payload.join("last-request.json")).unwrap())
            .unwrap();
    assert_eq!(sent, json!({ "path": path_str(&pdf) }));

    let tool_error = post(
        server.port,
        "/tools/split_pdf",
        &json!({ "job_id": "t2", "args": { "input": path_str(&pdf) } }),
    );
    assert_eq!(
        tool_error.outcome(),
        json!({ "error": { "code": "PATH_POLICY", "message": "Output path already exists. Choose a new path." } })
    );

    let thrown = post(
        server.port,
        "/tools/ocr_pdf",
        &json!({ "job_id": "t3", "args": { "input": path_str(&pdf) } }),
    );
    assert_eq!(
        thrown.outcome(),
        json!({ "error": { "code": "ENGINE_ERROR", "message": "engine down" } })
    );

    let garbled = post(
        server.port,
        "/tools/locate_text",
        &json!({ "job_id": "t4", "args": { "input": path_str(&pdf) } }),
    );
    assert_eq!(garbled.outcome()["error"]["code"], "OP_FAILED");
    let _ = fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn cancel_stops_a_running_call_and_is_remembered_before_start() {
    let scratch = unique("cancel");
    let payload = fake_node_payload(&scratch, "sleep 30; echo '{\"ok\":true}'");
    let server = start("cancel", Some(&payload));
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);

    let port = server.port;
    let args = json!({ "job_id": "c1", "args": { "path": path_str(&pdf) } });
    let call = thread::spawn(move || post(port, "/tools/pdf_page_count", &args));
    // Wait until the child is running, then cancel.
    for _ in 0..100 {
        if payload.join("ran.log").exists() {
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }
    let started = std::time::Instant::now();
    let cancel = request(server.port, "POST", "/cancel/c1", Some(TOKEN), None);
    assert_eq!(cancel.json(), json!({ "ok": true }));
    let response = call.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");
    assert!(
        started.elapsed() < Duration::from_secs(20),
        "cancel did not wait for the child"
    );

    // A cancel that arrives first ends the call as soon as it starts.
    request(server.port, "POST", "/cancel/c2", Some(TOKEN), None);
    let early = post(
        server.port,
        "/tools/pdf_page_count",
        &json!({ "job_id": "c2", "args": { "path": path_str(&pdf) } }),
    );
    assert_eq!(early.outcome()["error"]["code"], "PATH_OP_CANCELLED");
    let _ = fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn a_client_that_disconnects_cancels_a_call_with_no_progress() {
    use std::io::Write;
    let scratch = unique("disconnect");
    let payload = fake_node_payload(&scratch, "sleep 30; echo '{\"ok\":true}'");
    let server = start("disconnect", Some(&payload));
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);

    // The Node lane sends no progress; the client goes away while it runs.
    let body =
        serde_json::to_vec(&json!({ "job_id": "d1", "args": { "path": path_str(&pdf) } })).unwrap();
    let mut stream = std::net::TcpStream::connect(("127.0.0.1", server.port)).unwrap();
    write!(
        stream,
        "POST /tools/pdf_page_count HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\nX-Raio-Serverd-Token: {TOKEN}\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n",
        body.len()
    )
    .unwrap();
    stream.write_all(&body).unwrap();
    for _ in 0..100 {
        if payload.join("ran.log").exists() {
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }
    assert!(payload.join("ran.log").exists(), "the child started");
    let started = std::time::Instant::now();
    drop(stream);

    // The call ends (its job id is free again) long before the child's 30
    // seconds are up.
    loop {
        if let Some(guard) = server.state.jobs.register("d1") {
            drop(guard);
            break;
        }
        assert!(
            started.elapsed() < Duration::from_secs(20),
            "the call kept running after its client disconnected"
        );
        thread::sleep(Duration::from_millis(50));
    }

    // A client that stays connected still gets its result.
    let fast = fake_node_payload(&unique("disconnect-ok"), "echo '{\"ok\":true,\"pages\":1}'");
    let server = start("disconnect-ok", Some(&fast));
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    let response = post(
        server.port,
        "/tools/pdf_page_count",
        &json!({ "job_id": "d2", "args": { "path": path_str(&pdf) } }),
    );
    assert_eq!(response.outcome()["result"]["ok"], true);
    let _ = fs::remove_dir_all(fast.parent().unwrap());
    let _ = fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn a_cancelled_tool_leaves_none_of_its_reserved_outputs() {
    let scratch = unique("tool-cleanup");
    let payload = fake_node_payload(&scratch, "sleep 30");
    let server = start("tool-cleanup", Some(&payload));
    let out = server.root.join("jobs/t1");
    fs::create_dir_all(&out).unwrap();
    let output = out.join("searchable.pdf");
    // Like apps/mcp's prepareOutput: reserve the output, open a temporary file
    // named with the child's pid, then work (here, sleep until killed).
    let behavior = format!(
        "o={o}; : > \"$o\"; : > \"$(dirname \"$o\")/.$(basename \"$o\").$$.0190f1e2-7c3a-4b4e-9d1f-2a3b4c5d6e7f.tmp\"; sleep 30",
        o = path_str(&output)
    );
    fake_node_payload(&scratch, &behavior);
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    // Files that were there before the call, including another process's
    // temporary file for the same name, stay.
    fs::write(out.join("keep.pdf"), b"%PDF keep").unwrap();
    let foreign = out.join(".searchable.pdf.1.0190f1e2-7c3a-4b4e-9d1f-2a3b4c5d6e7f.tmp");
    fs::write(&foreign, b"other").unwrap();

    let port = server.port;
    let args =
        json!({ "job_id": "t1", "args": { "input": path_str(&pdf), "output": path_str(&output) } });
    let call = thread::spawn(move || post(port, "/tools/ocr_pdf", &args));
    let mut tries = 0;
    while !(output.exists() && fs::read_dir(&out).unwrap().count() >= 4) {
        tries += 1;
        assert!(tries < 400, "the child reserved its output");
        thread::sleep(Duration::from_millis(50));
    }
    request(server.port, "POST", "/cancel/t1", Some(TOKEN), None);
    let response = call.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");

    let mut left: Vec<String> = fs::read_dir(&out)
        .unwrap()
        .flatten()
        .map(|entry| entry.file_name().to_string_lossy().to_string())
        .collect();
    left.sort();
    assert_eq!(
        left,
        [
            ".searchable.pdf.1.0190f1e2-7c3a-4b4e-9d1f-2a3b4c5d6e7f.tmp".to_string(),
            "keep.pdf".to_string(),
        ]
    );
    let _ = fs::remove_dir_all(scratch);
}

/// A cancelled package-writing tool leaves neither its package lock nor its
/// staging folder, so the same package can be built again; a staging folder
/// and another package's lock that were there before stay.
#[cfg(unix)]
#[test]
fn a_cancelled_package_tool_leaves_no_lock_or_staging() {
    let scratch = unique("package-cleanup");
    let payload = fake_node_payload(&scratch, "sleep 30");
    let server = start("package-cleanup", Some(&payload));
    let jobs = server.root.join("jobs");
    fs::create_dir_all(&jobs).unwrap();
    let out = jobs.join("p1");
    // Like @raiopdf/package-writer: take the lock beside the package root and
    // stage the package there, then work (here, sleep until killed).
    let behavior = format!(
        "p={p}; mkdir \"$p/.p1.lock\" && mkdir \"$p/.p1.tmp-Ab12Cd\" && sleep 30",
        p = path_str(&jobs)
    );
    fake_node_payload(&scratch, &behavior);
    fs::create_dir_all(jobs.join(".p1.tmp-earlier")).unwrap();
    fs::create_dir_all(jobs.join(".other.lock")).unwrap();

    let port = server.port;
    let args = json!({ "job_id": "p1", "args": { "outputDir": path_str(&out) } });
    let call = thread::spawn(move || post(port, "/tools/ocr_pdf", &args));
    let mut tries = 0;
    while !jobs.join(".p1.tmp-Ab12Cd").exists() {
        tries += 1;
        assert!(tries < 400, "the child took the lock and staged");
        thread::sleep(Duration::from_millis(50));
    }
    request(server.port, "POST", "/cancel/p1", Some(TOKEN), None);
    let response = call.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");

    let mut left: Vec<String> = fs::read_dir(&jobs)
        .unwrap()
        .flatten()
        .map(|entry| entry.file_name().to_string_lossy().to_string())
        .collect();
    left.sort();
    assert_eq!(
        left,
        [".other.lock".to_string(), ".p1.tmp-earlier".to_string()]
    );
    let _ = fs::remove_dir_all(scratch);
}

/// Two package calls for the same outputDir take turns: the second waits while
/// the first holds the package lock, so the second's cleanup never removes the
/// first's lock or staging; cancelled while it waits, it ends cancelled.
#[cfg(unix)]
#[test]
fn package_calls_for_one_output_dir_take_turns() {
    let scratch = unique("package-turns");
    let payload = fake_node_payload(&scratch, "sleep 30");
    let server = start("package-turns", Some(&payload));
    let jobs = server.root.join("jobs");
    fs::create_dir_all(&jobs).unwrap();
    let out = jobs.join("p2");
    // Like @raiopdf/package-writer: a second session for the root fails on the lock.
    let behavior = format!(
        "p={p}; mkdir \"$p/.p2.lock\" || exit 3; mkdir \"$p/.p2.tmp-$$\" && sleep 30",
        p = path_str(&jobs)
    );
    fake_node_payload(&scratch, &behavior);
    let staged = || {
        fs::read_dir(&jobs)
            .unwrap()
            .flatten()
            .filter(|entry| entry.file_name().to_string_lossy().starts_with(".p2.tmp-"))
            .count()
    };

    let port = server.port;
    let first_args = json!({ "job_id": "first", "args": { "outputDir": path_str(&out) } });
    let first = thread::spawn(move || post(port, "/tools/ocr_pdf", &first_args));
    let mut tries = 0;
    while staged() == 0 {
        tries += 1;
        assert!(tries < 400, "the first call staged");
        thread::sleep(Duration::from_millis(50));
    }
    let second_args = json!({ "job_id": "second", "args": { "outputDir": path_str(&out) } });
    let second = thread::spawn(move || post(port, "/tools/ocr_pdf", &second_args));
    thread::sleep(Duration::from_millis(1500));
    assert!(
        jobs.join(".p2.lock").exists(),
        "the first call's lock stays"
    );
    assert_eq!(staged(), 1, "the first call's staging stays");

    request(server.port, "POST", "/cancel/second", Some(TOKEN), None);
    let response = second.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");
    assert!(
        jobs.join(".p2.lock").exists(),
        "a waiting call that is cancelled removes nothing"
    );
    assert_eq!(staged(), 1);

    request(server.port, "POST", "/cancel/first", Some(TOKEN), None);
    let response = first.join().unwrap();
    assert_eq!(response.outcome()["error"]["code"], "PATH_OP_CANCELLED");
    assert!(!jobs.join(".p2.lock").exists());
    assert_eq!(staged(), 0);
    let _ = fs::remove_dir_all(scratch);
}

#[cfg(unix)]
#[test]
fn one_shot_only_tools_get_at_most_the_servers_input_cap() {
    let scratch = unique("tool-cap");
    let payload = fake_node_payload(&scratch, "echo '{\"ok\":true}'");
    let server = start("tool-cap", Some(&payload));
    let pdf = server.root.join("docs/a.pdf");
    make_pdf(&pdf, 1);
    let cap = 400 * 1024 * 1024_u64;
    let sent = |tool: &str, job: &str, max: Option<u64>| {
        let mut args = json!({ "mainPath": path_str(&pdf), "outputPath": path_str(&server.root.join("docs/out.pdf")) });
        if let Some(max) = max {
            args["maxInputBytes"] = json!(max);
        }
        let response = post(
            server.port,
            &format!("/tools/{tool}"),
            &json!({ "job_id": job, "args": args }),
        );
        assert_eq!(response.outcome()["result"]["ok"], true);
        let request: serde_json::Value =
            serde_json::from_str(&fs::read_to_string(payload.join("last-request.json")).unwrap())
                .unwrap();
        request["maxInputBytes"].clone()
    };
    assert_eq!(sent("build_binder", "c1", Some(cap * 10)), json!(cap));
    assert_eq!(sent("apply_edits", "c2", Some(cap * 10)), json!(cap));
    assert_eq!(sent("build_binder", "c3", None), json!(cap));
    assert_eq!(sent("apply_edits", "c4", Some(1024)), json!(1024));
    // Other tools keep their arguments as sent.
    assert_eq!(
        sent("pdf_page_count", "c5", Some(cap * 10)),
        json!(cap * 10)
    );
    let _ = fs::remove_dir_all(scratch);
}

#[test]
fn strict_mode_turns_a_missing_prerequisite_into_a_failure() {
    skipped_when(false, "example: a missing tool passes when not strict");
    let failed = std::panic::catch_unwind(|| skipped_when(true, "example: a missing tool"));
    assert!(
        failed.is_err(),
        "a missing prerequisite fails in strict mode"
    );
}

#[test]
fn a_running_job_id_cannot_be_reused() {
    let server = start("dup", None);
    let guard = server.state.jobs.register("busy").expect("register");
    let response = post(
        server.port,
        "/ops/status",
        &json!({ "job_id": "busy", "args": {} }),
    );
    assert_eq!(response.status, 409);
    drop(guard);
    let response = post(
        server.port,
        "/ops/status",
        &json!({ "job_id": "busy", "args": {} }),
    );
    assert_eq!(response.status, 200);
}

#[test]
fn engine_route_answers_503_without_an_engine_payload() {
    let server = start("engine", None);
    let response = get(server.port, "/engine/api/v1/info/status");
    assert_eq!(response.status, 503);
    assert_eq!(response.json()["error"]["code"], "ENGINE_UNAVAILABLE");
}

#[test]
fn templates_list_the_bundled_formbook_courts() {
    // The formbook subset in this repository, as the image ships it.
    let repo_formbook = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../../formbook");
    if !repo_formbook.join("courts").is_dir() {
        skipped("templates_list_the_bundled_formbook_courts: no formbook/ beside raio/");
        return;
    }
    let scratch = unique("tpl-payload");
    let payload = scratch.join("payload");
    fs::create_dir_all(&payload).unwrap();
    #[cfg(unix)]
    std::os::unix::fs::symlink(
        fs::canonicalize(&repo_formbook).unwrap(),
        payload.join("formbook"),
    )
    .unwrap();
    let server = start("templates", Some(&payload));
    let response = get(server.port, "/templates");
    assert_eq!(response.status, 200);
    let courts = response.json();
    let courts = courts.as_array().unwrap();
    assert_eq!(courts.len(), 11, "{courts:?}");
    let ca8 = courts
        .iter()
        .find(|court| court["court"] == "eighth-circuit/court-of-appeals")
        .expect("8th Circuit listed");
    assert_eq!(ca8["name"], "Court of Appeals for the Eighth Circuit");
    assert_eq!(
        ca8["doctypes"],
        json!(["answering-brief", "opening-brief", "reply-brief"])
    );
    let fields = ca8["fields"].as_array().unwrap();
    assert!(fields.contains(&json!("case_number")));
    assert!(fields.contains(&json!("caption")));
    let moed = courts
        .iter()
        .find(|court| court["court"] == "eighth-circuit/missouri/federal/eastern-district")
        .expect("E.D. Mo. listed");
    assert_eq!(moed["doctypes"], json!(["complaint", "motion-brief"]));
    for court in courts {
        assert!(court["court"]
            .as_str()
            .unwrap()
            .starts_with("eighth-circuit/"));
        assert!(!court["doctypes"].as_array().unwrap().is_empty());
    }
    let _ = fs::remove_dir_all(scratch);
}

#[test]
fn render_template_refuses_bad_court_part_and_output_before_running() {
    let server = start("render-refuse", None);
    for args in [
        json!({ "court": "../../etc", "doctype": "x", "part": "cover", "fields": {}, "output_dir": path_str(&server.root.join("jobs/r")) }),
        json!({ "court": "eighth-circuit/court-of-appeals", "doctype": "opening-brief", "part": "body", "fields": {}, "output_dir": path_str(&server.root.join("jobs/r")) }),
        json!({ "court": "nowhere", "doctype": "opening-brief", "part": "cover", "fields": {}, "output_dir": path_str(&server.root.join("jobs/r")) }),
        json!({ "court": "nowhere", "doctype": "opening-brief", "part": "cover", "fields": {}, "output_dir": "/tmp/r" }),
    ] {
        let response = post(
            server.port,
            "/ops/render_template",
            &json!({ "job_id": "r", "args": args }),
        );
        assert_eq!(response.status, 400, "{args}");
    }
    assert!(!server.root.join("jobs/r").exists());
}
