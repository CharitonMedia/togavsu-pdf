#!/bin/sh
# Writes /usr/share/togavsu-pdf/SOURCE.md during the image build (PRD section 2): the
# repository, tag and commit the image was built from, and where to get the source of
# every program it carries. Run as root in the runtime-base stage; prints to stdout.
#
#   write-source-md.sh <payload> <pins file> <source-built file>
#
# The pins file is raio/installer/PINS.linux-x64.env, the one the OCR tools were built
# from: the versions, source URLs and SHA-256 values of Ghostscript, qpdf, Tesseract and
# the libraries linked into them come from it, never from a package database.
#
# It also writes <source-built file> (/usr/share/licenses/togavsu/source-built.txt): one
# line for each program or library compiled from source for this image, with its name,
# version, source URL, checksum and the date it was last checked against its project's
# releases and security page. An image scan reads package lists and does not see these.
set -eu

payload=$1
pins=$2
source_built=$3
. /usr/lib/togavsu-pdf/build-info.env
. "$pins"
# The base system this image is built on. The package table below is for Ubuntu.
. /etc/os-release
[ "${ID:-}" = ubuntu ] || { echo "write-source-md: the image is ${ID:-unknown}, not Ubuntu" >&2; exit 1; }
[ -n "${VERSION_ID:-}" ] && [ -n "${VERSION_CODENAME:-}" ] || { echo "write-source-md: /etc/os-release names no Ubuntu release" >&2; exit 1; }
for pin in SOURCE_PINS_CHECKED GHOSTSCRIPT_VERSION GHOSTSCRIPT_SOURCE_URL GHOSTSCRIPT_SOURCE_SHA256 \
  QPDF_VERSION QPDF_SOURCE_URL QPDF_SOURCE_SHA256 \
  TESSERACT_VERSION TESSERACT_SOURCE_URL TESSERACT_SOURCE_SHA256 \
  TESSDATA_FAST_VERSION TESSDATA_ENG_URL TESSDATA_ENG_SHA256 \
  LEPTONICA_VERSION LEPTONICA_SOURCE_URL LEPTONICA_SOURCE_SHA256 \
  LIBPNG_VERSION LIBPNG_SOURCE_URL LIBPNG_SOURCE_SHA256 \
  LIBTIFF_VERSION LIBTIFF_SOURCE_URL LIBTIFF_SOURCE_SHA256 \
  LIBJPEG_TURBO_VERSION LIBJPEG_TURBO_SOURCE_URL LIBJPEG_TURBO_SOURCE_SHA256 \
  ZLIB_VERSION ZLIB_SOURCE_URL ZLIB_SOURCE_SHA256; do
  eval "value=\${$pin:-}"
  [ -n "$value" ] || { echo "write-source-md: $pins has no $pin" >&2; exit 1; }
done
# The binaries in the payload must be the pinned releases.
gs_built=$("$payload/ocr/gs/bin/gs" --version)
[ "$gs_built" = "$GHOSTSCRIPT_VERSION" ] || { echo "write-source-md: gs is $gs_built, the pin is $GHOSTSCRIPT_VERSION" >&2; exit 1; }
qpdf_built=$("$payload/ocr/qpdf/bin/qpdf" --version | sed -n '1s/^qpdf version //p')
[ "$qpdf_built" = "$QPDF_VERSION" ] || { echo "write-source-md: qpdf is $qpdf_built, the pin is $QPDF_VERSION" >&2; exit 1; }
tess_built=$("$payload/ocr/tesseract/bin/tesseract" --version 2>&1 | sed -n '1s/^tesseract //p')
[ "$tess_built" = "$TESSERACT_VERSION" ] || { echo "write-source-md: tesseract is $tess_built, the pin is $TESSERACT_VERSION" >&2; exit 1; }
printf '%s' "$SOURCE_PINS_CHECKED" | grep -Eq '^[0-9]{4}-[0-9]{2}-[0-9]{2}$' \
  || { echo "write-source-md: SOURCE_PINS_CHECKED is not a date (YYYY-MM-DD): $SOURCE_PINS_CHECKED" >&2; exit 1; }

