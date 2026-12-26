#!/usr/bin/env bash
# Checks the module image's runtime contents without the Go server: the user, the notices,
# every bundled tool's version, and a real OCR run through the payload's OCRmyPDF launcher
# and RaioPDF's OCR progress wrapper (OCRmyPDF checks the tesseract, Ghostscript and
# pikepdf/qpdf versions it finds before it does any work, so a pass here is OCRmyPDF
# accepting the source-built tools). It also checks that the image is Ubuntu 26.04 with
# Python 3.14 and no pebble, that Ghostscript, qpdf and Tesseract are the payload's own
# source-built binaries at the versions SOURCE.md and source-built.txt name, and that
# libxml2, libarchive and libcurl are not in the image. Runs the image the way the
# supervisor runs a module: user 65532, every capability dropped, no-new-privileges, and
# no network.
#
#   scripts/ci/image-tools-check.sh <image> [expected-commit] [expected-tag]
set -euo pipefail

image=${1:?usage: image-tools-check.sh <image> [expected-commit] [expected-tag]}

docker run --rm -i --name "claude-pdf-tools-check-$$-$RANDOM" --network none --user 65532:65532 --cap-drop ALL \
  --security-opt no-new-privileges:true --entrypoint /bin/sh "$image" -s -- "${2:-}" "${3:-}" <<'INNER'
set -eu
P=${RAIO_SERVERD_PAYLOAD_DIR:?RAIO_SERVERD_PAYLOAD_DIR is not set in the image}
fail() { echo "image check failed: $*" >&2; exit 1; }
want() { printf '%s' "$1" | grep -Eq "$2" || fail "$3: got '$1'"; }

echo "== user and folders"
[ "$(id -u):$(id -g)" = "65532:65532" ] || fail "runs as $(id -u):$(id -g), want 65532:65532"
[ -z "${GLIBC_TUNABLES:-}" ] || fail "GLIBC_TUNABLES is set image-wide ($GLIBC_TUNABLES); only raio-serverd sets it, for the JVM"
touch /var/lib/togavsu-pdf/.claude-check && rm /var/lib/togavsu-pdf/.claude-check || fail "/var/lib/togavsu-pdf is not writable by 65532"
[ -x /usr/bin/tini ] || fail "tini is missing"
if touch "$P/.write-test" 2>/dev/null; then fail "the payload is writable by the module user"; fi

echo "== base system"
os_id=$(. /etc/os-release && printf '%s' "$ID"); os_version=$(. /etc/os-release && printf '%s' "$VERSION_ID")
echo "os: $os_id $os_version"
[ "$os_id" = ubuntu ] && [ "$os_version" = 26.04 ] || fail "the image is $os_id $os_version, want ubuntu 26.04"
[ ! -e /usr/bin/pebble ] || fail "/usr/bin/pebble is in the image"
if command -v pebble >/dev/null 2>&1; then fail "pebble is on PATH ($(command -v pebble))"; fi
[ -s /var/lib/dpkg/status ] || fail "the package database is missing"
v=$(python3 --version 2>&1); echo "system python: $v"; want "$v" '^Python 3\.14\.' "Ubuntu's Python"
for pkg in python3 tini fontconfig fonts-dejavu-core; do
  [ "$(dpkg-query -W -f='${db:Status-Abbrev}' "$pkg" 2>/dev/null | cut -c1-2)" = ii ] || fail "the Ubuntu package $pkg is not installed"
done

echo "== MOD-PDF-17 notices"
d=/usr/share/togavsu-pdf
for f in NOTICE LICENSE SOURCE.md RAIOPDF-LICENSE-NOTICES.txt licenses/raiopdf/LICENSE \
  licenses/raiopdf/THIRD-PARTY.md licenses/raiopdf/AGPL-3.0.txt licenses/formbook/LICENSE licenses/cmarker-LICENSE; do
  [ -s "$d/$f" ] || fail "$d/$f is missing or empty"
done
for f in NOTICE SOURCE.md; do
  for credit in RaioPDF 'Macrify LLC' 'github.com/Macrify-LLC/raiopdf' \
    'github.com/CharitonMedia/raiopdf' formbook 'David Awad' 'github.com/davidawad/formbook'; do
    grep -Fq "$credit" "$d/$f" || fail "$f does not credit $credit"
  done
