# Image scan

PRD section 10: the image has no CRITICAL finding, with or without a fixed version (the marketplace rejects one). Every HIGH finding with a fixed version is fixed before a release. HIGH findings with no fix yet are listed here with package, CVE and status, so Patrick sees them before publishing.

## Scan of Dec 25 2026 (1.0.3)

- Image: the module image (the Dockerfile's default target) and its `runtime-base` target, built on a GitHub-hosted runner from this change. For comparison the same job built and scanned the `v1.0.2` tag the same day.
- Scanner: Trivy 0.77.0 (`aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36`), `trivy image --scanners vuln --severity HIGH,CRITICAL`.
- Base: Debian 13.8 (trixie), `apt-get upgrade` at build time.

| Module image | 1.0.2 | 1.0.3 |
| --- | --- | --- |
| CRITICAL | 1 | 0 |
| HIGH | 118 | 78 |
| HIGH or CRITICAL with a fixed version | 0 | 0 |
| Size, compressed (`docker save`) | 527.8 MB | 486.7 MB |
| Size, files on disk (`du -sx /` in a container) | 1.10 GB | 986 MB |
| Debian packages installed | 187 | 101 |

Every finding in both images is in a Debian package. The Java libraries in `stirling.jar`, the Python packages and the Node packages have none.

### What changed in 1.0.3

The marketplace rejected 1.0.2 for CVE-2026-6653 (CRITICAL) in Debian's libxml2. Debian 13 has no fixed version. libxml2 was in the image only because Debian's `tesseract-ocr` needs libarchive, and libarchive needs libxml2.

Ghostscript, qpdf and Tesseract no longer come from Debian. A build stage builds them from RaioPDF's pinned source archives with RaioPDF's own script (`raio/installer/assemble-linux-x64.sh --native-ocr-tools`). Tesseract is built without libarchive and without libcurl. Each program is one binary that needs only glibc. The image no longer has the Debian packages `libxml2`, `libarchive13t64` and `libcurl4t64`, or the CUPS, X11, Kerberos and libtiff packages that Debian's Ghostscript and Tesseract brought. The build stops if any package named libxml2, libarchive or libcurl is installed, and `scripts/ci/image-tools-check.sh` checks the same on the built image.

The 40 HIGH findings that left the count were in libxml2 (6), tesseract-ocr and libtesseract5 (12), the Kerberos libraries (12), libcups2t64 (3), libcurl4t64 (2), the X11 libraries (4) and libtiff6 (1). CI now fails on any CRITICAL finding, fixed or not (`scripts/ci/trivy-critical.sh`).

### Libraries Trivy can't see

Trivy reads package lists. It does not see a library linked into a binary, so a clean Trivy result says nothing about the code inside the three source-built programs. Their pins (`raio/installer/PINS.linux-x64.env`) were checked by hand on Dec 25 2026 and moved to releases with the known fixes.

What was checked for each: the project's release list for the newest release; the Debian security tracker's list of CVEs for the source package; the project's GitHub security advisories (Tesseract, qpdf and libpng publish them; zlib, libjpeg-turbo and Leptonica have none); and the changelog or release notes between the old pin and the new one. Each SHA-256 was computed from the real download and matched against the publisher's checksum where one is posted (Ghostscript's SHA512SUMS, qpdf's `.sha256`, and the GitHub release asset digests of Leptonica, libjpeg-turbo and zlib).

| Component | Was | Now | SHA-256 of the pinned archive | Fixes picked up |
| --- | --- | --- | --- | --- |
| Tesseract | 5.5.1 | 5.5.6 | `0344a7f4dee60cb59aa3898537db71e704657e7ed5d1ab3d4abf21f15c8a6cdd` | CVE-2026-73066, CVE-2026-73067 (5.5.3); CVE-2026-88047 to CVE-2026-88054 and CVE-2026-119338 to CVE-2026-119341 (5.5.4); nine advisories with no CVE id (5.5.5); more crash fixes (5.5.6). Not 5.4.0, which OCRmyPDF refuses. |
| Leptonica | 1.84.1 | 1.87.0 | `c73363397f96eb1295602bf44d708a994ad42046c791bf03ea0505d829bdb6a7` | No published advisory found against 1.84.1; moved to the newest release. |
| libpng | 1.6.43 | 1.6.59 | `d80dd2a38a37f803cb9b6ac7b14bd6e74ddc3b654780a8380bdf93523fdb4389` | CVE-2025-28162, CVE-2025-28164 (1.6.47); CVE-2025-64505, CVE-2025-64506, CVE-2025-64720, CVE-2025-65018 (1.6.51); CVE-2025-66293 (1.6.52); CVE-2026-22695, CVE-2026-22801 (1.6.54); CVE-2026-25646 (1.6.55); CVE-2026-33416, CVE-2026-33636 (1.6.56); CVE-2026-34757 (1.6.57); CVE-2026-46675 (1.6.59). |
| libtiff | 4.6.0 | 4.7.2 | `672bd7d10aee4606171afb864f3570b83340f6a33e2c186dc0512f7145ffdf6a` | The fixes in 4.7.0 and 4.7.1 (CVE-2024-13978, CVE-2025-9900, CVE-2026-4775 among them); CVE-2026-12912, CVE-2026-52490, CVE-2026-52491 (4.7.2). |
| libjpeg-turbo | 3.0.4 | 3.2.2 | `6d47c2b56790451c118a7a5d6a905c7a0f0ca51ba7adeaf5321f576d95ed385a` | No CVE found against the libjpeg API in 3.0.4. 3.2.1 and 3.2.2 fix buffer overruns in decompression. CVE-2026-75466 is in 3.2.0 only. |
| zlib | 1.3.1 | 1.4 | `02dd159783677a749c04adbdd02b55b8a2bcc7e054f51b76b549199a916ad584` | CVE-2026-27171 (1.3.2); CVE-2026-85091 and CVE-2026-4738 (1.4). |
| Ghostscript | 10.07.1 | 10.08.1 | `d0fd005b1c4bdefdc7f4810c944854475579cd0d64dfdb4aca45203d8744eca8` | CVE-2026-39919, CVE-2026-101258, CVE-2026-103226, CVE-2026-110133, CVE-2026-112922, CVE-2026-125396 (10.08.0). 10.08.1 is the newest release. Debian's package was 10.05.1. |
| qpdf | 12.3.2 | 12.4.4 | `a01a144904e591f075ffb9e9e559efb52996279badd88ac46d662d3bbc5e36ef` | CVE-2026-147285 (12.4.3) and the advisories fixed in 12.4.1, 12.4.3 and 12.4.4, one of them a critical use after free fixed in 12.4.4. Debian's package was 12.2.0. |

The English language data (tessdata_fast 4.1.0) is unchanged. The macOS pins are unchanged.

Known and not fixed in these pins:

- **libpng 1.6.59:** CVE-2026-3713 is open and is in the `pnm2png` tool, which is not built into anything here. CVE-2026-40930 (APNG in push mode) is fixed only in the unreleased 1.8.0.
- **libtiff 4.7.2:** CVE-2026-52492 is open and is in the `rgb2ycbcr` tool, which is not built into anything here.
- **Ghostscript's own copies.** Ghostscript builds the libraries shipped inside its source archive, not the pins above. 10.08.1 carries libpng 1.6.58 (without the fix for CVE-2026-46675), libtiff 4.7.0 (without the 4.7.1 and 4.7.2 fixes), zlib 1.3.2 (without the 1.4 fixes), OpenJPEG 2.5.4 (CVE-2026-107080 is open upstream; CVE-2026-6192 is in the encoder), FreeType 2.15.0, jbig2dec 0.21, Little CMS and the IJG JPEG library. Artifex ships these as part of each Ghostscript release, and this change does not patch them. They move when the Ghostscript pin moves. We did not test whether Ghostscript reaches the affected code when it reads a PDF.
- **libxml2 inside the lxml wheel.** OCRmyPDF's Python package lxml has its own libxml2 and libxslt linked in. This is not Debian's library, it was in 1.0.2 too, and Trivy does not see it. 1.0.2 had lxml 6.1.1, with libxml2 2.14.6 as released. 1.0.3 moves to lxml 6.2.1 (`scripts/image/ocrmypdf-requirements.txt`). Its wheels build libxml2 2.14.6 and libxslt 1.1.43 with lxml's backported security fixes (`libxml2-2.14.6-backport1.patch` and `libxslt-1.1.43-backport1.patch` in lxml's source, eight libxml2 fixes), and lxml 6.2.0 and 6.2.1 fix three advisories in lxml's own parser (GHSA-23p9-v872-36p9, GHSA-59qx-3jjv-x996, GHSA-27mw-m39x-fm32). The image tools check still prints 2.14.6 for the libxml2 version, because the patches don't change the number; don't read it as unpatched. CVE-2026-6653 covers libxml2 2.9.11 to 2.11.0, so 2.14.6 was never inside it. lxml's patch does not name CVE ids, so we did not match it against each libxml2 CVE fixed in 2.15.2 to 2.15.4, and several libxml2 CVEs have no upstream fix yet.