repo=https://github.com/CharitonMedia/togavsu-pdf
java_runtime=$(sed -n 's/^JAVA_RUNTIME_VERSION="\(.*\)"/\1/p' "$payload/jre/release")
[ -n "$java_runtime" ] || { echo "write-source-md: $payload/jre/release names no JAVA_RUNTIME_VERSION" >&2; exit 1; }
stirling_tag=$(sed -n 's/^tag=//p' "$payload/engine/stirling.jar.source")
stirling_commit=$(sed -n 's/^commit=//p' "$payload/engine/stirling.jar.source")
[ -n "$stirling_tag" ] && [ -n "$stirling_commit" ] || { echo "write-source-md: stirling.jar.source names no tag or commit" >&2; exit 1; }

# Everything compiled from source for this image. Fields are separated by " | ".
{
  cat <<EOF
# Programs and libraries compiled from source for this image.
# An image scan reads package lists and does not see them, so each one is checked by hand
# against its project's releases and security page. "Checked" is the date of that check.
# For this repository's own programs it is the date their Rust, npm and Go dependency lists
# were last scanned.
#
# Name | Version | Source URL | Checksum | Checked
Ghostscript | $GHOSTSCRIPT_VERSION | $GHOSTSCRIPT_SOURCE_URL | sha256:$GHOSTSCRIPT_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
qpdf | $QPDF_VERSION | $QPDF_SOURCE_URL | sha256:$QPDF_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
Tesseract | $TESSERACT_VERSION | $TESSERACT_SOURCE_URL | sha256:$TESSERACT_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
Leptonica (in Tesseract) | $LEPTONICA_VERSION | $LEPTONICA_SOURCE_URL | sha256:$LEPTONICA_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
libpng (in Tesseract) | $LIBPNG_VERSION | $LIBPNG_SOURCE_URL | sha256:$LIBPNG_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
libtiff (in Tesseract) | $LIBTIFF_VERSION | $LIBTIFF_SOURCE_URL | sha256:$LIBTIFF_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
libjpeg-turbo (in Tesseract and qpdf) | $LIBJPEG_TURBO_VERSION | $LIBJPEG_TURBO_SOURCE_URL | sha256:$LIBJPEG_TURBO_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
zlib (in Tesseract and qpdf) | $ZLIB_VERSION | $ZLIB_SOURCE_URL | sha256:$ZLIB_SOURCE_SHA256 | $SOURCE_PINS_CHECKED
Stirling-PDF (stirling.jar) | $stirling_tag | https://github.com/Stirling-Tools/Stirling-PDF/tree/$stirling_commit | git:$stirling_commit | $SOURCE_PINS_CHECKED
raio-serverd, the RaioPDF MCP bundle and UI, and the module server pdf | $SOURCE_TAG | $repo/tree/$SOURCE_COMMIT | git:$SOURCE_COMMIT | $SOURCE_PINS_CHECKED
EOF
} > "$source_built"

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

## Built from pinned source archives in the image build