done
grep -Eq '^- Commit: [0-9a-f]{40}$' "$d/SOURCE.md" || fail "SOURCE.md does not name the commit"
if [ -n "$1" ]; then
  grep -Fxq -- "- Commit: $1" "$d/SOURCE.md" || fail "SOURCE.md does not name the expected commit"
fi
if [ -n "$2" ]; then
  grep -Fxq -- "- Tag: $2" "$d/SOURCE.md" || fail "SOURCE.md does not name the expected tag"
fi
grep -q 'Ghostscript is licensed under the GNU Affero' "$d/SOURCE.md" || fail "SOURCE.md has no Ghostscript source offer"
grep -q '^## Ubuntu packages$' "$d/SOURCE.md" || fail "SOURCE.md has no Ubuntu packages section"
grep -q 'Installed from Ubuntu 26.04 (' "$d/SOURCE.md" || fail "SOURCE.md does not name Ubuntu 26.04"
grep -Eq '^## Debian packages|Debian 1[0-9]|deb\.debian\.org' "$d/SOURCE.md" && fail "SOURCE.md still describes a Debian image"
grep -q '^| tini |' "$d/SOURCE.md" || fail "SOURCE.md does not list the Ubuntu packages"
for row in Ghostscript qpdf Tesseract 'tessdata_fast English language data' 'Leptonica (in Tesseract)' 'libpng (in Tesseract and Ghostscript)' \
  'libtiff (in Tesseract and Ghostscript)' 'libjpeg-turbo (in Tesseract and qpdf)' 'zlib (in Tesseract, qpdf and Ghostscript)'; do
  grep -Eq "^\| $(printf '%s' "$row" | sed 's/[()]/\\&/g') \| [0-9][0-9.]* \| [^|]+ \| https://[^ |]+ \| [0-9a-f]{64} \|$" "$d/SOURCE.md" \
    || fail "SOURCE.md does not list $row with its version, source archive and SHA-256"
done
for f in ghostscript/LICENSE ghostscript/COPYING ghostscript/bundled/freetype/FTL.TXT ghostscript/bundled/openjpeg/LICENSE \
  ghostscript/bundled/jbig2dec/LICENSE ghostscript/bundled/lcms2mt/COPYING ghostscript/bundled/jpeg/README \
  ghostscript/bundled/libpng/LICENSE ghostscript/bundled/tiff/LICENSE.md ghostscript/bundled/zlib/LICENSE \
  qpdf/LICENSE.txt qpdf/NOTICE.md tesseract/LICENSE leptonica/leptonica-license.txt libpng/LICENSE libtiff/LICENSE.md \
  libjpeg-turbo/LICENSE.md libjpeg-turbo/README.ijg zlib/LICENSE gcc-runtime/copyright; do
  [ -s "$d/licenses/ocr-tools/$f" ] || fail "$d/licenses/ocr-tools/$f is missing or empty"
done
grep -Eq '^\| ocrmypdf \| [0-9][0-9.]* \|' "$d/SOURCE.md" || fail "SOURCE.md does not list the Python packages"
grep -q 'The Typst package cmarker 0.1.10 (' "$d/SOURCE.md" || fail "SOURCE.md does not list the cmarker Typst package"

echo "== source-built list"
# Everything compiled from source for the image: name, version, source URL, checksum and
# the date it was last checked. Each row must agree with SOURCE.md's table.
sb=/usr/share/licenses/togavsu/source-built.txt
[ -s "$sb" ] || fail "$sb is missing or empty"
for row in Ghostscript qpdf Tesseract 'Leptonica (in Tesseract)' 'libpng (in Tesseract and Ghostscript)' \
  'libtiff (in Tesseract and Ghostscript)' 'libjpeg-turbo (in Tesseract and qpdf)' 'zlib (in Tesseract, qpdf and Ghostscript)'; do
  pat=$(printf '%s' "$row" | sed 's/[()]/\\&/g')
  line=$(grep -E "^$pat \| [0-9][0-9.]* \| https://[^ |]+ \| sha256:[0-9a-f]{64} \| [0-9]{4}-[0-9]{2}-[0-9]{2}$" "$sb" || true)
  [ -n "$line" ] || fail "$sb does not list $row with its version, source URL, SHA-256 and date checked"
  sum=$(printf '%s' "$line" | sed -n 's/.*| sha256:\([0-9a-f]*\) |.*/\1/p')
  ver=$(printf '%s' "$line" | awk -F' [|] ' '{print $2}')
  grep -Eq "^\| $pat \| $(printf '%s' "$ver" | sed 's/[.]/\\./g') \| .* \| $sum \|$" "$d/SOURCE.md" \
    || fail "$sb and SOURCE.md disagree on $row"