### No fix yet: Debian packages

Debian 13 has no fixed version for any of these yet (Trivy status `affected`; perl-base's is `fix_deferred`). `apt-get upgrade` at build picks up each fix when Debian ships it. They come with the base system (util-linux, glibc, ncurses, perl-base, dpkg, systemd libraries) and with Python and fontconfig (expat, sqlite).

| Package | Installed | CVE | Severity | Fixed version |
| --- | --- | --- | --- | --- |
| bsdutils | 1:2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| bsdutils | 1:2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| bsdutils | 1:2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| bsdutils | 1:2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| dpkg | 1.22.22 | CVE-2026-91094 | HIGH | no fix yet |
| libacl1 | 2.3.2-2+b1 | CVE-2026-54369 | HIGH | no fix yet |
| libblkid1 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| libblkid1 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| libblkid1 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| libblkid1 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| libc-bin | 2.41-12+deb13u6 | CVE-2026-146838 | HIGH | no fix yet |
| libc6 | 2.41-12+deb13u6 | CVE-2026-146838 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-113351 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-115506 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-117610 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-118370 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-137992 | HIGH | no fix yet |
| liblastlog2-2 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| liblastlog2-2 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| liblastlog2-2 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| liblastlog2-2 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| libmount1 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| libmount1 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| libmount1 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| libmount1 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| libncursesw6 | 6.5+20250216-2 | CVE-2025-69720 | HIGH | no fix yet |
| libpython3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-15308 | HIGH | no fix yet |
| libpython3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-19445 | HIGH | no fix yet |
| libpython3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-19553 | HIGH | no fix yet |
| libpython3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-7210 | HIGH | no fix yet |
| libpython3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-82049 | HIGH | no fix yet |
| libpython3.13-stdlib | 3.13.5-2+deb13u5 | CVE-2026-15308 | HIGH | no fix yet |
| libpython3.13-stdlib | 3.13.5-2+deb13u5 | CVE-2026-19445 | HIGH | no fix yet |
| libpython3.13-stdlib | 3.13.5-2+deb13u5 | CVE-2026-19553 | HIGH | no fix yet |
| libpython3.13-stdlib | 3.13.5-2+deb13u5 | CVE-2026-7210 | HIGH | no fix yet |
| libpython3.13-stdlib | 3.13.5-2+deb13u5 | CVE-2026-82049 | HIGH | no fix yet |
| libsmartcols1 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| libsmartcols1 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| libsmartcols1 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| libsmartcols1 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-119373 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-119374 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-119379 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-119586 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-154739 | HIGH | no fix yet |
| libsqlite3-0 | 3.46.1-7+deb13u2 | CVE-2026-154740 | HIGH | no fix yet |
| libsystemd0 | 257.13-1~deb13u1 | CVE-2026-16742 | HIGH | no fix yet |
| libtinfo6 | 6.5+20250216-2 | CVE-2025-69720 | HIGH | no fix yet |
| libudev1 | 257.13-1~deb13u1 | CVE-2026-16742 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| login | 1:4.16.0-2+really2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| login | 1:4.16.0-2+really2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| login | 1:4.16.0-2+really2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| login | 1:4.16.0-2+really2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| mount | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| mount | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| mount | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| mount | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| ncurses-base | 6.5+20250216-2 | CVE-2025-69720 | HIGH | no fix yet |
| ncurses-bin | 6.5+20250216-2 | CVE-2025-69720 | HIGH | no fix yet |
| perl-base | 5.40.1-6+deb13u1 | CVE-2026-9538 | HIGH | no fix yet (Debian: fix deferred) |
| python3.13 | 3.13.5-2+deb13u5 | CVE-2026-15308 | HIGH | no fix yet |
| python3.13 | 3.13.5-2+deb13u5 | CVE-2026-19445 | HIGH | no fix yet |
| python3.13 | 3.13.5-2+deb13u5 | CVE-2026-19553 | HIGH | no fix yet |
| python3.13 | 3.13.5-2+deb13u5 | CVE-2026-7210 | HIGH | no fix yet |
| python3.13 | 3.13.5-2+deb13u5 | CVE-2026-82049 | HIGH | no fix yet |
| python3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-15308 | HIGH | no fix yet |
| python3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-19445 | HIGH | no fix yet |
| python3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-19553 | HIGH | no fix yet |
| python3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-7210 | HIGH | no fix yet |
| python3.13-minimal | 3.13.5-2+deb13u5 | CVE-2026-82049 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |

## Earlier scans

The first scan, on Dec 18 2026, was of the `runtime-base` target with Debian's Ghostscript, qpdf and Tesseract: 106 HIGH and 1 CRITICAL in Debian packages (the CRITICAL was libxml2's CVE-2026-6653), 28 HIGH and 3 CRITICAL in Java libraries, and 30 fixable findings in Python packages. The history of this file has its full list.

