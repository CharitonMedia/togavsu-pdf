//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! The work-folder jail. Every input and output path a caller names must
//! resolve inside `RAIO_SERVERD_WORK_ROOT`. This takes the place of the desktop
//! shell's file grants and gives the same guarantees as apps/mcp's `paths.ts`:
//! absolute paths only, no `..`, and no symlink anywhere on the path (a symlink
//! could point out of the folder, so none is accepted). Anything else is
//! `INVALID_INPUT` and nothing runs.

use crate::http::ApiError;
use serde_json::Value;
use std::{
    fs,
    path::{Component, Path, PathBuf},
};

#[derive(Clone, Debug)]
pub struct Jail {
    root: PathBuf,
}

/// Argument keys that hold file or folder paths in the MCP tools' input
/// schemas and in the path ops' arguments. Every string under one of these
/// keys, at any depth, is checked before a call starts.
pub const PATH_KEYS: &[&str] = &[
    "path",
    "paths",
    "input",
    "inputs",
    "main",
    "mainPath",
    "output",
    "outputDir",
    "output_dir",
    "outputPath",
    "tempPath",
    "continueFrom",
    "packageRoot",
    "grant",
    "inputGrant",
    "inputGrants",
    "insertGrant",
    "replacementGrant",
];

impl Jail {
    pub fn new(root: &Path) -> Result<Self, String> {
        if !root.is_absolute() {
            return Err("RAIO_SERVERD_WORK_ROOT must be an absolute path".to_string());
        }
        let root = fs::canonicalize(root)
            .map_err(|error| format!("RAIO_SERVERD_WORK_ROOT is not accessible: {error}"))?;
        if !root.is_dir() {
            return Err("RAIO_SERVERD_WORK_ROOT is not a directory".to_string());
        }
        Ok(Self { root })
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    /// Lexical and on-disk checks shared by every kind of path.
    fn check(&self, raw: &str, label: &str) -> Result<PathBuf, ApiError> {
        let path = Path::new(raw);
        if raw.is_empty() || !path.is_absolute() {
            return Err(ApiError::bad_request(format!(
                "{label} must be an absolute path inside the work folder."
            )));
        }
        if raw
            .split(['/', '\\'])
            .any(|segment| segment == "." || segment == "..")
            || path
                .components()
                .any(|component| matches!(component, Component::ParentDir | Component::CurDir))
        {
            return Err(ApiError::bad_request(format!(
                "{label} may not contain . or .. segments."
            )));
        }
        let lexical: PathBuf = path.components().collect();
        if !lexical.starts_with(&self.root) {
            return Err(ApiError::bad_request(format!(
                "{label} is outside the work folder."
            )));
        }
        // The deepest part of the path that exists must resolve to itself: a
        // symlink anywhere along it (including the last part) changes the
        // canonical form and is refused.
        let mut existing = lexical.as_path();
        loop {
            match fs::symlink_metadata(existing) {
                Ok(_) => break,
                Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
                    existing = existing.parent().ok_or_else(|| {
                        ApiError::bad_request(format!("{label} is outside the work folder."))
                    })?;
                }
                Err(_) => return Err(ApiError::bad_request(format!("{label} is not accessible."))),
            }
        }
        let canonical = fs::canonicalize(existing)
            .map_err(|_| ApiError::bad_request(format!("{label} is not accessible.")))?;
        if canonical != existing || !canonical.starts_with(&self.root) {
            return Err(ApiError::bad_request(format!(
                "{label} goes through a symlink or leaves the work folder."
            )));
        }
        Ok(lexical)
    }

    /// An existing regular file inside the work folder.
    pub fn input_file(&self, raw: &str, label: &str) -> Result<PathBuf, ApiError> {
        let path = self.check(raw, label)?;
        match fs::symlink_metadata(&path) {
            Ok(metadata) if metadata.is_file() => Ok(path),
            Ok(_) => Err(ApiError::bad_request(format!(
                "{label} is not a regular file."
            ))),
            Err(_) => Err(ApiError::bad_request(format!("{label} does not exist."))),
        }
    }