done
# The libraries Ghostscript builds from its own archive, and the two OpenJPEG patches.
for row in 'FreeType' 'OpenJPEG' 'jbig2dec' 'Little CMS lcms2mt' 'IJG JPEG library'; do
  grep -Eq "^$row \(in Ghostscript, from the Ghostscript archive[^|]*\) \| [0-9][0-9a-z.]* \| https://[^ |]+ \| sha256:[0-9a-f]{64} \| [0-9]{4}-[0-9]{2}-[0-9]{2}$" "$sb" \
    || fail "$sb does not list Ghostscript's $row"
done
[ "$(grep -Ec '^OpenJPEG patch openjpeg-[0-9a-f]{8}-[a-z0-9-]+\.patch \| upstream commit \| https://github\.com/uclouvain/openjpeg/commit/[0-9a-f]{40}\.patch \| sha256:[0-9a-f]{64} \| [0-9]{4}-[0-9]{2}-[0-9]{2}$' "$sb")" -eq 2 ] \
  || fail "$sb does not list the two OpenJPEG patches"
grep -Eq '^Stirling-PDF \(stirling\.jar\) \| v[0-9][0-9.]* \| https://github\.com/Stirling-Tools/Stirling-PDF/tree/[0-9a-f]{40} \| git:[0-9a-f]{40} \| [0-9]{4}-[0-9]{2}-[0-9]{2}$' "$sb" \
  || fail "$sb does not list Stirling-PDF"
grep -Eq '^raio-serverd, .* \| [^|]+ \| https://github\.com/CharitonMedia/togavsu-pdf/tree/[0-9a-f]{40} \| git:[0-9a-f]{40} \| [0-9]{4}-[0-9]{2}-[0-9]{2}$' "$sb" \
  || fail "$sb does not list this repository's own programs"
if [ -n "$1" ]; then
  grep -Fq "| git:$1 |" "$sb" || fail "$sb does not name the expected commit"
fi
sed -n 's/^\([^#|][^|]*\) | \([^|]*\) | .* | \([0-9-]*\)$/source-built: \1 \2 (checked \3)/p' "$sb"