### Fixed Dec 18 2026: Python packages

The first scan found 30 fixable findings in the OCRmyPDF venv: pillow 12.3.0 (5 CRITICAL, 24 HIGH, fixed in 13.0.0) and cryptography 49.0.0 (CVE-2026-69247, fixed in 50.0.0). The image now installs pillow 13.0.0 and cryptography 50.0.0 (`scripts/image/ocrmypdf-requirements.txt`, RaioPDF's list with those two updated), and the image tools check passes with them: OCRmyPDF 17.8.0 makes the scanned test page searchable and writes PDF/A.

### Fixed Dec 19 2026: Java libraries in stirling.jar

The Dec 18 scan found 31 fixable findings (28 HIGH, 3 CRITICAL) in 13 Java libraries inside `stirling.jar`. They came from Stirling-PDF v2.14.0's own dependency versions. The engine is still built from v2.14.0 with RaioPDF's scripts, unchanged, and `raio/engine/dependency-overrides.gradle` now raises each of these libraries to a fixed release in the Gradle build (`engine/build.sh` passes it with `--init-script`). Libraries Spring Boot manages move as a family through Spring Boot's version properties; the rest move by a dependency rule. The JAR's `.source` file records the overrides' SHA-256.

| Library (in stirling.jar) | Was | Now | CVEs |
| --- | --- | --- | --- |
| org.springframework:spring-webmvc, spring-expression (all Spring Framework modules) | 7.0.7 | 7.0.9 | CVE-2026-47884 (CRITICAL), CVE-2026-47890 (CRITICAL), CVE-2026-41842, CVE-2026-41845, CVE-2026-41850 |
| org.eclipse.jetty:jetty-security (all Jetty 12.1 modules) | 12.1.8 | 12.1.10 | CVE-2026-10050 |
| io.micrometer:micrometer-core (all Micrometer 1.16 modules) | 1.16.5 | 1.16.6 | CVE-2026-40983, CVE-2026-40984 |
| com.fasterxml.jackson.core:jackson-core, jackson-databind (Jackson 2 BOM) | 2.21.2 | 2.21.7 | CVE-2026-68494, CVE-2026-89407, CVE-2026-89425, CVE-2026-54512, CVE-2026-54513, CVE-2026-68497, CVE-2026-91776, CVE-2026-91777 |
| tools.jackson.core:jackson-core, jackson-databind (Jackson 3 BOM) | 3.1.2 | 3.1.7 | the same eight CVEs |
| org.bouncycastle:bcprov-jdk18on (with bcpkix and bcutil) | 1.84 | 1.85 | CVE-2026-8763 (CRITICAL), CVE-2026-13506 |
| com.google.guava:guava | 33.6.0-jre | 33.7.2-jre | CVE-2026-102554 |
| com.github.junrar:junrar | 7.5.10 | 7.6.1 | CVE-2026-97370 |
| org.jsoup:jsoup | 1.15.4 | 1.23.2 | CVE-2026-75140 |
| org.verapdf:validation-model | 1.28.2 | 1.30.2 | CVE-2026-54078, CVE-2026-54079 |

Why not a newer Stirling-PDF tag: v2.14.1 to v2.14.3 change none of these libraries (only PDFBox and JPDFium). v3.3.0 and later remove the edit-text endpoint and the PDF-to-JSON text editor that RaioPDF's edit text tool and its live engine check use. v3.0.0 to v3.2.2 are a major release that rewrites several routes RaioPDF calls (auto-redact, stamp, OCR, PDF/A, metadata) and would still need Guava, junrar and jsoup raised. The PRD pins v2.14.0.

Checked: the JAR builds from the unchanged v2.14.0 source with these versions; RaioPDF's `engine/verify-live.sh` passes (merge, split, rotate, remove, rearrange, edit-text with image passthrough); and basic-info, update-metadata, add-stamp, sanitize-pdf, auto-redact, the PDF-to-JSON text editor both ways and repair all answer 200 with no class-loading errors. CI's Trivy step now fails on any fixable HIGH or CRITICAL finding in a Java library.

## How to scan again

On a machine with Docker, from a checkout of this repository:

```sh
docker buildx build --load -t claude-pdf-module:scan .
TRIVY_IMAGE=aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 \
  bash scripts/ci/trivy-critical.sh claude-pdf-module:scan
docker run --rm --name claude-pdf-trivy-scan -v /var/run/docker.sock:/var/run/docker.sock \
  aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 \
  image --scanners vuln --severity HIGH,CRITICAL claude-pdf-module:scan
```

CI does this on every run: `scripts/ci/trivy-critical.sh` fails on any CRITICAL finding, and `scripts/ci/trivy-fixable.sh` lists the fixable findings and fails on any in a Java library.

When a pin in `raio/installer/PINS.linux-x64.env` moves, and before each release, check the source-built programs and libraries by hand as described under "Libraries Trivy can't see", and update the table there.