    /// A folder for outputs inside the work folder (not the work folder
    /// itself), created when missing.
    pub fn output_dir(&self, raw: &str) -> Result<PathBuf, ApiError> {
        let path = self.check(raw, "output_dir")?;
        if path == self.root {
            return Err(ApiError::bad_request(
                "output_dir must be a folder inside the work folder, not the work folder itself.",
            ));
        }
        match fs::symlink_metadata(&path) {
            Ok(metadata) if metadata.is_dir() => Ok(path),
            Ok(_) => Err(ApiError::bad_request("output_dir is not a folder.")),
            Err(_) => {
                fs::create_dir_all(&path).map_err(|error| {
                    ApiError::bad_request(format!("output_dir could not be created: {error}"))
                })?;
                // Re-check now that it exists, in case of a racing symlink.
                self.check(raw, "output_dir")
            }
        }
    }

    /// Any path (existing or not) inside the work folder.
    pub fn any_path(&self, raw: &str, label: &str) -> Result<PathBuf, ApiError> {
        self.check(raw, label)
    }

    /// Walk a JSON value and check every string under a [`PATH_KEYS`] key.
    pub fn check_value_paths(&self, value: &Value) -> Result<(), ApiError> {
        self.walk(value, None)
    }

    fn walk(&self, value: &Value, key: Option<&str>) -> Result<(), ApiError> {
        match value {
            Value::Object(map) => {
                for (child_key, child) in map {
                    self.walk(child, Some(child_key))?;
                }
                Ok(())
            }
            Value::Array(items) => {
                for item in items {
                    self.walk(item, key)?;
                }
                Ok(())
            }
            Value::String(text) => match key {
                Some(key) if PATH_KEYS.contains(&key) => self.check(text, key).map(|_| ()),
                _ => Ok(()),
            },
            _ => Ok(()),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn temp_root(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "claude-pdf-jail-{name}-{}-{}",
            std::process::id(),
            engine_sidecar_core::generate_auth_token()
        ));
        fs::create_dir_all(&dir).expect("root");
        fs::canonicalize(dir).expect("canonical")
    }

    #[test]
    fn accepts_paths_inside_and_refuses_escapes() {
        let root = temp_root("escape");
        let jail = Jail::new(&root).expect("jail");
        let inside = root.join("docs/a.pdf");
        fs::create_dir_all(inside.parent().unwrap()).unwrap();
        fs::write(&inside, b"%PDF").unwrap();

        assert_eq!(
            jail.input_file(inside.to_str().unwrap(), "grant").unwrap(),
            inside
        );
        for raw in [
            "/etc/passwd".to_string(),
            "docs/a.pdf".to_string(),
            format!("{}/docs/../../etc/passwd", root.display()),
            format!("{}/./docs/a.pdf", root.display()),
            String::new(),
        ] {
            assert!(jail.input_file(&raw, "grant").is_err(), "{raw} accepted");
        }
        fs::remove_dir_all(root).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn refuses_symlinks_even_when_they_point_inside() {
        let root = temp_root("symlink");
        let jail = Jail::new(&root).expect("jail");
        fs::write(root.join("real.pdf"), b"%PDF").unwrap();
        std::os::unix::fs::symlink("/etc", root.join("out")).unwrap();
        std::os::unix::fs::symlink(root.join("real.pdf"), root.join("alias.pdf")).unwrap();

        assert!(jail
            .input_file(root.join("out/passwd").to_str().unwrap(), "grant")
            .is_err());
        assert!(jail
            .input_file(root.join("alias.pdf").to_str().unwrap(), "grant")
            .is_err());
        assert!(jail
            .output_dir(root.join("out/new").to_str().unwrap())
            .is_err());
        assert!(!Path::new("/etc/new").exists());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn output_dir_is_created_inside_but_never_the_root() {
        let root = temp_root("outdir");
        let jail = Jail::new(&root).expect("jail");
        let dir = root.join("jobs/j1");
        assert_eq!(jail.output_dir(dir.to_str().unwrap()).unwrap(), dir);
        assert!(dir.is_dir());
        assert!(jail.output_dir(root.to_str().unwrap()).is_err());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn walks_nested_path_keys() {
        let root = temp_root("walk");
        let jail = Jail::new(&root).expect("jail");
        let ok = json!({
            "sources": [{ "path": root.join("a.pdf"), "designation": "/s/ Jordan Testwell" }],
            "outputDir": root.join("out"),
        });
        assert!(jail.check_value_paths(&ok).is_ok());
        let bad = json!({
            "edits": [{ "type": "image", "bytes": { "tempPath": "/etc/shadow" } }],
        });
        assert!(jail.check_value_paths(&bad).is_err());
        let bad_list = json!({ "inputs": [root.join("a.pdf"), "/tmp/x.pdf"] });
        assert!(jail.check_value_paths(&bad_list).is_err());
        fs::remove_dir_all(root).unwrap();
    }
}
