//! Platform-neutral discovery for binaries inside RaioPDF's payload.
//!
//! Installed bundles always expose one canonical `payload/` resource root.
//! Source/build trees may namespace payloads by platform; callers should pass
//! the selected root explicitly when more than one is present.

use std::{
    ffi::{OsStr, OsString},
    path::{Path, PathBuf},
};

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum RuntimePlatform {
    Windows,
    Unix,
}

impl RuntimePlatform {
    pub const fn current() -> Self {
        if cfg!(windows) {
            Self::Windows
        } else {
            Self::Unix
        }
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum PayloadTool {
    Java,
    Ocrmypdf,
    Python,
    Tesseract,
    TessdataEnglish,
    Ghostscript,
    Qpdf,
    OcrProgress,
    Node,
}

pub fn tool_candidates(
    tool: PayloadTool,
    platform: RuntimePlatform,
) -> Vec<&'static [&'static str]> {
    use PayloadTool::*;
    use RuntimePlatform::*;

    match (tool, platform) {
        (Java, Windows) => vec![&["jre", "bin", "java.exe"], &["jre", "bin", "java"]],
        (Java, Unix) => vec![
            &["jre", "bin", "java"],
            &["jre", "Contents", "Home", "bin", "java"],
        ],
        (Ocrmypdf, Windows) => vec![&["ocr", "ocrmypdf.cmd"]],
        (Ocrmypdf, Unix) => vec![
            &["ocr", "ocrmypdf"],
            &["ocr", "bin", "ocrmypdf"],
            &["ocr", "python", "bin", "ocrmypdf"],
        ],
        (Python, Windows) => vec![&["ocr", "python", "python.exe"]],
        (Python, Unix) => vec![
            &["ocr", "python", "bin", "python3"],
            &["ocr", "python", "bin", "python"],
        ],
        (Tesseract, Windows) => vec![
            &["ocr", "tesseract", "tesseract.exe"],
            &["ocr", "tesseract", "bin", "tesseract.exe"],
        ],
        (Tesseract, Unix) => vec![
            &["ocr", "tesseract", "bin", "tesseract"],
            &["ocr", "tesseract", "tesseract"],
        ],
        (TessdataEnglish, Windows) => {
            vec![&["ocr", "tesseract", "tessdata", "eng.traineddata"]]
        }
        (TessdataEnglish, Unix) => vec![
            &["ocr", "tesseract", "share", "tessdata", "eng.traineddata"],
            &["ocr", "tesseract", "tessdata", "eng.traineddata"],
        ],
        (Ghostscript, Windows) => vec![
            &["ocr", "gs", "bin", "gs.exe"],
            &["ocr", "gs", "bin", "gswin64c.exe"],
        ],
        (Ghostscript, Unix) => vec![&["ocr", "gs", "bin", "gs"]],
        (Qpdf, Windows) => vec![&["ocr", "qpdf", "bin", "qpdf.exe"]],
        (Qpdf, Unix) => vec![&["ocr", "qpdf", "bin", "qpdf"]],
        (OcrProgress, Windows) => vec![&["ocr", "raiopdf-ocr-progress.cmd"]],
        (OcrProgress, Unix) => vec![
            &["ocr", "raiopdf-ocr-progress"],
            &["ocr", "bin", "raiopdf-ocr-progress"],
        ],
        (Node, Windows) => vec![&["mcp", "node", "node.exe"]],
        (Node, Unix) => vec![&["mcp", "node", "bin", "node"], &["mcp", "node", "node"]],
    }
}

pub fn find_payload_tool(
    payload_dir: &Path,
    tool: PayloadTool,
    platform: RuntimePlatform,
) -> Option<PathBuf> {
    tool_candidates(tool, platform)
        .iter()
        .map(|parts| join_parts(payload_dir, parts))
        .find(|candidate| candidate.is_file())
}

pub fn expected_payload_path(tool: PayloadTool, platform: RuntimePlatform) -> String {
    tool_candidates(tool, platform)[0].join("/")
}

pub fn payload_path_entries(payload_dir: &Path, platform: RuntimePlatform) -> Vec<PathBuf> {
    let mut entries = vec![payload_dir.join("ocr")];
    for tool in [
        PayloadTool::Python,
        PayloadTool::Tesseract,
        PayloadTool::Ghostscript,
        PayloadTool::Qpdf,
    ] {
        if let Some(parent) = find_payload_tool(payload_dir, tool, platform)
            .and_then(|path| path.parent().map(Path::to_path_buf))
        {
            entries.push(parent);
        }
    }
    entries.sort();
    entries.dedup();
    entries.into_iter().filter(|path| path.is_dir()).collect()
}

/// The environment variable the dynamic loader reads for extra library
/// directories, on the platforms where RaioPDF exports one. Only Linux:
/// macOS payloads are made relocatable with `@rpath`/`@loader_path` install
/// names, and Windows resolves DLLs beside each executable.
pub const fn library_path_env_key() -> Option<&'static str> {
    if cfg!(target_os = "linux") {
        Some("LD_LIBRARY_PATH")
    } else {
        None
    }
}

