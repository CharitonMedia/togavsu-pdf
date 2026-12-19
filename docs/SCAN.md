# Image scan

PRD section 10: every HIGH or CRITICAL finding with a fixed version is fixed before a release; findings with no fix yet are listed here with package, CVE and status, so Patrick sees them before publishing.

## Scan of Dec 18 2026

- Image: the `runtime-base` target of `claude/pdf-image`, built on LawLab and scanned at commit 0660d38 (`sha256:2bcc4bdf64f0656c13ebd2bf368c8a7a2f309fd095d2a702c77abf0d936723a7`) and again at 4d160fc (`sha256:accc846e02746e74a17ba77ad13176bee68a20067592608bcc34831420ed30fc`), with the same findings. Size: 495 MB compressed (`docker save`), 1.57 GB on disk. It is the module image without the three parts that other slices are still building: the Go server `pdf`, `raio-serverd` and the module UI build. Those add one static Go binary, one Rust binary and static web files; scan the full image again when they land (CI does it on every run once they are on the branch).
- Scanner: Trivy 0.77.0 (`aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36`), `trivy image --scanners vuln --severity HIGH,CRITICAL`.
- Base: Debian 13.8 (trixie), `apt-get upgrade` at build time.

| Where | HIGH | CRITICAL | With a fixed version |
| --- | --- | --- | --- |
| Debian packages | 106 | 1 | 0 |
| Java libraries inside `stirling.jar` | 28 | 3 | **31** |
| Python packages (OCRmyPDF venv) | 0 | 0 | 0 |
| Node packages (MCP bundle) | 0 | 0 | 0 |

### What was fixed

The first scan found 30 fixable findings in the OCRmyPDF venv: pillow 12.3.0 (5 CRITICAL, 24 HIGH, fixed in 13.0.0) and cryptography 49.0.0 (CVE-2026-69247, fixed in 50.0.0). The image now installs pillow 13.0.0 and cryptography 50.0.0 (`scripts/image/ocrmypdf-requirements.txt`, RaioPDF's list with those two updated), and the image tools check passes with them: OCRmyPDF 17.8.0 makes the scanned test page searchable and writes PDF/A.

### Still open before a release: fixable Java libraries in stirling.jar

These come from Stirling-PDF v2.14.0's own dependency versions, built unchanged by RaioPDF's `engine/vendor.sh` and `engine/build.sh`. Fixing them means changing the Stirling build: a newer Stirling-PDF tag, or a dependency override added to RaioPDF's engine patches (`raio/engine/patches/`, with its pinned file hashes and a `verify-live.sh` check, per RaioPDF's ADR 0003). Either is a change to `raio/engine`, so it is left for the integration slice and Patrick's call; this branch doesn't change it. The release is blocked on this list until it is empty.

| Library (in stirling.jar) | Installed | CVE | Severity | Fixed version |
| --- | --- | --- | --- | --- |
| com.fasterxml.jackson.core:jackson-core | 2.21.2 | CVE-2026-68494 | HIGH | 2.18.8, 2.21.4 |
| com.fasterxml.jackson.core:jackson-core | 2.21.2 | CVE-2026-89407 | HIGH | 2.18.11, 2.21.7, 2.22.3 |
| com.fasterxml.jackson.core:jackson-core | 2.21.2 | CVE-2026-89425 | HIGH | 2.21.7, 2.22.3, 2.18.11 |
| com.fasterxml.jackson.core:jackson-databind | 2.21.2 | CVE-2026-54512 | HIGH | 2.18.8, 3.1.4, 2.21.4 |
| com.fasterxml.jackson.core:jackson-databind | 2.21.2 | CVE-2026-54513 | HIGH | 2.18.8, 2.21.4, 3.1.4 |
| com.fasterxml.jackson.core:jackson-databind | 2.21.2 | CVE-2026-68497 | HIGH | 2.18.10, 2.21.6, 2.22.2 |
| com.fasterxml.jackson.core:jackson-databind | 2.21.2 | CVE-2026-91776 | HIGH | 2.18.11, 2.21.7, 2.22.3 |
| com.fasterxml.jackson.core:jackson-databind | 2.21.2 | CVE-2026-91777 | HIGH | 2.21.7, 2.18.11, 2.22.3 |
| com.github.junrar:junrar | 7.5.10 | CVE-2026-97370 | HIGH | 7.6.1 |
| com.google.guava:guava | 33.6.0-jre | CVE-2026-102554 | HIGH | 33.7.2-android |
| io.micrometer:micrometer-core | 1.16.5 | CVE-2026-40983 | HIGH | 1.16.6, 1.15.12 |
| io.micrometer:micrometer-core | 1.16.5 | CVE-2026-40984 | HIGH | 1.16.6, 1.15.12 |
| org.bouncycastle:bcprov-jdk18on | 1.84 | CVE-2026-13506 | HIGH | 1.85 |
| org.bouncycastle:bcprov-jdk18on | 1.84 | CVE-2026-8763 | CRITICAL | 1.85 |
| org.eclipse.jetty:jetty-security | 12.1.8 | CVE-2026-10050 | HIGH | 9.4.63, 10.0.31, 11.0.31, 12.0.36, 12.1.10 |
| org.jsoup:jsoup | 1.15.4 | CVE-2026-75140 | HIGH | 1.23.2 |
| org.springframework:spring-expression | 7.0.7 | CVE-2026-41850 | HIGH | 7.0.8, 6.2.19 |
| org.springframework:spring-webmvc | 7.0.7 | CVE-2026-41842 | HIGH | 7.0.8, 6.2.19 |
| org.springframework:spring-webmvc | 7.0.7 | CVE-2026-41845 | HIGH | 7.0.8, 6.2.19 |
| org.springframework:spring-webmvc | 7.0.7 | CVE-2026-47884 | CRITICAL | 7.0.9 |
| org.springframework:spring-webmvc | 7.0.7 | CVE-2026-47890 | CRITICAL | 7.0.9 |
| org.verapdf:validation-model | 1.28.2 | CVE-2026-54078 | HIGH | 1.30.2, 1.31.71 |
| org.verapdf:validation-model | 1.28.2 | CVE-2026-54079 | HIGH | 1.30.2, 1.31.71 |
| tools.jackson.core:jackson-core | 3.1.2 | CVE-2026-68494 | HIGH | 3.1.4 |
| tools.jackson.core:jackson-core | 3.1.2 | CVE-2026-89407 | HIGH | 3.1.7, 3.2.2 |
| tools.jackson.core:jackson-core | 3.1.2 | CVE-2026-89425 | HIGH | 3.1.7, 3.2.3 |
| tools.jackson.core:jackson-databind | 3.1.2 | CVE-2026-54512 | HIGH | 3.1.4 |
| tools.jackson.core:jackson-databind | 3.1.2 | CVE-2026-54513 | HIGH | 3.1.4 |
| tools.jackson.core:jackson-databind | 3.1.2 | CVE-2026-68497 | HIGH | 3.2.2, 3.1.6 |
| tools.jackson.core:jackson-databind | 3.1.2 | CVE-2026-91776 | HIGH | 3.1.7, 3.2.3 |
| tools.jackson.core:jackson-databind | 3.1.2 | CVE-2026-91777 | HIGH | 3.1.7, 3.2.3 |

