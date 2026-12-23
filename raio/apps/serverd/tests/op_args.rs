//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! `op-args.json` (next to Cargo.toml) lists every op `/ops/{op}` accepts with
//! the arguments it requires and the ones it takes. The module's Go server and
//! its acceptance suite read that file, so these tests hold it to what this
//! server really parses: the op list is `OPS`, the smallest call is accepted,
//! dropping any required key (at any depth) is refused before anything runs,
//! the optional keys are accepted, and an op that refuses unknown keys does.
//! Nothing here runs an op: each call stops at `ops::prepare`.
//!
//! The package commands, the continuation read and the diagnostics scrubber
//! then run through `/ops/{op}` with a stand-in Node lane, to check the
//! shell's translation into the one-shot connector's input and its reading of
//! the answer.

mod common;

use common::*;
use raio_serverd::{ops, AppState};
use serde_json::{json, Map, Value};
use std::{collections::BTreeSet, fs, path::Path};

const TABLE: &str = include_str!("../op-args.json");

fn table() -> Map<String, Value> {
    let parsed: Value = serde_json::from_str(TABLE).expect("op-args.json is JSON");
    parsed["ops"].as_object().expect("ops").clone()
}

struct Places {
    file: String,
    out: String,
    dir: String,
}

fn places(server: &TestServer) -> Places {
    let file = server.root.join("docs/source.pdf");
    make_pdf(&file, 2);
    let dir = server.root.join("prior");
    fs::create_dir_all(&dir).unwrap();
    Places {
        file: path_str(&file),
        out: path_str(&server.root.join("jobs/args/out")),
        dir: path_str(&dir),
    }
}

fn substitute(value: &Value, at: &Places) -> Value {
    match value {
        Value::String(text) => Value::String(match text.as_str() {
            "$file" => at.file.clone(),
            "$out" => at.out.clone(),
            "$dir" => at.dir.clone(),
            _ => text.clone(),
        }),
        Value::Array(items) => {
            Value::Array(items.iter().map(|item| substitute(item, at)).collect())
        }
        Value::Object(map) => Value::Object(
            map.iter()
                .map(|(key, item)| (key.clone(), substitute(item, at)))
                .collect(),
        ),
        other => other.clone(),
    }
}

/// `optional` laid over `required`: objects key by key, and an array's first
/// object with the optional array's first object.
fn merge(required: &Value, optional: &Value) -> Value {
    match (required, optional) {
        (Value::Object(base), Value::Object(extra)) => {
            let mut out = base.clone();
            for (key, value) in extra {
                let merged = match base.get(key) {
                    Some(existing) => merge(existing, value),
                    None => value.clone(),
                };
                out.insert(key.clone(), merged);
            }
            Value::Object(out)
        }
        (Value::Array(base), Value::Array(extra)) if !base.is_empty() && !extra.is_empty() => {
            let mut out = base.clone();
            out[0] = merge(&base[0], &extra[0]);
            Value::Array(out)
        }
        _ => optional.clone(),
    }
}

/// Every required key path, at any depth, except inside opaque arguments.
/// A path step into an array is its first element ("sources.0.grant").
fn key_paths(value: &Value, prefix: &str, opaque: &BTreeSet<String>, out: &mut Vec<String>) {
    match value {
        Value::Object(map) => {
            for (key, item) in map {
                let path = if prefix.is_empty() {
                    key.clone()
                } else {
                    format!("{prefix}.{key}")
                };
                out.push(path.clone());
                if !opaque.contains(&unindexed(&path)) {
                    key_paths(item, &path, opaque, out);
                }
            }
        }
        Value::Array(items) => {
            if let Some(first) = items.first() {
                key_paths(first, &format!("{prefix}.0"), opaque, out);
            }
        }
        _ => {}
    }
}

/// A key path without its array steps, as `opaque` names them.
fn unindexed(path: &str) -> String {
    path.split('.')
        .filter(|step| step.parse::<usize>().is_err())
        .collect::<Vec<_>>()
        .join(".")
}