/// `GLIBC_TUNABLES` for the engine JVM on Linux: the inherited value plus
/// `glibc.rtld.execstack=2`, so glibc 2.41+ still loads JPDFium's bundled ICU
/// (marked as needing an executable stack). `None` on other platforms, and
/// when the inherited value already sets the tunable.
pub fn linux_engine_glibc_tunables(inherited: Option<&OsStr>) -> Option<OsString> {
    if !cfg!(target_os = "linux") {
        return None;
    }
    const EXECSTACK: &str = "glibc.rtld.execstack=2";
    match inherited.map(OsStr::to_string_lossy) {
        Some(existing)
            if existing
                .split(':')
                .any(|item| item.starts_with("glibc.rtld.execstack=")) =>
        {
            None
        }
        Some(existing) if !existing.is_empty() => {
            Some(OsString::from(format!("{existing}:{EXECSTACK}")))
        }
        _ => Some(OsString::from(EXECSTACK)),
    }
}

/// Shared-library directories of bundled OCR tools, for the Linux loader.
///
/// Each input is either a payload `bin/` directory (as listed by
/// [`payload_path_entries`]) or a tool executable inside one. A tool that
/// lives at `ocr/<tool>/bin/<exe>` contributes `ocr/<tool>/lib`, but only when
/// that directory holds at least one shared object, so resource-only
/// directories such as `ocr/gs/lib` (PDF/A definitions) never reach the
/// loader. Anything outside an `ocr/<tool>/bin` layout (system tools such as
/// `/usr/bin/lp`, or developer overrides) contributes nothing. A Linux payload
/// is expected to carry `$ORIGIN`-relative RUNPATHs as well; this keeps the
/// bundled tools loading their own libraries even when one does not.
pub fn bundled_library_dirs<'a, I>(paths: I) -> Vec<PathBuf>
where
    I: IntoIterator<Item = &'a Path>,
{
    let mut dirs: Vec<PathBuf> = Vec::new();
    for path in paths {
        let bin_dir = if path.file_name().is_some_and(|name| name == "bin") {
            Some(path)
        } else {
            path.parent()
                .filter(|parent| parent.file_name().is_some_and(|name| name == "bin"))
        };
        let Some(tool_root) = bin_dir.and_then(Path::parent) else {
            continue;
        };
        if tool_root
            .parent()
            .and_then(Path::file_name)
            .is_none_or(|name| name != "ocr")
        {
            continue;
        }
        let lib_dir = tool_root.join("lib");
        if !dirs.contains(&lib_dir) && directory_has_shared_object(&lib_dir) {
            dirs.push(lib_dir);
        }
    }
    dirs
}

fn directory_has_shared_object(dir: &Path) -> bool {
    let Ok(entries) = std::fs::read_dir(dir) else {
        return false;
    };
    entries.filter_map(Result::ok).any(|entry| {
        let name = entry.file_name();
        let name = name.to_string_lossy();
        (name.ends_with(".so") || name.contains(".so."))
            && entry.file_type().is_ok_and(|kind| kind.is_file())
    })
}

/// Join a search path with `entries` first and the inherited value after.
/// `None` when there is nothing to prepend, so callers leave the inherited
/// environment exactly as it was.
pub fn prepend_search_path(entries: &[PathBuf], inherited: Option<&OsStr>) -> Option<OsString> {
    if entries.is_empty() {
        return None;
    }
    let mut paths = entries.to_vec();
    if let Some(inherited) = inherited {
        paths.extend(std::env::split_paths(inherited));
    }
    std::env::join_paths(paths).ok()
}

