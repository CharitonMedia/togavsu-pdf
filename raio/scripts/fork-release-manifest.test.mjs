import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { test } from "node:test";
import { buildManifest } from "./fork-release-manifest.mjs";

test("latest.json names both platforms with their signatures", () => {
  const dir = mkdtempSync(path.join(tmpdir(), "fork-manifest-"));
  try {
    for (const file of ["RaioPDF-0.1.7-windows-x64-setup.exe", "RaioPDF-0.1.7-linux-x64.deb", "RaioPDF-0.1.7-linux-x64.AppImage"]) {
      writeFileSync(path.join(dir, file), "x");
      writeFileSync(path.join(dir, `${file}.sig`), `sig-of-${file}\n`);
    }
    const manifest = buildManifest({
      tag: "v0.1.7", repo: "CharitonMedia/raiopdf", dir, pubDate: "2026-12-16T00:00:00Z",
    });
    assert.equal(manifest.version, "0.1.7");
    assert.equal(
      manifest.platforms["windows-x86_64"].url,
      "https://github.com/CharitonMedia/raiopdf/releases/download/v0.1.7/RaioPDF-0.1.7-windows-x64-setup.exe",
    );
    assert.equal(manifest.platforms["linux-x86_64-deb"].signature, "sig-of-RaioPDF-0.1.7-linux-x64.deb");
    assert.equal(
      manifest.platforms["linux-x86_64-appimage"].url,
      "https://github.com/CharitonMedia/raiopdf/releases/download/v0.1.7/RaioPDF-0.1.7-linux-x64.AppImage",
    );
    assert.equal(manifest.platforms["linux-x86_64"], undefined);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("prerelease tags and missing signatures are refused", () => {
  assert.throws(() => buildManifest({ tag: "v0.1.7-rc.1", repo: "a/b", dir: "." }), /stable/);
  assert.throws(() => buildManifest({ tag: "v0.1.7", repo: "a/b", dir: tmpdir() }), /missing/);
});