echo "== versions"
v=$("$P/jre/bin/java" -version 2>&1 | head -1); echo "java: $v"; want "$v" '"25\.0\.5\.1"' "Temurin JRE"
v=$("$P/mcp/node/bin/node" --version); echo "node: $v"; want "$v" '^v24\.24\.0$' "Node runtime"
[ ! -e "$P/mcp/node/bin/npm" ] || fail "npm is in the runtime"
v=$("$P/typst/typst" --version); echo "typst: $v"; want "$v" '^typst 0\.15\.1( |$)' "Typst"
[ -f "$P/typst/packages/preview/cmarker/0.1.10/plugin.wasm" ] || fail "the cmarker Typst package formbook imports is missing"
v=$("$P/ocr/ocrmypdf" --version 2>&1); echo "ocrmypdf: $v"; want "$v" '^17\.8\.0$' "OCRmyPDF"
grep -Fq "| ocrmypdf | $v |" "$d/SOURCE.md" || fail "SOURCE.md does not list OCRmyPDF $v"
v=$("$P/ocr/python/bin/python3" -I -B --version 2>&1); echo "ocr python: $v"; want "$v" '^Python 3\.14\.' "the OCRmyPDF venv's Python"
[ ! -e "$P/ocr/python/bin/pip" ] && [ ! -e "$P/ocr/python/bin/pip3" ] || fail "pip is in the OCRmyPDF venv"
if "$P/ocr/python/bin/python3" -I -B -c 'import pip' 2>/dev/null; then fail "pip is importable in the OCRmyPDF venv"; fi
# Ghostscript, qpdf and Tesseract: the payload's own files, at the versions SOURCE.md names
# (which the image build took from raio/installer/PINS.linux-x64.env).
pinned() { sed -n "s/^| $1 | \([0-9][0-9.]*\) | .*/\1/p" "$d/SOURCE.md"; }
v=$("$P/ocr/gs/bin/gs" --version); echo "gs: $v"
[ -n "$v" ] && [ "$v" = "$(pinned Ghostscript)" ] || fail "gs is '$v'; SOURCE.md names Ghostscript '$(pinned Ghostscript)'"
v=$("$P/ocr/qpdf/bin/qpdf" --version | sed -n '1s/^qpdf version //p'); echo "qpdf: $v"
[ -n "$v" ] && [ "$v" = "$(pinned qpdf)" ] || fail "qpdf is '$v'; SOURCE.md names qpdf '$(pinned qpdf)'"
v=$("$P/ocr/tesseract/bin/tesseract" --version 2>&1 | sed -n '1s/^tesseract //p'); echo "tesseract: $v"
[ -n "$v" ] && [ "$v" = "$(pinned Tesseract)" ] || fail "tesseract is '$v'; SOURCE.md names Tesseract '$(pinned Tesseract)'"
# Ghostscript is built against the pinned zlib, libpng and libtiff: the binary carries their
# version strings, and no other version of them.
gs_has_only() {
  found=$(grep -a -o -E -- "$2" "$P/ocr/gs/bin/gs" | sort -u)
  want_v=$(sed -n "s/^$1 ([^|]*) | \([0-9][0-9.]*\) | .*/\1/p" "$sb")
  [ -n "$want_v" ] || fail "$sb names no version for $1"
  [ "$found" = "$(printf "$3" "$want_v")" ] || fail "gs should carry only $1 $want_v, found: ${found:-nothing}"
  echo "gs is built with $1 $want_v"
}
gs_has_only zlib ' deflate [0-9][0-9.]* Copyright' ' deflate %s Copyright'
gs_has_only libpng ' libpng version [0-9][0-9.]*' ' libpng version %s'
gs_has_only libtiff 'LIBTIFF, Version [0-9][0-9.]*' 'LIBTIFF, Version %s'
[ "$v" != "5.4.0" ] || fail "Tesseract 5.4.0 is the release OCRmyPDF refuses"
"$P/ocr/tesseract/bin/tesseract" --version 2>&1 | grep -Ei 'libarchive|libcurl' && fail "tesseract was built with libarchive or libcurl"
for tool in ocr/gs/bin/gs ocr/qpdf/bin/qpdf ocr/tesseract/bin/tesseract; do
  if [ -L "$P/$tool" ] || [ ! -f "$P/$tool" ]; then fail "$tool is not a regular file in the payload"; fi
  # Only glibc's own libraries: nothing an Ubuntu package would have to supply.
  needed=$(ldd "$P/$tool" | awk '{print $1}' | grep -Ev '^(linux-vdso\.so\.1|libc\.so\.6|libm\.so\.6|libpthread\.so\.0|libdl\.so\.2|librt\.so\.1|libgcc_s\.so\.1|/lib64/ld-linux-x86-64\.so\.2)$' || true)
  [ -z "$needed" ] || fail "$tool needs shared libraries outside glibc: $needed"
done
for tool in gs qpdf tesseract; do
  if command -v "$tool" >/dev/null 2>&1; then fail "$tool is on PATH outside the payload ($(command -v "$tool"))"; fi
done
[ ! -e /usr/share/ghostscript ] && [ ! -e /usr/share/tesseract-ocr ] || fail "a packaged Ghostscript or Tesseract folder is in the image"
echo "== libxml2, libarchive and libcurl are gone"
# Outside the OCRmyPDF venv: its lxml wheel has its own libxml2 linked in, which is not a
# system library. lxml 6.2.0 and later build it with backported security fixes and still
# report the unpatched version number, so the check is on lxml's version.
found=$(find / -xdev -path "$P/ocr/python" -prune -o \( -name 'libxml2*' -o -name 'libarchive*' -o -name 'libcurl*' \) -print 2>/dev/null || true)
[ -z "$found" ] || fail "the image carries: $found"
"$P/ocr/python/bin/python3" -I -B -c 'from lxml import etree; print("lxml:", ".".join(map(str, etree.LXML_VERSION[:3])), "with libxml2", ".".join(map(str, etree.LIBXML_VERSION)), "inside the wheel"); assert etree.LXML_VERSION[:3] >= (6, 2, 0)' \
  || fail "lxml is older than 6.2.0, the first release whose wheels have the libxml2 security fixes"