fn without(value: &Value, path: &str) -> Value {
    let mut out = value.clone();
    let steps: Vec<&str> = path.split('.').collect();
    let mut node = &mut out;
    for step in &steps[..steps.len() - 1] {
        node = match step.parse::<usize>() {
            Ok(index) => &mut node[index],
            Err(_) => &mut node[*step],
        };
    }
    node.as_object_mut()
        .expect("a key's parent is an object")
        .remove(steps[steps.len() - 1]);
    out
}

fn accepts(state: &AppState, op: &str, args: Value) -> Result<(), String> {
    match ops::prepare(op, args, state) {
        Ok(_) => Ok(()),
        Err(error) => Err(format!(
            "{} {}: {}",
            error.status, error.code, error.message
        )),
    }
}

/// A formbook with one court and one doctype, so render_template's checks pass.
fn payload_with_formbook(scratch: &Path) -> std::path::PathBuf {
    let payload = scratch.join("payload");
    let doctype = payload.join("formbook/courts/test/court/opening-brief/typst");
    fs::create_dir_all(&doctype).unwrap();
    fs::write(payload.join("formbook/courts/test/court/court.json"), "{}").unwrap();
    fs::write(doctype.join("main.typ"), "").unwrap();
    payload
}

#[test]
fn the_table_lists_every_op_and_nothing_else() {
    let listed: BTreeSet<String> = table().keys().cloned().collect();
    let ops: BTreeSet<String> = ops::OPS.iter().map(|op| op.to_string()).collect();
    assert_eq!(listed, ops, "op-args.json and OPS list different ops");
    let unknown = ops::prepare("no_such_op", json!({}), &start("args-unknown", None).state);
    assert_eq!(
        unknown.err().map(|error| error.code),
        Some("UNKNOWN_OP".to_string())
    );
}

#[test]
fn every_op_takes_exactly_the_arguments_the_table_requires() {
    let scratch = unique("args-payload");
    let payload = payload_with_formbook(&scratch);
    let server = start("args", Some(&payload));
    let at = places(&server);
    for (op, entry) in table() {
        let required = substitute(&entry["required"], &at);
        let optional = substitute(entry.get("optional").unwrap_or(&json!({})), &at);
        let opaque: BTreeSet<String> = entry
            .get("opaque")
            .and_then(Value::as_array)
            .map(|list| {
                list.iter()
                    .filter_map(Value::as_str)
                    .map(str::to_string)
                    .collect()
            })
            .unwrap_or_default();

        accepts(&server.state, &op, required.clone())
            .unwrap_or_else(|error| panic!("{op}: the smallest call is refused: {error}"));

        let mut paths = Vec::new();
        key_paths(&required, "", &opaque, &mut paths);
        for path in paths {
            let refused = ops::prepare(&op, without(&required, &path), &server.state);
            match refused {
                Ok(_) => {
                    panic!("{op}: a call without {path} is accepted, but the table requires it")
                }
                Err(error) => {
                    assert_eq!(error.status, 400, "{op} without {path}: {}", error.message)
                }
            }
        }

        let full = merge(&required, &optional);
        accepts(&server.state, &op, full.clone())
            .unwrap_or_else(|error| panic!("{op}: the optional arguments are refused: {error}"));

        let mut unknown = full;
        unknown
            .as_object_mut()
            .expect("args are an object")
            .insert("notAnArgument".to_string(), json!(true));
        let denies = entry
            .get("deny_unknown")
            .and_then(Value::as_bool)
            .unwrap_or(false);
        match (denies, accepts(&server.state, &op, unknown)) {
            (true, Ok(())) => {
                panic!("{op}: an unknown key is accepted, but the table says it is refused")
            }
            (false, Err(error)) => panic!("{op}: an unknown key is refused: {error}"),
            _ => {}
        }
    }
    let _ = fs::remove_dir_all(&scratch);
}

fn call(port: u16, op: &str, job: &str, args: Value) -> Value {
    post(
        port,
        &format!("/ops/{op}"),
        &json!({ "job_id": job, "args": args }),
    )
    .outcome()
}

