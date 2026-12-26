//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! raio-serverd ops that run qpdf, Ghostscript, OCRmyPDF, Typst or the real
//! Node runtime. Each test runs only when its programs are present and prints
//! `SKIPPED <test>: ...` otherwise; a skipped test proves nothing. With
//! RAIO_SERVERD_TEST_STRICT=1 a missing prerequisite fails the test instead.
//!
//! CI's `serverd-payload` job runs them strict inside the module's
//! runtime-base image (Dockerfile target `serverd-test`), with
//! RAIO_SERVERD_TEST_PAYLOAD and RAIO_SERVERD_TEST_ENGINE_PAYLOAD naming the
//! image's payload, RAIO_SERVERD_TEST_TYPST_PACKAGES its Typst package cache
//! and RAIOPDF_TYPST its Typst.

mod common;

use common::*;
use serde_json::{json, Value};
use std::{
    fs,
    path::{Path, PathBuf},
};

fn call(port: u16, op: &str, job: &str, args: Value) -> Value {
    let response = post(
        port,
        &format!("/ops/{op}"),
        &json!({ "job_id": job, "args": args }),
    );
    assert_eq!(response.status, 200, "{op}: {}", response.body);
    response.outcome()
}

fn result(outcome: &Value) -> &Value {
    assert!(
        outcome.get("error").is_none(),
        "unexpected error: {outcome}"
    );
    &outcome["result"]
}

fn qpdf_major() -> u32 {
    std::process::Command::new("qpdf")
        .arg("--version")
        .output()
        .ok()
        .and_then(|output| {
            String::from_utf8_lossy(&output.stdout)
                .split_whitespace()
                .nth(2)
                .and_then(|version| version.split('.').next()?.parse().ok())
        })
        .unwrap_or(0)
}

fn no_stage_left(dir: &Path) {
    let leftovers: Vec<_> = fs::read_dir(dir)
        .map(|entries| {
            entries
                .flatten()
                .map(|entry| entry.file_name().to_string_lossy().to_string())
                .filter(|name| name.starts_with(".raio-stage-"))
                .collect()
        })
        .unwrap_or_default();
    assert!(leftovers.is_empty(), "staging folders left: {leftovers:?}");
}