The engine listens on 127.0.0.1 only behind raio-serverd's token proxy, and the module container has no network (`network: []`), which limits who can reach these libraries; it does not make them fixed.

### No fix yet: Debian packages

Debian 13 has no fixed version for any of these yet (Trivy status `affected`; perl-base's is `fix_deferred`). `apt-get upgrade` at build picks up each fix when Debian ships it. Most come with the base system (util-linux, ncurses, perl-base, dpkg, systemd libraries) or as dependencies of Ghostscript (CUPS, X11, expat, libtiff), Tesseract (libcurl, Kerberos, libxml2, sqlite) and Python.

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
| libcups2t64 | 2.4.10-3+deb13u2 | CVE-2026-34980 | HIGH | no fix yet |
| libcups2t64 | 2.4.10-3+deb13u2 | CVE-2026-34990 | HIGH | no fix yet |
| libcups2t64 | 2.4.10-3+deb13u2 | CVE-2026-55453 | HIGH | no fix yet |
| libcurl4t64 | 8.14.1-2+deb13u7 | CVE-2026-12064 | HIGH | no fix yet |
| libcurl4t64 | 8.14.1-2+deb13u7 | CVE-2026-8458 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-113351 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-115506 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-117610 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-118370 | HIGH | no fix yet |
| libexpat1 | 2.9.0-1~deb13u1 | CVE-2026-137992 | HIGH | no fix yet |
| libfontenc1 | 1:1.1.8-1+b2 | CVE-2026-109908 | HIGH | no fix yet |
| libgssapi-krb5-2 | 1.21.3-5+deb13u2 | CVE-2026-137717 | HIGH | no fix yet |
| libk5crypto3 | 1.21.3-5+deb13u2 | CVE-2026-137717 | HIGH | no fix yet |
| libkrb5-3 | 1.21.3-5+deb13u2 | CVE-2026-137717 | HIGH | no fix yet |
| libkrb5support0 | 1.21.3-5+deb13u2 | CVE-2026-137717 | HIGH | no fix yet |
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
| libsystemd0 | 257.13-1~deb13u1 | CVE-2026-16742 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-73066 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-88047 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-88048 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-88051 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-88052 | HIGH | no fix yet |
| libtesseract5 | 5.5.0-1+b1 | CVE-2026-88053 | HIGH | no fix yet |
| libtiff6 | 4.7.0-3+deb13u3 | CVE-2026-52490 | HIGH | no fix yet |
| libtinfo6 | 6.5+20250216-2 | CVE-2025-69720 | HIGH | no fix yet |
| libudev1 | 257.13-1~deb13u1 | CVE-2026-16742 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| libuuid1 | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |
| libx11-6 | 2:1.8.12-1 | CVE-2026-88806 | HIGH | no fix yet |
| libx11-data | 2:1.8.12-1 | CVE-2026-88806 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-6653 | CRITICAL | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-74860 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-86138 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-86140 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-86142 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-86143 | HIGH | no fix yet |
| libxml2 | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | CVE-2026-86144 | HIGH | no fix yet |
| libxrender1 | 1:0.9.12-1 | CVE-2026-88807 | HIGH | no fix yet |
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
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-73066 | HIGH | no fix yet |
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-88047 | HIGH | no fix yet |
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-88048 | HIGH | no fix yet |
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-88051 | HIGH | no fix yet |
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-88052 | HIGH | no fix yet |
| tesseract-ocr | 5.5.0-1+b1 | CVE-2026-88053 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-76642 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78408 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78409 | HIGH | no fix yet |
| util-linux | 2.41.5-0+deb13u1 | CVE-2026-78410 | HIGH | no fix yet |

## How to scan again

On a machine with Docker, from a checkout of this repository:

```sh
docker buildx build --target runtime-base --load -t claude-pdf-base:scan .
docker run --rm --name claude-pdf-trivy-scan -v /var/run/docker.sock:/var/run/docker.sock \
  aquasec/trivy@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 \
  image --scanners vuln --severity HIGH,CRITICAL claude-pdf-base:scan
```

Once every slice is on the branch, scan the default target (the module image) the same way. CI lists the fixable findings on every run (`scripts/ci/trivy-fixable.sh`).
