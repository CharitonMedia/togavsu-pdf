//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! The shared engine's `/local/*` handlers find the same system tools as the
//! server's ops. This test changes the process environment, so it is the only
//! test in its binary.

use engine_sidecar_core::path_ops::PathOpsToolchain;
use raio_serverd::tools;
use std::{fs, path::Path};

fn stub(path: &Path) {
    fs::create_dir_all(path.parent().unwrap()).unwrap();
    fs::write(path, "#!/bin/sh\nexit 0\n").unwrap();
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(path, fs::Permissions::from_mode(0o755)).unwrap();
    }
}

#[test]
fn the_shared_engine_finds_the_tools_the_server_finds_on_path() {
    let scratch = std::env::temp_dir().join(format!(
        "claude-pdf-serverd-shared-tools-{}",
        &engine_sidecar_core::generate_auth_token()[..12]
    ));
    let bin = scratch.join("bin");
    for tool in ["qpdf", "gs", "ocrmypdf"] {
        stub(&bin.join(tool));
    }
    for key in [
        "RAIOPDF_ENGINE_QPDF",
        "RAIOPDF_ENGINE_GHOSTSCRIPT",
        "RAIOPDF_ENGINE_OCRMYPDF",
        "RAIOPDF_ENGINE_OCR_PROGRESS",
    ] {
        std::env::remove_var(key);
    }
    std::env::set_var("PATH", &bin);

    // A payload with no tools: everything comes from PATH, for both.
    let empty = scratch.join("payload-empty");
    fs::create_dir_all(&empty).unwrap();
    std::env::set_var("RAIOPDF_ENGINE_PAYLOAD_DIR", &empty);
    tools::export_for_shared_engine(&empty);
    let server = tools::toolchain(&empty);
    let shared = PathOpsToolchain::discover(None);
    assert_eq!(server.qpdf, Some(bin.join("qpdf")));
    assert_eq!(shared.qpdf, server.qpdf);
    assert_eq!(shared.ghostscript, server.ghostscript);
    assert_eq!(shared.ocrmypdf, server.ocrmypdf);
    assert_eq!(shared.ocr_progress, None);

    // A payload that carries qpdf: both use the payload's, and the override
    // that would shadow it is not set.
    std::env::remove_var("RAIOPDF_ENGINE_QPDF");
    let payload = scratch.join("payload-qpdf");
    let empty_toolchain = PathOpsToolchain::from_payload_dir(&payload);
    assert_eq!(empty_toolchain.qpdf, None);
    let candidate = engine_sidecar_core::runtime::expected_payload_path(
        engine_sidecar_core::runtime::PayloadTool::Qpdf,
        engine_sidecar_core::runtime::RuntimePlatform::current(),
    );
    stub(&payload.join(&candidate));
    std::env::set_var("RAIOPDF_ENGINE_PAYLOAD_DIR", &payload);
    tools::export_for_shared_engine(&payload);
    assert!(std::env::var_os("RAIOPDF_ENGINE_QPDF").is_none());
    let server = tools::toolchain(&payload);
    let shared = PathOpsToolchain::discover(None);
    assert_eq!(server.qpdf, Some(payload.join(&candidate)));
    assert_eq!(shared.qpdf, server.qpdf);

    let _ = fs::remove_dir_all(&scratch);
}