#[test]
fn qpdf_ops_write_verified_outputs_into_output_dir() {
    if !have("qpdf", "qpdf_ops_write_verified_outputs_into_output_dir") {
        return;
    }
    let server = start("qpdf", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 4);
    let other = server.root.join("docs/other.pdf");
    make_pdf(&other, 2);
    let out = server.root.join("jobs/q1");
    let out_str = path_str(&out);

    let count = call(
        server.port,
        "page_count",
        "q-count",
        json!({ "grant": path_str(&source) }),
    );
    assert_eq!(result(&count)["pageCount"], 4);

    let facts = call(
        server.port,
        "document_facts",
        "q-facts",
        json!({ "grant": path_str(&source) }),
    );
    assert_eq!(result(&facts)["pageCount"], 4);

    let extract = call(
        server.port,
        "extract_pages",
        "q-extract",
        json!({ "grant": path_str(&source), "pageIndexes": [0, 2], "output_dir": out_str }),
    );
    let extract = result(&extract);
    assert_eq!(extract["name"], "source-extract.pdf");
    assert_eq!(extract["pageCount"], 2);
    assert_eq!(extract["opReport"]["op"], "extract_pages");
    assert_eq!(extract["path"], path_str(&out.join("source-extract.pdf")));
    assert!(out.join("source-extract.pdf").is_file());

    // The same op again would replace the output: refused, the first stays.
    let again = call(
        server.port,
        "extract_pages",
        "q-extract-2",
        json!({ "grant": path_str(&source), "pageIndexes": [1], "output_dir": out_str }),
    );
    assert_eq!(again["error"]["code"], "INVALID_INPUT");
    let kept = call(
        server.port,
        "page_count",
        "q-kept",
        json!({ "grant": path_str(&out.join("source-extract.pdf")) }),
    );
    assert_eq!(result(&kept)["pageCount"], 2);

    let merge = call(
        server.port,
        "merge",
        "q-merge",
        json!({ "inputGrants": [path_str(&source), path_str(&other)], "output_dir": out_str }),
    );
    assert_eq!(result(&merge)["pageCount"], 6);

    let insert = call(
        server.port,
        "insert_pages",
        "q-insert",
        json!({ "grant": path_str(&source), "insertGrant": path_str(&other), "atIndex": 1, "output_dir": out_str }),
    );
    assert_eq!(result(&insert)["pageCount"], 6);

    // RaioPDF pins qpdf 12.3.2 or later; scrub_metadata uses --remove-metadata, which
    // older qpdf releases lack.
    let mut qpdf_ops = vec![
        ("repair", "repaired"),
        ("linearize", "linearized"),
        ("compress", "compressed"),
    ];
    if qpdf_major() >= 12 {
        qpdf_ops.push(("scrub_metadata", "scrubbed"));
    } else {
        skipped("scrub_metadata in qpdf_ops_write_verified_outputs_into_output_dir: qpdf on PATH is older than 12");
    }
    for (op, suffix) in qpdf_ops {
        let outcome = call(
            server.port,
            op,
            &format!("q-{op}"),
            json!({ "grant": path_str(&source), "output_dir": out_str }),
        );
        let output = result(&outcome);
        assert_eq!(output["name"], format!("source-{suffix}.pdf"), "{op}");
        assert_eq!(output["pageCount"], 4, "{op}");
    }

    let bates = call(
        server.port,
        "bates_stamp",
        "q-bates",
        json!({ "grant": path_str(&source), "output_dir": out_str, "options": {
            "prefix": "SAMPLE", "start": 1, "digits": 6,
            "placement": { "edge": "footer", "align": "right" }
        }}),
    );
    if let Some(error) = bates.get("error") {
        panic!("bates_stamp failed: {error}");
    }

    let split_dir = server.root.join("jobs/q-split");
    let split = call(
        server.port,
        "split_by_max_bytes",
        "q-split",
        json!({ "grant": path_str(&source), "maxBytes": 1500, "output_dir": path_str(&split_dir) }),
    );
    let parts = result(&split)["parts"].as_array().unwrap().clone();
    assert!(parts.len() >= 2, "split into parts: {parts:?}");
    let pages: usize = parts
        .iter()
        .map(|part| part["pageIndexes"].as_array().unwrap().len())
        .sum();
    assert_eq!(pages, 4);
    for part in &parts {
        assert!(Path::new(part["path"].as_str().unwrap()).is_file());
    }
    assert!(!split_dir.join("split-probe.pdf").exists());

    // A cancel that arrives before the op starts ends it as cancelled, with
    // nothing published, even for an op qpdf can't interrupt.
    let cancel = request(
        server.port,
        "POST",
        "/cancel/q-cancelled",
        Some(TOKEN),
        None,
    );
    assert_eq!(cancel.status, 200);
    let cancelled = call(
        server.port,
        "linearize",
        "q-cancelled",
        json!({ "grant": path_str(&other), "output_dir": out_str }),
    );
    assert_eq!(cancelled["error"]["code"], "PATH_OP_CANCELLED");
    assert!(!out.join("other-linearized.pdf").exists());

    no_stage_left(&out);
    no_stage_left(&split_dir);
}

