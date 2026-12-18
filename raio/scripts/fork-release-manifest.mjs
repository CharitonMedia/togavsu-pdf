#!/usr/bin/env node
// Writes latest.json for a fork release from already-signed assets.
//
//   node scripts/fork-release-manifest.mjs --tag v0.1.7 --dir release-assets \
//     --repo CharitonMedia/raiopdf
//
// The directory must hold, with a matching .sig (Tauri updater signature) next
// to each:
//   RaioPDF-<version>-windows-x64-setup.exe
//   RaioPDF-<version>-linux-x64.deb
//   RaioPDF-<version>-linux-x64.AppImage
// The Windows app and the AppImage update themselves. A .deb install updates
// itself on Debian/Ubuntu (dpkg); an /opt install made by installer/linux-opt
// is updated by that folder's system updater from the same .deb entry. There
// is no plain "linux-x86_64" key, so no bundle type can fall back to another
// type's file.
import { readFileSync, writeFileSync, existsSync } from "node:fs";
import path from "node:path";
import { parseArgs } from "node:util";

const SEMVER = /^[0-9]+\.[0-9]+\.[0-9]+$/;

export function buildManifest({ tag, repo, dir, pubDate = new Date().toISOString(), notes }) {
  const version = tag.replace(/^v/, "");
  if (!SEMVER.test(version)) {
    throw new Error(`fork-release-manifest: ${tag} is not a stable vX.Y.Z tag`);
  }
  if (!/^[\w.-]+\/[\w.-]+$/.test(repo)) {
    throw new Error(`fork-release-manifest: bad repo ${repo}`);
  }
  const base = `https://github.com/${repo}/releases/download/${tag}`;
  const entry = (file) => {
    const sigPath = path.join(dir, `${file}.sig`);
    if (!existsSync(path.join(dir, file)) || !existsSync(sigPath)) {
      throw new Error(`fork-release-manifest: missing ${file} or its .sig in ${dir}`);
    }
    return { signature: readFileSync(sigPath, "utf8").trim(), url: `${base}/${file}` };
  };
  const windows = entry(`RaioPDF-${version}-windows-x64-setup.exe`);
  const deb = entry(`RaioPDF-${version}-linux-x64.deb`);
  const appimage = entry(`RaioPDF-${version}-linux-x64.AppImage`);
  return {
    version,
    notes: notes ?? `RaioPDF ${version}`,
    pub_date: pubDate,
    platforms: {
      "windows-x86_64": windows,
      "windows-x86_64-nsis": windows,
      "linux-x86_64-deb": deb,
      "linux-x86_64-appimage": appimage,
    },
  };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const { values } = parseArgs({
    options: {
      tag: { type: "string" },
      dir: { type: "string" },
      repo: { type: "string" },
      notes: { type: "string" },
    },
  });
  const manifest = buildManifest({
    tag: values.tag ?? "",
    dir: values.dir ?? "release-assets",
    repo: values.repo ?? "",
    notes: values.notes,
  });
  const out = path.join(values.dir ?? "release-assets", "latest.json");
  writeFileSync(out, `${JSON.stringify(manifest, null, 2)}\n`);
  console.log(`wrote ${out} for ${manifest.version}`);
}