Ghostscript, qpdf and Tesseract are built by \`raio/installer/assemble-linux-x64.sh
--native-ocr-tools\` from the archives below, unmodified. The libraries listed with them
are linked into those programs and are not separate files in the image. The pins are in
\`raio/installer/PINS.linux-x64.env\` of this repository. Each license text is in
/usr/share/togavsu-pdf/licenses/ocr-tools/.

| Program or library | Version | License | Source archive | SHA-256 |
| --- | --- | --- | --- | --- |
| Ghostscript | $GHOSTSCRIPT_VERSION | AGPL-3.0 | $GHOSTSCRIPT_SOURCE_URL | $GHOSTSCRIPT_SOURCE_SHA256 |
| qpdf | $QPDF_VERSION | Apache-2.0 | $QPDF_SOURCE_URL | $QPDF_SOURCE_SHA256 |
| Tesseract | $TESSERACT_VERSION | Apache-2.0 | $TESSERACT_SOURCE_URL | $TESSERACT_SOURCE_SHA256 |
| tessdata_fast English language data | $TESSDATA_FAST_VERSION | Apache-2.0 | $TESSDATA_ENG_URL | $TESSDATA_ENG_SHA256 |
| Leptonica (in Tesseract) | $LEPTONICA_VERSION | Leptonica (BSD 2-Clause) | $LEPTONICA_SOURCE_URL | $LEPTONICA_SOURCE_SHA256 |
| libpng (in Tesseract) | $LIBPNG_VERSION | libpng-2.0 | $LIBPNG_SOURCE_URL | $LIBPNG_SOURCE_SHA256 |
| libtiff (in Tesseract) | $LIBTIFF_VERSION | libtiff | $LIBTIFF_SOURCE_URL | $LIBTIFF_SOURCE_SHA256 |
| libjpeg-turbo (in Tesseract and qpdf) | $LIBJPEG_TURBO_VERSION | IJG and BSD-3-Clause and Zlib | $LIBJPEG_TURBO_SOURCE_URL | $LIBJPEG_TURBO_SOURCE_SHA256 |
| zlib (in Tesseract and qpdf) | $ZLIB_VERSION | Zlib | $ZLIB_SOURCE_URL | $ZLIB_SOURCE_SHA256 |

Ghostscript is licensed under the GNU Affero General Public License, version 3. Its
corresponding source is the Ghostscript $GHOSTSCRIPT_VERSION archive in the table,
$GHOSTSCRIPT_SOURCE_URL
(SHA-256 $GHOSTSCRIPT_SOURCE_SHA256), built unmodified by the script
named above. This offer is made to everyone who uses the module over a network, through
this file and the module's About page.

The Ghostscript archive carries its own copies of the libraries it builds in (FreeType,
OpenJPEG, jbig2dec, Little CMS, the IJG JPEG library, libpng, libtiff, zlib and others),
and that archive is their source too. Their license texts are in
/usr/share/togavsu-pdf/licenses/ocr-tools/ghostscript/bundled/.

Tesseract and qpdf also have GCC's runtime libraries (libstdc++ and libgcc) linked in, from
Ubuntu $VERSION_ID's GCC in the build stage. They are GPL-3.0-or-later with the GCC Runtime Library
Exception 3.1; the notice is /usr/share/togavsu-pdf/licenses/ocr-tools/gcc-runtime/copyright,
and their source is the Ubuntu source package of libstdc++6 in the Ubuntu table below.

/usr/share/licenses/togavsu/source-built.txt lists everything compiled from source for
this image, with the date each was last checked against its project's security page.

## Programs downloaded as release binaries

- Eclipse Temurin JRE $java_runtime:
  https://github.com/adoptium/jdk25u (tag jdk-$java_runtime). GPL-2.0 with the Classpath Exception.
- Node.js $("$payload/mcp/node/bin/node" --version): https://nodejs.org/download/release/$("$payload/mcp/node/bin/node" --version)/
  (the node-*.tar.gz source tarball there).
- Typst $("$payload/typst/typst" --version | awk '{print $2}'): https://github.com/typst/typst (tag v$("$payload/typst/typst" --version | awk '{print $2}')).
- The Typst package cmarker $(sed -n 's/^version = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml") ($(sed -n 's/^license = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml")), which formbook's templates import:
  $(sed -n 's/^repository = "\(.*\)"/\1/p' "$payload/typst/packages/preview/cmarker/0.1.10/typst.toml"), as published at
  https://packages.typst.org/preview/cmarker-0.1.10.tar.gz (its plugin.wasm is built from that repository).

## Python packages (OCRmyPDF and its dependencies)

Installed from PyPI wheels pinned by hash in \`scripts/image/ocrmypdf-requirements.txt\`
of this repository (RaioPDF's \`raio/installer/ocrmypdf-linux-requirements.txt\`, rebuilt for
Ubuntu's Python $("$payload/ocr/python/bin/python3" -I -B -c 'import sys; print("%d.%d" % sys.version_info[:2])')).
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

## Ubuntu packages

Installed from Ubuntu $VERSION_ID ($VERSION_CODENAME). Get the source of any of them with
\`apt-get source <source package>=<version>\` from archive.ubuntu.com (with a deb-src
line for $VERSION_CODENAME, $VERSION_CODENAME-updates and $VERSION_CODENAME-security), or
browse it at https://launchpad.net/ubuntu/+source/<source package>/<source version>.

Ghostscript, qpdf and Tesseract are not Ubuntu packages in this image; see "Built from
pinned source archives in the image build" above.

| Package | Version | Source package | Source version |
| --- | --- | --- | --- |
EOF

dpkg-query -W -f='| ${Package} | ${Version} | ${source:Package} | ${source:Version} |\n' | sort