#[cfg(unix)]
#[test]
fn package_commands_run_the_shell_translation_through_the_node_lane() {
    let scratch = unique("package-lane");
    let payload = fake_node_payload(
        &scratch,
        r#"case "$3" in
  build_production_set) echo '{"ok":true,"packageRoot":"/package","outputs":["upload/A0001.pdf","upload/A0002.pdf"],"nextNumber":3,"indexPdf":"production-index.pdf","loadFileDat":"production.dat","withheldCount":0,"redactedCount":0,"slipSheetCount":0,"duplicateCount":0}' ;;
  batch_cleanup) echo '{"ok":true,"packageRoot":"/package","reportPdf":"batch-report.pdf","reportJson":"raio-manifest/batch-report.json","files":[{"sourceFilename":"source.pdf","status":"cleaned","reason":null,"outputs":["cleaned/source.pdf"]}]}' ;;
  build_filing_packet) echo '{"ok":false,"error":{"code":"PACK_REQUIREMENT","message":"The pack needs PDF/A.","action":"Turn on Convert to PDF/A."}}' ;;
  *) echo 'not json' ;;
esac"#,
    );
    let server = start("package-lane", Some(&payload));
    let at = places(&server);
    let ops = table();

    // build_production_set: the shell's arguments in, the one-shot's input out,
    // with the flat override reason nested and the prior package as a path.
    let mut args = substitute(&ops["build_production_set"]["required"], &at);
    args["continueFrom"] = json!(at.dir);
    args["continuationOverrideReason"] = json!("Reserved numbers");
    let outcome = call(server.port, "build_production_set", "p1", args);
    let result = &outcome["result"];
    assert_eq!(result["packageRoot"], "/package", "{outcome}");
    assert_eq!(result["fileCount"], 2);
    assert_eq!(result["nextNumber"], 3);
    assert_eq!(result["indexLocation"], "production-index.pdf");
    let sent: Value =
        serde_json::from_str(&fs::read_to_string(payload.join("last-request.json")).unwrap())
            .unwrap();
    assert_eq!(sent["sources"][0]["path"], at.file);
    assert!(sent["sources"][0].get("grant").is_none());
    assert_eq!(sent["outputDir"], at.out);
    assert_eq!(sent["continueFrom"], at.dir);
    assert_eq!(sent["continuationOverride"]["reason"], "Reserved numbers");
    assert!(sent.get("continuationOverrideReason").is_none());

    let mut cleanup_args = substitute(&ops["batch_cleanup"]["required"], &at);
    cleanup_args["firmPack"] = json!({
        "id": "testcounty-efiling",
        "source": "bundled",
        "pack": { "id": "testcounty-efiling" },
        "firm_values": [{ "pointer": "/maxFileBytes", "value": 100, "changed_by": "u1", "changed_at": "2026-12-19T00:00:00Z" }]
    });
    let outcome = call(server.port, "batch_cleanup", "p2", cleanup_args);
    assert_eq!(
        outcome["result"]["reportPdf"], "batch-report.pdf",
        "{outcome}"
    );
    assert_eq!(
        outcome["result"]["files"][0]["outputs"][0],
        "cleaned/source.pdf"
    );
    let sent: Value =
        serde_json::from_str(&fs::read_to_string(payload.join("last-request.json")).unwrap())
            .unwrap();
    assert_eq!(sent["inputs"][0], at.file);
    assert_eq!(sent["operations"]["ocrMode"], "auto-image-only");
    assert_eq!(sent["firmPack"]["id"], "testcounty-efiling");

    // A tool's refusal keeps its code, with the shell's wording.
    let outcome = call(
        server.port,
        "build_filing_packet",
        "p3",
        substitute(&ops["build_filing_packet"]["required"], &at),
    );
    assert_eq!(outcome["error"]["code"], "PACK_REQUIREMENT", "{outcome}");
    assert_eq!(
        outcome["error"]["message"],
        "The pack needs PDF/A. Turn on Convert to PDF/A."
    );
    let sent: Value =
        serde_json::from_str(&fs::read_to_string(payload.join("last-request.json")).unwrap())
            .unwrap();
    assert_eq!(sent["sources"][0]["path"], at.file);
    assert_eq!(sent["layoutMode"], "separate-files");

    // A source outside the work folder runs nothing.
    let runs = fs::read_to_string(payload.join("ran.log"))
        .unwrap()
        .lines()
        .count();
    let mut outside = substitute(&ops["build_production_set"]["required"], &at);
    outside["sources"][0]["grant"] = json!("/etc/hosts");
    let refused = post(
        server.port,
        "/ops/build_production_set",
        &json!({ "job_id": "p4", "args": outside }),
    );
    assert_eq!(refused.status, 400);
    assert_eq!(
        fs::read_to_string(payload.join("ran.log"))
            .unwrap()
            .lines()
            .count(),
        runs
    );
    let _ = fs::remove_dir_all(&scratch);
}