#[test]
fn a_failed_op_leaves_no_output() {
    if !have("qpdf", "a_failed_op_leaves_no_output") {
        return;
    }
    let server = start("qpdf-fail", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    let out = server.root.join("jobs/f1");
    let outcome = call(
        server.port,
        "extract_pages",
        "f-extract",
        json!({ "grant": path_str(&source), "pageIndexes": [9], "output_dir": path_str(&out) }),
    );
    assert!(outcome.get("error").is_some(), "{outcome}");
    assert_eq!(
        fs::read_dir(&out).unwrap().count(),
        0,
        "nothing left in output_dir"
    );
}

#[test]
fn a_split_that_fails_on_a_later_part_removes_its_earlier_parts() {
    if !have(
        "qpdf",
        "a_split_that_fails_on_a_later_part_removes_its_earlier_parts",
    ) {
        return;
    }
    let server = start("qpdf-split-rollback", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 4);
    let out = server.root.join("jobs/split-rollback");
    fs::create_dir_all(&out).unwrap();
    fs::write(out.join("part-002.pdf"), b"already there").unwrap();
    let outcome = call(
        server.port,
        "split_by_max_bytes",
        "split-rollback",
        json!({ "grant": path_str(&source), "maxBytes": 1500, "output_dir": path_str(&out) }),
    );
    assert_eq!(outcome["error"]["code"], "INVALID_INPUT", "{outcome}");
    let mut left: Vec<String> = fs::read_dir(&out)
        .unwrap()
        .flatten()
        .map(|entry| entry.file_name().to_string_lossy().to_string())
        .collect();
    left.sort();
    assert_eq!(
        left,
        ["part-002.pdf"],
        "only the file that was there before"
    );
    assert_eq!(
        fs::read(out.join("part-002.pdf")).unwrap(),
        b"already there"
    );

    // With the name free, the same split publishes every part.
    fs::remove_file(out.join("part-002.pdf")).unwrap();
    let split = call(
        server.port,
        "split_by_max_bytes",
        "split-retry",
        json!({ "grant": path_str(&source), "maxBytes": 1500, "output_dir": path_str(&out) }),
    );
    let parts = result(&split)["parts"].as_array().unwrap().clone();
    assert!(parts.len() >= 2, "split into parts: {parts:?}");
    no_stage_left(&out);
}

#[test]
fn protect_inspect_and_decrypt_round_trip_without_logging_the_password() {
    if !have(
        "qpdf",
        "protect_inspect_and_decrypt_round_trip_without_logging_the_password",
    ) {
        return;
    }
    let server = start("protect", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    let out = server.root.join("jobs/p1");
    let password = "Testcounty-2026-open";

    let protect = post(
        server.port,
        "/ops/protect",
        &json!({ "job_id": "p-protect", "args": {
            "inputGrant": path_str(&source),
            "openPassword": password,
            "allowPrinting": true,
            "allowCopying": false,
            "output_dir": path_str(&out),
        }}),
    );
    assert!(!protect.body.contains(password), "password echoed");
    let lines = protect.lines();
    let phases: Vec<&str> = lines
        .iter()
        .filter_map(|line| line["progress"]["phase"].as_str())
        .collect();
    assert_eq!(phases, ["encrypting", "verifying"]);
    for line in lines.iter().filter(|line| line.get("progress").is_some()) {
        assert_eq!(line["progress"]["event"], "raiopdf-protect-progress");
        assert_eq!(line["progress"]["jobToken"], "p-protect");
    }
    let outcome = protect.outcome();
    let saved = result(&outcome);
    assert_eq!(saved["name"], "source-protected.pdf");
    assert_eq!(saved["verification"]["allowPrinting"], true);
    assert_eq!(saved["verification"]["allowCopying"], false);
    let protected = saved["path"].as_str().unwrap().to_string();

    let facts = call(
        server.port,
        "inspect_protection",
        "p-inspect",
        json!({ "grant": protected, "password": password }),
    );
    assert!(result(&facts)["encryption"].is_string());

    let wrong = call(
        server.port,
        "decrypt",
        "p-wrong",
        json!({ "grant": protected, "password": "not-it", "output_dir": path_str(&out) }),
    );
    assert!(wrong.get("error").is_some());
    assert!(!wrong.to_string().contains(password));

    let decrypted = call(
        server.port,
        "decrypt",
        "p-decrypt",
        json!({ "grant": protected, "password": password, "output_dir": path_str(&out) }),
    );
    assert_eq!(result(&decrypted)["pageCount"], 2);
    no_stage_left(&out);
}

#[test]
fn ghostscript_ops_and_verified_area_redaction() {
    if !have("qpdf", "ghostscript_ops_and_verified_area_redaction")
        || !have("gs", "ghostscript_ops_and_verified_area_redaction")
    {
        return;
    }
    let server = start("gs", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    let out = server.root.join("jobs/g1");
    for op in ["sanitize", "normalize"] {
        let outcome = call(
            server.port,
            op,
            &format!("g-{op}"),
            json!({ "grant": path_str(&source), "output_dir": path_str(&out) }),
        );
        assert_eq!(result(&outcome)["pageCount"], 2, "{op}");
    }
    let redact = call(
        server.port,
        "redact_areas",
        "g-redact",
        json!({ "grant": path_str(&source), "output_dir": path_str(&out), "areas": [
            { "pageIndex": 0, "x": 60.0, "y": 690.0, "w": 400.0, "h": 40.0 }
        ]}),
    );
    match redact.get("error") {
        None => {
            let redacted = &redact["result"];
            assert!(redacted["verification"].is_object());
            assert!(Path::new(redacted["path"].as_str().unwrap()).is_file());
        }
        // Fail closed: when verification can't pass, nothing is published.
        Some(error) => {
            eprintln!("redact_areas refused to publish: {error}");
            assert!(!out.join("source-redacted.pdf").exists());
        }
    }
    no_stage_left(&out);
}

/// A payload `ocr/` folder like RaioPDF's Linux installer lays out, built from
/// the tools on PATH, with RaioPDF's own progress wrapper
/// (installer/ocr/raiopdf_ocr_progress.py) run by OCRmyPDF's Python.
#[cfg(unix)]
fn ocr_payload(scratch: &Path) -> Option<PathBuf> {
    use std::os::unix::fs::{symlink, PermissionsExt};
    let ocrmypdf = fs::canonicalize(raio_serverd::tools::which("ocrmypdf")?).ok()?;
    let python = ocrmypdf.parent()?.join("python3");
    if !python.is_file() {
        return None;
    }
    let installer = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../installer/ocr");
    let payload = scratch.join("ocr-payload");
    let ocr = payload.join("ocr");
    fs::create_dir_all(ocr.join("qpdf/bin")).ok()?;
    fs::create_dir_all(ocr.join("gs/bin")).ok()?;
    symlink(&ocrmypdf, ocr.join("ocrmypdf")).ok()?;
    symlink(
        raio_serverd::tools::which("qpdf")?,
        ocr.join("qpdf/bin/qpdf"),
    )
    .ok()?;
    symlink(raio_serverd::tools::which("gs")?, ocr.join("gs/bin/gs")).ok()?;
    for name in ["raiopdf_ocr_progress.py", "raiopdf_ocr_progress_plugin.py"] {
        fs::copy(installer.join(name), ocr.join(name)).ok()?;
    }
    let wrapper = ocr.join("raiopdf-ocr-progress");
    fs::write(
        &wrapper,
        format!(
            "#!/bin/sh\nDIR=$(CDPATH= cd -- \"$(dirname -- \"$0\")\" && pwd)\nexec \"{}\" -B \"$DIR/raiopdf_ocr_progress.py\" \"$@\"\n",
            python.display()
        ),
    )
    .ok()?;
    fs::set_permissions(&wrapper, fs::Permissions::from_mode(0o755)).ok()?;
    Some(payload)
}

/// The payload the OCR test runs with: RAIO_SERVERD_TEST_PAYLOAD when it has
/// an `ocr/` folder (the module image's OCRmyPDF, Python and progress wrapper),
/// otherwise one built from the tools on PATH.
#[cfg(unix)]
fn ocr_test_payload(test: &str, scratch: &Path) -> Option<PathBuf> {
    if let Some(payload) = std::env::var_os("RAIO_SERVERD_TEST_PAYLOAD").map(PathBuf::from) {
        if payload.join("ocr").is_dir() {
            return Some(payload);
        }
    }
    if !have("qpdf", test)
        || !have("gs", test)
        || !have("ocrmypdf", test)
        || !have("tesseract", test)
    {
        return None;
    }
    let working = std::process::Command::new("ocrmypdf")
        .arg("--version")
        .output();
    if !working.is_ok_and(|output| output.status.success()) {
        skipped(&format!("{test}: ocrmypdf is on PATH but does not run"));
        return None;
    }
    let payload = ocr_payload(scratch);
    if payload.is_none() {
        skipped(&format!(
            "{test}: no Python beside ocrmypdf to run RaioPDF's progress wrapper"
        ));
    }
    payload
}

#[cfg(unix)]
#[test]
fn ocr_streams_progress_and_publishes_a_searchable_pdf() {
    let test = "ocr_streams_progress_and_publishes_a_searchable_pdf";
    let scratch = unique("ocr-payload");
    let Some(payload) = ocr_test_payload(test, &scratch) else {
        let _ = fs::remove_dir_all(scratch);
        return;
    };
    let server = start("ocr", Some(&payload));
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    let out = server.root.join("jobs/o1");
    let response = post(
        server.port,
        "/ops/ocr",
        &json!({ "job_id": "o-ocr", "args": {
            "grant": path_str(&source), "mode": "force-ocr", "output_dir": path_str(&out)
        }}),
    );
    let lines = response.lines();
    let progress: Vec<&Value> = lines
        .iter()
        .filter_map(|line| line.get("progress"))
        .collect();
    assert!(
        !progress.is_empty(),
        "OCR progress streamed: {}",
        response.body
    );
    for event in &progress {
        assert_eq!(event["event"], "raiopdf-ocr-progress");
        assert_eq!(event["jobToken"], "o-ocr");
        assert!(event["phase"].is_string());
        assert!(event["completed"].is_number());
    }
    let outcome = response.outcome();
    let ocr = result(&outcome);
    assert_eq!(ocr["pageCount"], 2);
    assert_eq!(ocr["opReport"]["tool"], "ocrmypdf");
    assert!(Path::new(ocr["path"].as_str().unwrap()).is_file());
    no_stage_left(&out);
    drop(server);
    let _ = fs::remove_dir_all(scratch);
}

/// Whether raio-serverd finds a Typst outside the payload (RAIOPDF_TYPST, then
/// PATH), as it does for these tests' own payloads.
fn have_typst(test: &str) -> bool {
    let found = raio_serverd::tools::typst(Path::new("/nonexistent")).is_some();
    if !found {
        skipped(&format!(
            "{test}: no Typst (set RAIOPDF_TYPST or put typst on PATH)"
        ));
    }
    found
}

/// A tiny formbook with one court whose template reads the YAML header.
fn fixture_formbook(payload: &Path) {
    let court = payload.join("formbook/courts/eighth-circuit/testcounty");
    let doctype = court.join("petition");
    fs::create_dir_all(doctype.join("typst")).unwrap();
    fs::create_dir_all(doctype.join("usage")).unwrap();
    fs::create_dir_all(payload.join("formbook/lib/typst")).unwrap();
    fs::create_dir_all(payload.join("formbook/fonts")).unwrap();
    fs::write(
        court.join("court.json"),
        r#"{ "name": "Testcounty Circuit Court" }"#,
    )
    .unwrap();
    fs::write(
        payload.join("formbook/lib/typst/split.typ"),
        "#let split-frontmatter(src) = {\n  let m = src.match(regex(\"^---\\r?\\n([\\\\s\\\\S]*?)\\r?\\n---[ \\t]*\\r?\\n\"))\n  if m == none { panic(\"sample must start with a YAML frontmatter block\") }\n  (yaml(bytes(m.captures.at(0))), src.slice(m.end))\n}\n",
    )
    .unwrap();
    fs::write(
        doctype.join("typst/main.typ"),
        "#import \"/lib/typst/split.typ\": split-frontmatter\n#let src = read(\"/\" + sys.inputs.at(\"sample\"))\n#let (meta, body) = split-frontmatter(src)\n#if \"case_number\" not in meta { panic(\"missing required metadata field `case_number`\") }\n#set page(paper: \"us-letter\")\n= #meta.case_number\n#for party in meta.caption [#party.names.join(\" \") #party.designation \\ ]\n#pagebreak()\nsecond page\n",
    )
    .unwrap();
    fs::write(
        doctype.join("usage/INPUT-petition.md"),
        "---\ncase_number: \"X\"\ncaption:\n  - names: [\"A\"]\n    designation: \"Plaintiff\"\n---\n\n# PETITION\nsample text\n",
    )
    .unwrap();
}

#[test]
fn render_template_runs_typst_with_the_fields_as_yaml_header() {
    let test = "render_template_runs_typst_with_the_fields_as_yaml_header";
    if !have_typst(test) {
        return;
    }
    let scratch = unique("typst-payload");
    let payload = scratch.join("payload");
    fixture_formbook(&payload);
    let server = start("typst", Some(&payload));

    let listing = get(server.port, "/templates").json();
    assert_eq!(
        listing,
        json!([{
            "court": "eighth-circuit/testcounty",
            "name": "Testcounty Circuit Court",
            "doctypes": ["petition"],
            "fields": ["caption", "case_number"],
        }])
    );

    let out = server.root.join("jobs/t1");
    let rendered = call(
        server.port,
        "render_template",
        "t-render",
        json!({
            "court": "eighth-circuit/testcounty",
            "doctype": "petition",
            "part": "caption",
            "fields": {
                "case_number": "2026-0001",
                "caption": [
                    { "names": ["AVERY SAMPLE,"], "designation": "Plaintiff," },
                    { "names": ["RILEY PLACEHOLDER,"], "designation": "Defendant." }
                ]
            },
            "output_dir": path_str(&out),
        }),
    );
    let path = result(&rendered)["path"].as_str().unwrap().to_string();
    assert_eq!(
        path,
        path_str(&out.join("eighth-circuit-testcounty-petition-caption.pdf"))
    );
    let bytes = fs::read(&path).unwrap();
    assert!(bytes.starts_with(b"%PDF"));
    if raio_serverd::tools::which("qpdf").is_some() {
        let count = call(
            server.port,
            "page_count",
            "t-count",
            json!({ "grant": path }),
        );
        assert_eq!(
            result(&count)["pageCount"],
            1,
            "only the first page is kept"
        );
    }
    no_stage_left(&out);

    // A missing field returns Typst's own message.
    let failed = call(
        server.port,
        "render_template",
        "t-fail",
        json!({
            "court": "eighth-circuit/testcounty",
            "doctype": "petition",
            "part": "cover",
            "fields": { "caption": [] },
            "output_dir": path_str(&out),
        }),
    );
    assert_eq!(failed["error"]["code"], "OP_FAILED");
    assert!(
        failed["error"]["message"]
            .as_str()
            .unwrap()
            .contains("missing required metadata field `case_number`"),
        "{failed}"
    );
    assert!(!out
        .join("eighth-circuit-testcounty-petition-cover.pdf")
        .exists());
    no_stage_left(&out);
    let _ = fs::remove_dir_all(scratch);
}

#[test]
fn render_template_renders_a_bundled_missouri_court() {
    let test = "render_template_renders_a_bundled_missouri_court";
    if !have_typst(test) {
        return;
    }
    // formbook templates import the cmarker Typst package; the image vendors
    // it under <payload>/typst/packages. Without it this test can't run here.
    let Some(packages) = std::env::var_os("RAIO_SERVERD_TEST_TYPST_PACKAGES") else {
        skipped(&format!("{test}: RAIO_SERVERD_TEST_TYPST_PACKAGES (a Typst package cache with @preview/cmarker:0.1.10) is not set"));
        return;
    };
    if !Path::new(&packages)
        .join("preview/cmarker/0.1.10/typst.toml")
        .is_file()
    {
        skipped(&format!(
            "{test}: RAIO_SERVERD_TEST_TYPST_PACKAGES has no preview/cmarker/0.1.10"
        ));
        return;
    }
    let repo_formbook = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../../formbook");
    let scratch = unique("mo-payload");
    let payload = scratch.join("payload");
    fs::create_dir_all(payload.join("typst")).unwrap();
    #[cfg(unix)]
    {
        std::os::unix::fs::symlink(
            fs::canonicalize(&repo_formbook).unwrap(),
            payload.join("formbook"),
        )
        .unwrap();
        std::os::unix::fs::symlink(packages, payload.join("typst/packages")).unwrap();
    }
    let server = start("mo-render", Some(&payload));
    let out = server.root.join("jobs/mo");
    let rendered = call(
        server.port,
        "render_template",
        "mo-render",
        json!({
            "court": "eighth-circuit/missouri/federal/eastern-district",
            "doctype": "complaint",
            "part": "caption",
            "fields": {
                "case_number": "4:26-cv-00001",
                "division": "EASTERN DIVISION",
                "caption": { "parties": [
                    { "names": "AVERY SAMPLE,", "designation": "Plaintiff," },
                    { "names": "RILEY PLACEHOLDER,", "designation": "Defendant." }
                ]},
                "title": "COMPLAINT",
                "date": "December 18, 2026",
                "signature": [{ "firm": "EXAMPLE LAW LLC", "signer": "/s/ Jordan Testwell", "lines": ["Jordan Testwell"] }],
                "attorneys_for": "Attorney for Plaintiff"
            },
            "output_dir": path_str(&out),
        }),
    );
    assert!(Path::new(result(&rendered)["path"].as_str().unwrap()).is_file());
    let _ = fs::remove_dir_all(scratch);
}

/// The real apps/mcp one-shot runtime, when a built payload is provided
/// (`RAIO_SERVERD_TEST_PAYLOAD` holding mcp/node and mcp/app/index.mjs).
fn real_payload(test: &str) -> Option<PathBuf> {
    match std::env::var_os("RAIO_SERVERD_TEST_PAYLOAD") {
        Some(path) => Some(PathBuf::from(path)),
        None => {
            skipped(&format!(
                "{test}: RAIO_SERVERD_TEST_PAYLOAD (a built MCP runtime payload) is not set"
            ));
            None
        }
    }
}

#[test]
fn real_node_lane_runs_mcp_tools_and_binder() {
    let test = "real_node_lane_runs_mcp_tools_and_binder";
    let Some(payload) = real_payload(test) else {
        return;
    };
    let server = start("real-lane", Some(&payload));
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 3);
    let exhibit = server.root.join("docs/exhibit.pdf");
    make_pdf(&exhibit, 1);
    let out = server.root.join("jobs/n1");
    fs::create_dir_all(&out).unwrap();

    // A local (pdf-lib) MCP tool through /tools.
    let extract = post(
        server.port,
        "/tools/extract_pages",
        &json!({ "job_id": "n-extract", "args": {
            "input": path_str(&source), "output": path_str(&out.join("two.pdf")), "pages": [0, 1]
        }}),
    );
    let outcome = extract.outcome();
    assert_eq!(result(&outcome)["ok"], true, "{outcome}");
    assert!(out.join("two.pdf").is_file());

    // Schema checks happen in the child: a missing field is INVALID_ARGUMENT.
    let invalid = post(
        server.port,
        "/tools/extract_pages",
        &json!({ "job_id": "n-invalid", "args": { "input": path_str(&source), "pages": [0] } }),
    );
    assert_eq!(invalid.outcome()["error"]["code"], "INVALID_ARGUMENT");

    // A tool that needs the engine attaches to the server's engine. With the
    // module image's payload (engine and JRE included) it answers from the
    // engine the server started; with no engine payload it fails cleanly
    // instead of hanging or starting a JVM of its own.
    let has_engine = payload.join("engine/stirling.jar").is_file();
    let health = post(
        server.port,
        "/tools/raiopdf_health",
        &json!({ "job_id": "n-health", "args": {} }),
    );
    let health = health.outcome();
    if has_engine {
        assert_eq!(result(&health)["ok"], true, "{health}");
        assert_eq!(
            get(server.port, "/health").json()["engine"]["running"],
            true,
            "the tool used the server's engine"
        );
    } else {
        let failed = health.get("error").is_some() || health["result"]["ok"] == false;
        assert!(failed, "no engine in this payload: {health}");
    }

    // The diagnostics tool reads this server's engine folder through
    // raio-serverd --diagnostics.
    let diagnostics = post(
        server.port,
        "/tools/raiopdf_diagnostics",
        &json!({ "job_id": "n-diag", "args": { "reference": "d-1a2b3c4d" } }),
    );
    let diagnostics = diagnostics.outcome();
    assert_eq!(
        result(&diagnostics)["reference"],
        "d-1a2b3c4d",
        "{diagnostics}"
    );

    if have("qpdf", test) {
        let binder = call(
            server.port,
            "build_binder",
            "n-binder",
            json!({
                "grant": path_str(&source),
                "exhibits": [{ "kind": "grant", "grant": path_str(&exhibit), "label": "Exhibit A" }],
                "options": { "slipSheets": true },
                "outputName": "binder",
                "output_dir": path_str(&out),
            }),
        );
        let binder = result(&binder);
        assert_eq!(binder["name"], "binder.pdf");
        assert_eq!(binder["opReport"]["tool"], "node");
        assert!(binder["pageCount"].as_u64().unwrap() >= 4);
        no_stage_left(&out);
    }
}

/// The real Stirling engine, when a payload with `engine/stirling.jar` and a
/// Java runtime is provided (`RAIO_SERVERD_TEST_ENGINE_PAYLOAD`).
#[test]
fn engine_starts_on_first_request_and_proxies_with_its_own_token() {
    let test = "engine_starts_on_first_request_and_proxies_with_its_own_token";
    let Some(payload) = std::env::var_os("RAIO_SERVERD_TEST_ENGINE_PAYLOAD") else {
        skipped(&format!("{test}: RAIO_SERVERD_TEST_ENGINE_PAYLOAD (a payload with engine/stirling.jar) is not set"));
        return;
    };
    let server = start("engine-real", Some(Path::new(&payload)));
    assert_eq!(
        get(server.port, "/health").json()["engine"]["running"],
        false
    );
    let status = get(server.port, "/engine/api/v1/info/status");
    assert_eq!(status.status, 200, "{}", status.body);
    assert_eq!(
        get(server.port, "/health").json()["engine"]["running"],
        true
    );
}

/// A page count or document facts call cancelled while its tool runs ends
/// cancelled once the tool is done, not with the tool's answer.
#[test]
fn inspection_calls_cancelled_during_their_tool_run_end_cancelled() {
    let server = start("inspect-cancel", None);
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    for (op, cancelled) in [
        ("page_count", true),
        ("document_facts", true),
        ("page_count", false),
    ] {
        let prepared = raio_serverd::ops::prepare(
            op,
            serde_json::json!({ "grant": path_str(&source) }),
            &server.state,
        )
        .unwrap_or_else(|error| panic!("{op}: {}", error.message));
        let (events, _receiver) = std::sync::mpsc::channel();
        let env = raio_serverd::ops::OpEnv {
            state: std::sync::Arc::clone(&server.state),
            job_id: format!("{op}-{cancelled}"),
            cancel: std::sync::Arc::new(std::sync::atomic::AtomicBool::new(cancelled)),
            events,
        };
        let outcome = prepared(&env);
        if cancelled {
            let error = outcome.expect_err("cancelled");
            assert_eq!(error.code, "PATH_OP_CANCELLED", "{op}");
        } else if have(
            "qpdf",
            "inspection_calls_cancelled_during_their_tool_run_end_cancelled",
        ) {
            // Failure path: a call nobody cancelled answers as before.
            assert_eq!(outcome.expect("page count")["pageCount"], 2);
        }
    }
}

/// build_binder and apply_edits run on the Node lane with no deadline: a lane
/// that keeps working is waited for, however long it takes, and its result is
/// published (docs/contracts/serverd.md, "No deadline"). The fake lane holds
/// until the test releases it, so no real long wait is needed.
#[cfg(unix)]
#[test]
fn node_lane_ops_have_no_deadline_and_wait_for_the_lane() {
    let test = "node_lane_ops_have_no_deadline_and_wait_for_the_lane";
    if !have("qpdf", test) {
        return;
    }
    let scratch = unique("no-deadline");
    let payload = fake_node_payload(
        &scratch,
        r#"field() { grep -o "\"$1\":\"[^\"]*\"" "$here/last-request.json" | head -n 1 | cut -d'"' -f4; }
out=$(field outputPath)
main=$(field mainPath)
touch "$here/started"
while [ ! -f "$here/release" ]; do sleep 0.05; done
cp "$main" "$out"
printf '{"ok":true,"output":"%s"}\n' "$out""#,
    );
    let server = start("no-deadline", Some(&payload));
    let source = server.root.join("docs/source.pdf");
    make_pdf(&source, 2);
    let exhibit = server.root.join("docs/exhibit.pdf");
    make_pdf(&exhibit, 1);
    let out = server.root.join("jobs/d1");

    let cases = [
        (
            "build_binder",
            json!({
                "grant": path_str(&source),
                "exhibits": [{ "kind": "grant", "grant": path_str(&exhibit), "label": "Exhibit A" }],
                "options": {},
                "outputName": "binder",
                "output_dir": path_str(&out),
            }),
            "binder.pdf",
        ),
        (
            "apply_edits",
            json!({
                "grant": path_str(&source),
                "payload": { "edits": [{ "type": "text" }], "outputName": "edited" },
                "output_dir": path_str(&out),
            }),
            "edited.pdf",
        ),
    ];
    for (op, args, name) in cases {
        let _ = fs::remove_file(payload.join("started"));
        let _ = fs::remove_file(payload.join("release"));
        let port = server.port;
        let job = format!("d-{op}");
        let call = std::thread::spawn(move || call(port, op, &job, args));
        for _ in 0..200 {
            if payload.join("started").exists() {
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(25));
        }
        assert!(payload.join("started").exists(), "{op}: the lane started");
        // The lane is still working: the call waits for it.
        std::thread::sleep(std::time::Duration::from_millis(1500));
        assert!(!call.is_finished(), "{op}: the call ended before its lane");
        fs::write(payload.join("release"), b"").unwrap();
        let outcome = call.join().unwrap();
        let result = result(&outcome);
        assert_eq!(result["name"], name, "{op}: {outcome}");
        assert_eq!(result["pageCount"], 2, "{op}: {outcome}");
        assert!(Path::new(result["path"].as_str().unwrap()).is_file());
        // Failure path: nothing in the report claims a time limit.
        let notes = result["opReport"]["notes"].as_array().expect("notes");
        assert!(
            notes
                .iter()
                .all(|note| !note.as_str().unwrap_or("").starts_with("timeout")),
            "{op}: {notes:?}"
        );
        no_stage_left(&out);
    }
    let _ = fs::remove_dir_all(scratch);
}
