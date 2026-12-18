# Linux (fork build)

RaioPDF builds for Linux x86_64 as a `.deb` and an AppImage. Each `vX.Y.Z`
release of this fork publishes both, and the `.deb` is signed with the fork's
updater key so installs can update themselves (see [Updates](#updates)).

## Requirements

- x86_64 (amd64). There is no arm64 Linux build.
- glibc 2.35 or newer. The shell, the sidecars and the native OCR tools are
  built on Ubuntu 22.04 and link against its glibc, so that is the floor.
- WebKitGTK 4.1 and GTK 3 (`libwebkit2gtk-4.1-0`, `libgtk-3-0`). The `.deb`
  declares them; the AppImage expects them from the host.

Everything else runs from the bundled payload: the Java runtime and the
Stirling-PDF engine, the Node runtime for MCP, and the OCR toolchain (Python,
OCRmyPDF, Tesseract, Ghostscript, qpdf). The engine listens on loopback only.

## Install

From the latest GitHub Release (or a CI run's `raiopdf-linux-x64-deb` /
`raiopdf-linux-x64-appimage` artifacts):

```bash
sudo apt install ./RaioPDF-<version>-linux-x64.deb
# or
chmod +x RaioPDF-<version>-linux-x64.AppImage && ./RaioPDF-<version>-linux-x64.AppImage
```

On distributions without `dpkg` (Arch and friends), use the all-users install
in [Updates](#updates) instead.

The `.deb` puts the launcher in `/usr/bin` and the payload under
`/usr/lib/RaioPDF/payload`. The AppImage carries the same tree inside the image.

## Build

On an x86_64 Linux host with the Tauri prerequisites and a native toolchain
(`build-essential cmake autoconf automake libtool pkg-config nasm`), Java 25,
Node 24 with pnpm, and Rust stable:

```bash
pnpm install --frozen-lockfile
pnpm --filter @raiopdf/help-content build
pnpm build:shell:linux-x64
```

The packages land in `target/release/bundle/deb/` and
`target/release/bundle/appimage/`. Tauri builds the `.deb`;
`scripts/build-linux-appimage.sh` then packs the same tree into the AppImage
with a pinned appimagetool, because Tauri's own AppImage step (linuxdeploy)
fails on the bundled Java runtime's private libraries. Payload details are in
`installer/README.md`; pins are in `installer/PINS.linux-x64.env`.

## CI

`.github/workflows/linux-package.yml` runs on pushes to `main`, on pull
requests and on demand. It assembles and verifies the payload, builds both
packages and uploads them with the exact Ghostscript source they were built
from. It then installs the `.deb` and runs `scripts/smoke-packaged-linux.mjs`,
which boots the installed engine host with no environment hints and a plain
`PATH`, checks the loopback status, OCR and PDF/A endpoints, OCRs an image-only
PDF with the bundled `ocrmypdf`, and launches the app under Xvfb.

On glibc 2.41 and newer the engine's PDFium natives ask for an executable
stack, which glibc now refuses by default. The shell starts the engine with
`GLIBC_TUNABLES=glibc.rtld.execstack=2` so they load.

## Updates

The app checks this fork's latest release feed (`latest.json`). Each release
signs the `.deb` and the AppImage, so:

- An AppImage replaces itself from the app, like the Windows build.
- A `.deb` install under `/usr` installs the new `.deb` from the app with
  `dpkg` (it asks for an admin password). This needs a Debian-family system.
- An all-users install under `/opt/raiopdf` (below) is owned by root and has
  no `dpkg` to lean on. The app only shows that a new version is out; a small
  root service installs it after RaioPDF is closed.

`installer/linux-opt/` holds it:

- `install-raiopdf-opt.sh PACKAGE.deb [VERSION]` unpacks a release `.deb` into
  `/opt/raiopdf` (swapped in place), links `/usr/local/bin/raiopdf` and writes
  the desktop entry and icons. It needs `bsdtar`.
- `raiopdf-update` reads the feed, downloads the Linux `.deb`, checks its
  signature against `updater.pub` (the same key the app embeds) with
  `openssl`, and runs the installer. It skips the install while RaioPDF is
  running, so the update lands the next time the timer runs after the app is
  closed. `raiopdf-update --check` only reports.
- `raiopdf-update.timer` runs it 10 minutes after boot and then once a day.

For the `/opt` install, set it up once, as root, from a checkout or a copy of
that folder:

```bash
sudo bash installer/linux-opt/setup-linux-updates.sh
```

It installs the updater under `/usr/local/lib/raiopdf-updater`, enables the
timer and runs one update right away. `journalctl -u raiopdf-update` shows what
each run did.

## Known limits

- Word import and export need Microsoft Word, which does not run on Linux.
- Ghostscript is AGPL-3.0; its source for each build is published next to
  the packages as `raiopdf-linux-x64-ghostscript-source`.