found=$(grep -E '^\| (libxml2|libarchive|libcurl)' "$d/SOURCE.md" || true)
[ -z "$found" ] || fail "SOURCE.md lists an Ubuntu package: $found"
TESSDATA_PREFIX="$P/ocr/tesseract/share/tessdata" "$P/ocr/tesseract/bin/tesseract" --list-langs 2>&1 | grep -qx eng || fail "tesseract has no eng language data"
[ -f "$P/engine/stirling.jar" ] || fail "stirling.jar is missing"
[ -s "$P/rules/data/packs.manifest.json" ] && [ -s "$P/rules/data/missouri-efiling.json" ] || fail "the bundled court packs are missing from $P/rules/data"
grep -q '^platform=linux-x64$' "$P/engine/stirling.jar.source" || fail "stirling.jar is not the linux-x64 build"
echo "stirling: $(tr '\n' ' ' < "$P/engine/stirling.jar.source")"

echo "== MCP bundle"
"$P/mcp/node/bin/node" --check "$P/mcp/app/index.mjs" || fail "the MCP bundle does not parse"
"$P/mcp/node/bin/node" -e 'require(process.argv[1]); console.log("@napi-rs/canvas loads")' "$P/mcp/node_modules/@napi-rs/canvas" \
  || fail "the MCP bundle's canvas native package does not load"
for a in cmaps standard_fonts wasm; do [ -d "$P/mcp/pdfjs/$a" ] || fail "pdf.js $a assets are missing"; done

echo "== OCR"
w=$(mktemp -d)
cat > "$w/page.typ" <<'TYP'
#set page(paper: "us-letter", margin: 1in)
#set text(font: "Liberation Serif", size: 20pt)
Sample v. Placeholder, Case 2026-0001

Testcounty Circuit Court. Exhibit page for the Togavsu image check.
TYP
"$P/typst/typst" compile --font-path "$P/formbook/fonts" "$w/page.typ" "$w/text.pdf"
# An image-only copy of the page, as a scanner would make it.
"$P/ocr/gs/bin/gs" -q -dSAFER -dBATCH -dNOPAUSE -sDEVICE=pdfimage24 -r200 -o "$w/scan.pdf" "$w/text.pdf"
pytext() { "$P/ocr/python/bin/python3" -I -B -c 'import sys; from pdfminer.high_level import extract_text; print(extract_text(sys.argv[1]))' "$1"; }
pytext "$w/scan.pdf" | grep -q Placeholder && fail "the scanned page already has text"
# Default OCRmyPDF run (PDF/A output through Ghostscript).
"$P/ocr/ocrmypdf" --language eng "$w/scan.pdf" "$w/ocr.pdf"
pytext "$w/ocr.pdf" | grep -q Placeholder || fail "OCRmyPDF output has no recognized text"
"$P/ocr/qpdf/bin/qpdf" --check "$w/ocr.pdf" >/dev/null || fail "qpdf rejects the OCR output"
# RaioPDF's OCR progress wrapper, as the PathOps OCR lane runs it.
"$P/ocr/raiopdf-ocr-progress" --mode force --language eng "$w/scan.pdf" "$w/wrapped.pdf" 2> "$w/progress.log" \
  || { cat "$w/progress.log" >&2; fail "the OCR progress wrapper failed"; }
pytext "$w/wrapped.pdf" | grep -q Placeholder || fail "the OCR progress wrapper's output has no recognized text"
grep -q '{' "$w/progress.log" || fail "the OCR progress wrapper wrote no progress records"
# PDF/A resources RaioPDF's PDF/A conversion copies next to the input.
[ -s "$P/ocr/gs/lib/PDFA_def.ps" ] && [ -s "$P/ocr/gs/iccprofiles/srgb.icc" ] || fail "Ghostscript PDF/A resources are missing"
rm -rf "$w"
echo "image tools check passed"
INNER
