#!/bin/sh
# Writes /usr/share/togavsu-pdf/SOURCE.md during the image build (PRD section 2): the
# repository, tag and commit the image was built from, and where to get the source of
# every program it carries. Run as root in the runtime-base stage; prints to stdout.
set -eu

payload=$1
. /usr/lib/togavsu-pdf/build-info.env

repo=https://github.com/CharitonMedia/togavsu-pdf
stirling_tag=$(sed -n 's/^tag=//p' "$payload/engine/stirling.jar.source")
stirling_commit=$(sed -n 's/^commit=//p' "$payload/engine/stirling.jar.source")
gs_src=$(dpkg-query -W -f='${source:Package} ${source:Version}' ghostscript)

cat <<EOF
# Source code for this image

This image is the Togavsu PDF module, free software under the GNU General Public
License, version 3. Its programs are free software under the licenses named in
/usr/share/togavsu-pdf/NOTICE, /usr/share/togavsu-pdf/licenses/ and
/usr/share/togavsu-pdf/RAIOPDF-LICENSE-NOTICES.txt. You can get the complete source
code of every program in this image from the places below, at no charge.

## This module

- Repository: $repo
- Tag: $SOURCE_TAG
- Commit: $SOURCE_COMMIT
- Source at that commit: $repo/tree/$SOURCE_COMMIT

The repository holds, at that commit:

- \`raio/\`: RaioPDF by Macrify LLC (GPL-3.0-only), from the fork
  https://github.com/CharitonMedia/raiopdf; upstream https://github.com/Macrify-LLC/raiopdf.
  NOTICE names the fork commit it was imported from and what we changed.
- \`formbook/\`: a subset of formbook by David Awad (GPL-3.0; fonts under their own
  licenses), https://github.com/davidawad/formbook. NOTICE names the commit.
- \`Dockerfile\`: how this image was built, with every download it uses.

## Built from source in the image build

- Stirling-PDF (MIT core) $stirling_tag, commit $stirling_commit:
  https://github.com/Stirling-Tools/Stirling-PDF/tree/$stirling_commit, scrubbed and
  patched by \`raio/engine/vendor.sh\` with the patches in \`raio/engine/\` of this
  repository. Its Java libraries come from Maven Central at the versions that commit pins.
- RaioPDF's MCP bundle, the RaioPDF UI and raio-serverd: \`raio/\` of this repository.
  Their npm and crates.io dependencies are listed with versions in \`raio/pnpm-lock.yaml\`
  and \`raio/Cargo.lock\`; each package's source is on npmjs.com and crates.io.
- The module server \`pdf\`: this repository; Go dependencies in \`go.sum\`.

## Programs downloaded as release binaries

- Eclipse Temurin JRE $(sed -n 's/^JAVA_RUNTIME_VERSION="\(.*\)"/\1/p' "$payload/jre/release"):
  https://github.com/adoptium/jdk25u (tag jdk-25.0.3+9). GPL-2.0 with the Classpath Exception.
- Node.js $("$payload/mcp/node/bin/node" --version): https://nodejs.org/download/release/$("$payload/mcp/node/bin/node" --version)/
  (the node-*.tar.gz source tarball there).
- Typst $("$payload/typst/typst" --version | awk '{print $2}'): https://github.com/typst/typst (tag v$("$payload/typst/typst" --version | awk '{print $2}')).
- The Typst package cmarker $(sed -n 's/^version = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml") ($(sed -n 's/^license = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml")), which formbook's templates import:
  $(sed -n 's/^repository = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml"), as published at
  https://packages.typst.org/preview/cmarker-0.1.10.tar.gz (its plugin.wasm is built from that repository).

## Python packages (OCRmyPDF and its dependencies)

Installed from PyPI wheels pinned by hash in \`scripts/image/ocrmypdf-requirements.txt\`
of this repository (RaioPDF's \`raio/installer/ocrmypdf-linux-requirements.txt\` with security updates).
Each package's source distribution is on its PyPI page.

| Package | Version | License | Source |
| --- | --- | --- | --- |
EOF

"$payload/ocr/python/bin/python3" -I -B - <<'PY'
from importlib import metadata
rows = []
for dist in metadata.distributions():
    m = dist.metadata
    name = m["Name"]
    lic = m.get("License-Expression") or m.get("License") or "see package"
    lic = " ".join(lic.split())[:80].replace("|", "/")
    rows.append((name.lower(), name, dist.version, lic))
for _, name, version, lic in sorted(rows):
    print(f"| {name} | {version} | {lic} | https://pypi.org/project/{name}/{version}/#files |")
PY

cat <<EOF

## Debian packages

Installed from Debian 13 (trixie). Get the source of any of them with
\`apt-get source <source package>=<version>\` from deb.debian.org, or browse it at
https://sources.debian.org/src/<source package>/<version>/.

Ghostscript is licensed under the GNU Affero General Public License, version 3. Its
complete corresponding source is Debian's source package \`$gs_src\`:
https://sources.debian.org/src/$(echo "$gs_src" | tr ' ' '/')/ and
\`apt-get source $(echo "$gs_src" | tr ' ' '=')\`. This offer is made to everyone who
uses the module over a network, through this file and the module's About page.

| Package | Version | Source package | Source version |
| --- | --- | --- | --- |
EOF

dpkg-query -W -f='| ${Package} | ${Version} | ${source:Package} | ${source:Version} |\n' | sort