#[test]
fn continuation_and_scrub_answer_the_shell_commands_results() {
    let server = start("continuation", None);
    let package = server.root.join("prior/PROD001");
    fs::create_dir_all(package.join("raio-manifest")).unwrap();
    let report = r#"{"prefix":"SAMPLE","digits":4,"firstNumber":1,"lastNumber":2,"nextNumber":3,"files":[{"batesStart":"SAMPLE0001","batesEnd":"SAMPLE0002"}]}"#;
    fs::write(package.join("raio-manifest/production.json"), report).unwrap();
    let sha = engine_sidecar_core::package_commands::sha256_hex(report.as_bytes());
    fs::write(
        package.join("raio-manifest/manifest.json"),
        format!(
            r#"{{"provenance":{{"createdAt":"2026-12-18T00:00:00.000Z"}},"machineReports":[{{"name":"production.json","sha256":"{sha}"}}]}}"#
        ),
    )
    .unwrap();
    let outcome = call(
        server.port,
        "read_production_continuation",
        "c1",
        json!({ "directoryGrant": path_str(&package) }),
    );
    assert_eq!(
        outcome["result"],
        json!({ "prefix": "SAMPLE", "digits": 4, "nextNumber": 3, "lastBates": "SAMPLE0002",
                "createdAt": "2026-12-18T00:00:00.000Z", "fileCount": 1 }),
        "{outcome}"
    );
    let outcome = call(
        server.port,
        "read_production_continuation",
        "c2",
        json!({ "directoryGrant": path_str(&server.root.join("prior")) }),
    );
    assert_eq!(outcome["error"]["code"], "INVALID_INPUT", "{outcome}");

    let outcome = call(
        server.port,
        "diagnostics_scrub_text",
        "s1",
        json!({ "text": "failed on /home/avery/Sample v. Placeholder.pdf" }),
    );
    let scrubbed = outcome["result"]["text"].as_str().expect("text");
    assert!(!scrubbed.contains("/home/avery"), "{scrubbed}");
}

#[test]
fn pdfa_convert_and_replace_text_validate_arguments_before_running() {
    let server = start("agent-op-validation", None);
    let at = places(&server);

    let bad_flavor = ops::prepare(
        "pdfa_convert",
        json!({ "grant": at.file, "output_dir": at.out, "flavor": "pdfa-9" }),
        &server.state,
    );
    assert_eq!(bad_flavor.err().map(|e| e.status), Some(400));

    let empty_ops = ops::prepare(
        "replace_text",
        json!({ "grant": at.file, "output_dir": at.out, "operations": [] }),
        &server.state,
    );
    assert_eq!(empty_ops.err().map(|e| e.status), Some(400));

    let empty_find = ops::prepare(
        "replace_text",
        json!({ "grant": at.file, "output_dir": at.out, "operations": [{ "find": "", "replace": "x" }] }),
        &server.state,
    );
    assert_eq!(empty_find.err().map(|e| e.status), Some(400));
}