fn join_parts(root: &Path, parts: &[&str]) -> PathBuf {
    parts
        .iter()
        .fold(root.to_path_buf(), |path, part| path.join(part))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;

    struct TestDir(PathBuf);

    impl TestDir {
        fn new(name: &str) -> Self {
            let unique = format!(
                "raiopdf-runtime-{name}-{}-{}",
                std::process::id(),
                std::time::SystemTime::now()
                    .duration_since(std::time::UNIX_EPOCH)
                    .expect("clock")
                    .as_nanos()
            );
            let path = std::env::temp_dir().join(unique);
            fs::create_dir_all(&path).expect("create temp root");
            Self(path)
        }

        fn path(&self) -> &Path {
            &self.0
        }
    }

    impl Drop for TestDir {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    fn touch(path: &Path) {
        fs::create_dir_all(path.parent().expect("test file parent")).expect("create parent");
        fs::write(path, []).expect("write test file");
    }

    #[test]
    fn windows_and_unix_paths_never_cross_resolve() {
        let root = TestDir::new("windows");
        let payload = root.path();
        touch(&payload.join("jre/bin/java.exe"));
        touch(&payload.join("ocr/ocrmypdf.cmd"));

        assert!(find_payload_tool(payload, PayloadTool::Java, RuntimePlatform::Windows).is_some());
        assert!(
            find_payload_tool(payload, PayloadTool::Ocrmypdf, RuntimePlatform::Windows).is_some()
        );
        assert!(find_payload_tool(payload, PayloadTool::Java, RuntimePlatform::Unix).is_none());
        assert!(find_payload_tool(payload, PayloadTool::Ocrmypdf, RuntimePlatform::Unix).is_none());
    }

    #[test]
    fn unix_layout_discovers_native_runtime_names() {
        let root = TestDir::new("unix");
        let payload = root.path();
        touch(&payload.join("jre/bin/java"));
        touch(&payload.join("ocr/python/bin/ocrmypdf"));
        touch(&payload.join("ocr/python/bin/python3"));
        touch(&payload.join("ocr/tesseract/bin/tesseract"));
        touch(&payload.join("ocr/tesseract/share/tessdata/eng.traineddata"));
        touch(&payload.join("ocr/gs/bin/gs"));
        touch(&payload.join("ocr/qpdf/bin/qpdf"));

        for tool in [
            PayloadTool::Java,
            PayloadTool::Ocrmypdf,
            PayloadTool::Python,
            PayloadTool::Tesseract,
            PayloadTool::TessdataEnglish,
            PayloadTool::Ghostscript,
            PayloadTool::Qpdf,
        ] {
            assert!(
                find_payload_tool(payload, tool, RuntimePlatform::Unix).is_some(),
                "missing {tool:?}"
            );
        }
    }

    #[test]
    fn bundled_library_dirs_only_lists_payload_tool_libraries() {
        let root = TestDir::new("libdirs");
        let payload = root.path().join("payload");
        touch(&payload.join("ocr/qpdf/bin/qpdf"));
        touch(&payload.join("ocr/qpdf/lib/libqpdf.so.30"));
        touch(&payload.join("ocr/tesseract/bin/tesseract"));
        touch(&payload.join("ocr/tesseract/lib/libtesseract.so"));
        // Resource-only lib dir: PDF/A definitions, no shared objects.
        touch(&payload.join("ocr/gs/bin/gs"));
        touch(&payload.join("ocr/gs/lib/PDFA_def.ps"));
        // A system-style layout outside `ocr/<tool>` must never be exported.
        touch(&root.path().join("usr/bin/lp"));
        touch(&root.path().join("usr/lib/libcups.so.2"));

        let qpdf = payload.join("ocr/qpdf/bin/qpdf");
        let tesseract_bin = payload.join("ocr/tesseract/bin");
        let gs_bin = payload.join("ocr/gs/bin");
        let lp = root.path().join("usr/bin/lp");
        let ocr = payload.join("ocr");
        let dirs = bundled_library_dirs([
            qpdf.as_path(),
            tesseract_bin.as_path(),
            gs_bin.as_path(),
            lp.as_path(),
            ocr.as_path(),
            qpdf.as_path(),
        ]);

        assert_eq!(
            dirs,
            vec![
                payload.join("ocr/qpdf/lib"),
                payload.join("ocr/tesseract/lib"),
            ]
        );
    }

    #[test]
    fn prepend_search_path_leaves_inherited_value_alone_when_empty() {
        assert_eq!(
            prepend_search_path(&[], Some(OsStr::new("/inherited"))),
            None
        );
        let joined = prepend_search_path(
            &[PathBuf::from("/payload/ocr/qpdf/lib")],
            Some(OsStr::new("/inherited")),
        )
        .expect("joined path");
        assert_eq!(
            std::env::split_paths(&joined).collect::<Vec<_>>(),
            vec![
                PathBuf::from("/payload/ocr/qpdf/lib"),
                PathBuf::from("/inherited")
            ]
        );
    }

    #[test]
    fn only_linux_exports_a_loader_search_path() {
        assert_eq!(
            library_path_env_key(),
            cfg!(target_os = "linux").then_some("LD_LIBRARY_PATH")
        );
    }

    #[test]
    fn missing_messages_are_platform_specific() {
        assert_eq!(
            expected_payload_path(PayloadTool::Ocrmypdf, RuntimePlatform::Windows),
            "ocr/ocrmypdf.cmd"
        );
        assert_eq!(
            expected_payload_path(PayloadTool::Ocrmypdf, RuntimePlatform::Unix),
            "ocr/ocrmypdf"
        );
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn linux_glibc_tunables_add_execstack_once() {
        assert_eq!(
            linux_engine_glibc_tunables(None),
            Some(OsString::from("glibc.rtld.execstack=2"))
        );
        assert_eq!(
            linux_engine_glibc_tunables(Some(OsStr::new("glibc.malloc.arena_max=2"))),
            Some(OsString::from(
                "glibc.malloc.arena_max=2:glibc.rtld.execstack=2"
            ))
        );
        assert_eq!(
            linux_engine_glibc_tunables(Some(OsStr::new("glibc.rtld.execstack=1"))),
            None
        );
    }

    #[cfg(not(target_os = "linux"))]
    #[test]
    fn glibc_tunables_are_linux_only() {
        assert_eq!(linux_engine_glibc_tunables(None), None);
    }
}
