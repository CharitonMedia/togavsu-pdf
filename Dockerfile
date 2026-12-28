# Togavsu PDF module image (docs/PRD.md section 10).
#
# One image, three processes started by the Go server: `pdf serve` (Go), raio-serverd
# (Rust, built on RaioPDF's engine-sidecar-core) and, on demand, the Stirling-PDF engine
# (Java 25) and the Node one-shot lane (RaioPDF's MCP bundle).
#
# Targets:
#   runtime       (default, last stage) the module image the core's module-release.yml builds
#   runtime-base  everything except the Go server, raio-serverd and the module UI build;
#                 scanned and tool-checked on its own while those slices land
#   ocr-tools-build  Ghostscript, qpdf and Tesseract built from RaioPDF's pinned sources
#   rust-toolchain   Ubuntu with rustup and the pinned Rust release
#   engine-check  runs RaioPDF's engine/verify-live.sh against the runtime JRE and stirling.jar
#   serverd-test  runtime-base plus Rust and raio-serverd's compiled tests, for CI's
#                 serverd-payload job (scripts/ci/serverd-payload-tests.sh)
#
# Every stage is Ubuntu 26.04, pinned by digest. Every download is pinned by version and
# SHA-256. Where a publisher posts a checksum the value below was checked against it. Go
# comes from the official tarball and Rust through rustup; no stage uses another base image.
#
# Gradle and pnpm fetch their own dependencies: Stirling's from Maven Central at the
# pinned Stirling commit (engine/vendor.sh refuses any other commit), RaioPDF's from npm
# through pnpm-lock.yaml (integrity hashes, --frozen-lockfile). OCRmyPDF's wheels install
# with pip --require-hashes (scripts/image/ocrmypdf-requirements.txt). Ghostscript, qpdf,
# Tesseract and the libraries linked into them are built from the source archives pinned by
# URL and SHA-256 in raio/installer/PINS.linux-x64.env.

# ubuntu:26.04, by digest (multi-arch index). Every Togavsu image uses this one digest.
ARG UBUNTU_IMAGE=ubuntu:26.04@sha256:6a06111c3b0a8600feadb270aec771dc239bf407b25625f93f44ab00e11f4d3c
# Go 1.27.5, the official tarball from go.dev/dl; SHA-256 values from go.dev/dl.
ARG GO_VERSION=1.27.5
ARG GO_SHA256_AMD64=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91
ARG GO_SHA256_ARM64=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb
# rustup-init 1.29.4 (matches the publisher's rustup-init.sha256), which installs the
# Rust release raio-serverd builds with. rustup checks the toolchain's own checksums.
ARG RUSTUP_INIT_URL=https://static.rust-lang.org/rustup/archive/1.29.4/x86_64-unknown-linux-gnu/rustup-init
ARG RUSTUP_INIT_SHA256=dd881cd289f588cae10e098b675fe77e2dc66cba7246a2ef2381f33a0f363c13
ARG RUST_VERSION=1.100.1

# Temurin JRE 25.0.5.1+2 (runs Stirling), the newest Temurin 25 release on Dec 25 2026.
# Matches the publisher's checksum. RaioPDF's desktop pins (raio/installer/PINS.*.env)
# are RaioPDF's own and are not used here.
ARG TEMURIN_JRE_URL=https://github.com/adoptium/temurin25-binaries/releases/download/jdk-25.0.5.1%2B2/OpenJDK25U-jre_x64_linux_hotspot_25.0.5.1_2.tar.gz
ARG TEMURIN_JRE_SHA256=2edef9e4f81ec5ee426d023336d4cfbd7b4644e99884e7a73a6a867b70b17acf
# Temurin JDK 25.0.5.1+2 (builds Stirling; build stage only). Matches the publisher's checksum.
ARG TEMURIN_JDK_URL=https://github.com/adoptium/temurin25-binaries/releases/download/jdk-25.0.5.1%2B2/OpenJDK25U-jdk_x64_linux_hotspot_25.0.5.1_2.tar.gz
ARG TEMURIN_JDK_SHA256=760f91b22c3efc9bd1b64ff950598231be82928cc807e30691a0e7a2995a62c0
# Node.js 24.24.0 (UI and MCP builds; the runtime keeps only bin/node), the newest Node 24
# release on Dec 25 2026. Matches nodejs.org SHASUMS256.txt.
ARG NODE_URL=https://nodejs.org/download/release/v24.24.0/node-v24.24.0-linux-x64.tar.gz
ARG NODE_SHA256=dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937
# pnpm 10.33.2 standalone binary (RaioPDF's packageManager). The release posts no
# checksum; computed from the download.
ARG PNPM_URL=https://github.com/pnpm/pnpm/releases/download/v10.33.2/pnpm-linux-x64
ARG PNPM_SHA256=39d7b6600239712bc9581ea219b17ffef46ba60998779cb717be2e068be029ef
# Typst 0.15.1 static musl binary (formbook's pinned engine). The release posts no
# checksum; computed from the download.
ARG TYPST_URL=https://github.com/typst/typst/releases/download/v0.15.1/typst-x86_64-unknown-linux-musl.tar.xz
ARG TYPST_SHA256=a6d077d0a95eed5a2eba715b2dae06be954f624ccbf85758a03f389ded33118c
# The Typst package @preview/cmarker:0.1.10, which formbook's templates import (its LICENSE
# goes to /usr/share/togavsu-pdf/licenses/cmarker-LICENSE, its source in SOURCE.md). The
# module has no network, so the image carries it in Typst's package cache layout under
# typst/packages (docs/contracts/serverd.md, Templates). Typst Universe posts no checksum;
# computed from the download on Dec 19 2026.
ARG CMARKER_URL=https://packages.typst.org/preview/cmarker-0.1.10.tar.gz
ARG CMARKER_SHA256=7e5d7a0365aa1d32273bddb4511c62e47ab9d63093c905184ba04ca62064aafc
# Where the runtime payload lives (the engine-sidecar-core payload layout plus typst/ and
# formbook/, docs/contracts/serverd.md). The Go server hands it to raio-serverd as
# RAIO_SERVERD_PAYLOAD_DIR.
ARG PAYLOAD=/usr/lib/togavsu-pdf/payload

# --------------------------------------------------------------------------------------
# Downloads, each checked against its pinned SHA-256.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS fetch
ARG TEMURIN_JRE_URL TEMURIN_JRE_SHA256 TEMURIN_JDK_URL TEMURIN_JDK_SHA256 NODE_URL NODE_SHA256 \
    PNPM_URL PNPM_SHA256 TYPST_URL TYPST_SHA256 CMARKER_URL CMARKER_SHA256
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /dl
RUN get() { curl -fsSL --retry 3 --retry-delay 2 -o "$1" "$2"; echo "$3  $1" | sha256sum -c -; } \
 && get jre.tar.gz "$TEMURIN_JRE_URL" "$TEMURIN_JRE_SHA256" \
 && get jdk.tar.gz "$TEMURIN_JDK_URL" "$TEMURIN_JDK_SHA256" \
 && get node.tar.gz "$NODE_URL" "$NODE_SHA256" \
 && get pnpm "$PNPM_URL" "$PNPM_SHA256" \
 && get typst.tar.xz "$TYPST_URL" "$TYPST_SHA256" \
 && get cmarker.tar.gz "$CMARKER_URL" "$CMARKER_SHA256" \
 && mkdir -p /opt/jre /opt/jdk /opt/node /opt/typst /opt/typst/packages/preview/cmarker/0.1.10 \
 && tar --no-same-owner -xzf jre.tar.gz -C /opt/jre --strip-components=1 \
 && tar --no-same-owner -xzf jdk.tar.gz -C /opt/jdk --strip-components=1 \
 && tar --no-same-owner -xzf node.tar.gz -C /opt/node --strip-components=1 \
 && tar --no-same-owner -xJf typst.tar.xz -C /opt/typst --strip-components=1 \
 && tar --no-same-owner -xzf cmarker.tar.gz -C /opt/typst/packages/preview/cmarker/0.1.10 \
 && grep -q '^version = "0.1.10"' /opt/typst/packages/preview/cmarker/0.1.10/typst.toml \
 && install -m 0755 pnpm /opt/node/bin/pnpm \
 && /opt/jre/bin/java -version \
 && /opt/node/bin/node --version \
 && /opt/typst/typst --version \
 && rm -rf /dl/*

# --------------------------------------------------------------------------------------
# Where this image's source comes from (SOURCE.md). Read from the build context's git
# checkout; SOURCE_COMMIT and SOURCE_TAG override it for a build without one.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS source-info
ARG SOURCE_COMMIT=""
ARG SOURCE_TAG=""
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends git \
 && rm -rf /var/lib/apt/lists/*
RUN --mount=type=bind,target=/ctx \
    commit="$SOURCE_COMMIT"; tag="$SOURCE_TAG"; \
    if [ -z "$commit" ]; then \
      if [ ! -e /ctx/.git ]; then \
        echo "No git checkout in the build context: pass --build-arg SOURCE_COMMIT=<sha> (and SOURCE_TAG) so SOURCE.md can name the source." >&2; exit 1; \
      fi; \
      commit=$(git -c safe.directory='*' -C /ctx rev-parse HEAD); \
      tag=$(git -c safe.directory='*' -C /ctx describe --tags --exact-match HEAD 2>/dev/null || true); \
    fi; \
    printf '%s' "$commit" | grep -Eq '^[0-9a-f]{40}$' || { echo "SOURCE_COMMIT is not a full commit SHA: $commit" >&2; exit 1; }; \
    mkdir -p /out && printf 'SOURCE_COMMIT=%s\nSOURCE_TAG=%s\n' "$commit" "${tag:-untagged}" > /out/build-info.env

# --------------------------------------------------------------------------------------
# Stirling-PDF engine JAR, built by RaioPDF's own scripts (MIT core only, linux-x64 natives).
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS stirling-build
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates git unzip \
 && rm -rf /var/lib/apt/lists/*
COPY --from=fetch /opt/jdk /opt/jdk
ENV JAVA_HOME=/opt/jdk PATH=/opt/jdk/bin:$PATH GRADLE_USER_HOME=/tmp/gradle
# No Gradle daemon: one left running after the build still writes under /tmp/gradle
# while the step removes it ("Directory not empty"), failing the build now and then.
RUN mkdir -p /tmp/gradle && printf 'org.gradle.daemon=false\n' > /tmp/gradle/gradle.properties
WORKDIR /src/raio
COPY raio/engine/ engine/
# vendor.sh clones Stirling-PDF at engine/PINNED_TAG, refuses any commit but
# engine/PINNED_COMMIT, scrubs the proprietary and SaaS trees and applies RaioPDF's pinned
# patches; build.sh builds the core flavor and refuses a JAR with proprietary entries.
RUN bash engine/vendor.sh \
 && PLATFORM=linux-x64 STIRLING_FLAVOR=core bash engine/build.sh \
 && jar="engine/dist/stirling-pdf-$(sed 's/^v//' engine/PINNED_TAG)-linux-x64.jar" \
 && grep -Fx "sha256=$(sha256sum "$jar" | cut -d' ' -f1)" "$jar.source" \
 && grep -Fx "commit=$(cat engine/PINNED_COMMIT)" "$jar.source" \
 && mkdir -p /out && cp "$jar" /out/stirling.jar && cp "$jar.source" /out/stirling.jar.source \
 && rm -rf engine/upstream /tmp/gradle

# --------------------------------------------------------------------------------------
# RaioPDF's JavaScript workspace (pnpm, frozen lockfile).
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS node-build
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=fetch /opt/node /opt/node
ENV PATH=/opt/node/bin:$PATH CI=true HUSKY=0 PNPM_HOME=/tmp/pnpm
WORKDIR /src/raio
COPY raio/ ./
RUN pnpm install --frozen-lockfile

# The MCP bundle for the Node one-shot lane, laid out as RaioPDF's payload mcp/ folder
# (app/index.mjs, pdfjs assets, the @napi-rs/canvas linux-x64-gnu native package).
FROM node-build AS mcp-build
RUN pnpm --filter @raiopdf/mcp build \
 && RAIOPDF_PAYLOAD_DIR=/out/payload node installer/build-mcp-runtime.mjs --platform linux-x64 \
 && test -f /out/payload/mcp/app/index.mjs

# The module UI: RaioPDF's React app built for the web host (`vite build --mode togavsu`,
# base /m/pdf/app/). Needs the web host adapter (slice 3).
FROM node-build AS ui-build
RUN if [ ! -d apps/ui/src/lib/host ]; then \
      echo "ui-build: raio/apps/ui/src/lib/host/ is missing. The web host adapter and the togavsu build mode (PRD section 5, slice 3) are not on this branch yet, so the module UI can't be built." >&2; \
      exit 1; \
    fi
RUN pnpm --filter @raiopdf/help-content build \
 && pnpm --filter @raiopdf/ui sync:pdfjs-assets \
 && pnpm --filter @raiopdf/ui exec vite build --mode togavsu \
 && test -f apps/ui/dist-togavsu/index.html \
 && mkdir -p /out && cp -a apps/ui/dist-togavsu /out/ui

# --------------------------------------------------------------------------------------
# raio-serverd (slice 2): the Rust server over engine-sidecar-core.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS rust-toolchain
ARG RUSTUP_INIT_URL RUSTUP_INIT_SHA256 RUST_VERSION
SHELL ["/bin/sh", "-eu", "-c"]
ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo \
    PATH=/usr/local/cargo/bin:$PATH
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates curl gcc libc6-dev \
 && rm -rf /var/lib/apt/lists/*
RUN curl -fsSL --retry 3 --retry-delay 2 -o /tmp/rustup-init "$RUSTUP_INIT_URL" \
 && echo "$RUSTUP_INIT_SHA256  /tmp/rustup-init" | sha256sum -c - \
 && chmod 0755 /tmp/rustup-init \
 && /tmp/rustup-init -y --no-modify-path --profile minimal --default-toolchain "$RUST_VERSION" \
 && rm /tmp/rustup-init \
 && rustc --version | grep -F "rustc $RUST_VERSION " \
 && cargo --version

FROM rust-toolchain AS serverd-build
WORKDIR /src/raio
COPY raio/ ./
RUN if [ ! -f apps/serverd/Cargo.toml ]; then \
      echo "serverd-build: raio/apps/serverd/Cargo.toml is missing. raio-serverd (PRD section 3, slice 2) is not on this branch yet, so the image can't be built." >&2; \
      exit 1; \
    fi
RUN cargo build --release --locked --manifest-path apps/serverd/Cargo.toml \
 && if [ ! -x target/release/raio-serverd ]; then \
      echo "serverd-build: the build made no target/release/raio-serverd binary; the crate's [[bin]] must be named raio-serverd." >&2; exit 1; \
    fi \
 && mkdir -p /out && cp target/release/raio-serverd /out/raio-serverd && strip /out/raio-serverd

# --------------------------------------------------------------------------------------
# The Go server, `pdf` (slice 1).
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS go-build
ARG GO_VERSION GO_SHA256_AMD64 GO_SHA256_ARM64
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*
RUN arch=$(dpkg --print-architecture) \
 && case "$arch" in \
      amd64) sum=$GO_SHA256_AMD64 ;; \
      arm64) sum=$GO_SHA256_ARM64 ;; \
      *) echo "go-build: no pinned Go tarball for $arch" >&2; exit 1 ;; \
    esac \
 && curl -fsSL --retry 3 --retry-delay 2 -o /tmp/go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-${arch}.tar.gz" \
 && echo "$sum  /tmp/go.tar.gz" | sha256sum -c - \
 && tar --no-same-owner -C /usr/local -xzf /tmp/go.tar.gz \
 && rm /tmp/go.tar.gz
# GOTOOLCHAIN=local: build with this Go and never download another.
ENV PATH=/usr/local/go/bin:$PATH \
    GOTOOLCHAIN=local
RUN go version | grep -F "go${GO_VERSION} "
WORKDIR /src
COPY . .
RUN if [ ! -f go.mod ] || [ ! -d cmd/pdf ]; then \
      echo "go-build: go.mod or cmd/pdf is missing. The Go server (PRD section 3, slice 1) is not on this branch yet, so the image can't be built." >&2; \
      exit 1; \
    fi
RUN CGO_ENABLED=0 go build -trimpath -o /out/pdf ./cmd/pdf

# --------------------------------------------------------------------------------------
# OCRmyPDF in a venv on Ubuntu 26.04's Python 3.14, from hash-pinned wheels:
# scripts/image/ocrmypdf-requirements.txt started as RaioPDF's
# ocrmypdf-linux-requirements.txt and was rebuilt for Python 3.14; its top lists what
# differs. pip itself is removed after the install.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS ocr-venv
ARG PAYLOAD
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get upgrade -y \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates python3 python3-venv \
 && rm -rf /var/lib/apt/lists/*
COPY scripts/image/ocrmypdf-requirements.txt /tmp/requirements.txt
RUN python3 -m venv "$PAYLOAD/ocr/python" \
 && "$PAYLOAD/ocr/python/bin/python3" -m pip install --no-input --disable-pip-version-check --no-compile \
      --require-hashes --only-binary=:all: -r /tmp/requirements.txt \
 && "$PAYLOAD/ocr/python/bin/python3" -c 'import sys; assert sys.version_info[:2] == (3, 14), sys.version' \
 && "$PAYLOAD/ocr/python/bin/python3" -m pip uninstall -y pip \
 && rm -f "$PAYLOAD"/ocr/python/bin/pip* \
 && find "$PAYLOAD/ocr/python" -name __pycache__ -type d -prune -exec rm -rf {} + \
 && "$PAYLOAD/ocr/python/bin/python3" -B -c 'import ocrmypdf; print("ocrmypdf", ocrmypdf.__version__)'

# --------------------------------------------------------------------------------------
# Ghostscript, qpdf and Tesseract (with eng), built from RaioPDF's pinned sources by
# RaioPDF's own assembler: `assemble-linux-x64.sh --native-ocr-tools` runs its
# build_ghostscript, build_qpdf, build_tesseract and stage_native_ocr_tools with the pins
# in PINS.linux-x64.env, and its check that each binary needs only glibc's own libraries.
# Tesseract is built --without-archive --without-curl, so libarchive, libxml2 and libcurl
# never reach the image. Ubuntu packages here are build tools only; nothing from them is
# linked in except GCC's runtime (libstdc++ and libgcc).
#
# Ghostscript builds against the pinned zlib, libpng and libtiff, not the copies in its own
# archive, and its OpenJPEG copy gets the pinned upstream patches in
# raio/installer/ghostscript-patches/. The script stops unless the built gs carries those
# versions and no other.
#
# The stage also collects each source archive's license files for the image
# (/usr/share/togavsu-pdf/licenses/ocr-tools/), the libraries Ghostscript builds in
# included, and the notice for GCC's libstdc++ and libgcc, which the script
# links into Tesseract and qpdf.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS ocr-tools-build
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      autoconf automake binutils ca-certificates cmake curl file g++ gcc libc6-dev libtool make nasm patch pkgconf xz-utils \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src/raio
COPY raio/installer/assemble-linux-x64.sh raio/installer/PINS.linux-x64.env installer/
COPY raio/installer/ghostscript-patches/ installer/ghostscript-patches/
RUN RAIOPDF_PAYLOAD_DIR=/out/payload RAIOPDF_PAYLOAD_CACHE=/build bash installer/assemble-linux-x64.sh --native-ocr-tools \
 && L=/out/licenses && W=/build/work \
 && mkdir -p $L/ghostscript/bundled $L/qpdf $L/tesseract $L/leptonica $L/libpng $L/libtiff $L/libjpeg-turbo $L/zlib \
 && cp $W/gs/*/LICENSE $W/gs/*/doc/COPYING $L/ghostscript/ \
 && for lib in brotli extract freetype jbig2dec lcms2mt libpng openjpeg tiff zlib; do \
      mkdir $L/ghostscript/bundled/$lib; \
      for f in LICENSE LICENSE.TXT LICENSE.md COPYING docs/FTL.TXT; do \
        if [ -f $W/gs/*/$lib/$f ]; then cp $W/gs/*/$lib/$f $L/ghostscript/bundled/$lib/; fi; \
      done; \
      [ -n "$(ls $L/ghostscript/bundled/$lib)" ] || { echo "no license file found for Ghostscript's $lib" >&2; exit 1; }; \
    done \
 && mkdir $L/ghostscript/bundled/jpeg && cp $W/gs/*/jpeg/README $L/ghostscript/bundled/jpeg/ \
 && cp $W/qpdf/*/LICENSE.txt $W/qpdf/*/NOTICE.md $L/qpdf/ \
 && cp $W/tess/*/LICENSE $L/tesseract/ \
 && cp $W/lept/*/leptonica-license.txt $L/leptonica/ \
 && cp $W/png/*/LICENSE $L/libpng/ \
 && cp $W/tiff/*/LICENSE.md $L/libtiff/ \
 && cp $W/jpeg/*/LICENSE.md $W/jpeg/*/README.ijg $L/libjpeg-turbo/ \
 && cp $W/zlib/*/LICENSE $L/zlib/ \
 && G=$(echo $W/gs/*) \
 && { printf 'GS_FREETYPE_VERSION=%s\n' "$(awk '/^#define FREETYPE_(MAJOR|MINOR|PATCH) /{printf "%s%s", sep, $3; sep="."}' $G/freetype/include/freetype/freetype.h)"; \
      printf 'GS_OPENJPEG_VERSION=%s\n' "$(sed -n 's/^#define OPJ_PACKAGE_VERSION "\(.*\)"/\1/p' $G/openjpeg/src/lib/openjp2/opj_config_private.h)"; \
      printf 'GS_JBIG2DEC_VERSION=%s\n' "$(awk '/^#define JBIG2_VERSION_(MAJOR|MINOR) /{gsub(/[()]/, "", $3); printf "%s%s", sep, $3; sep="."}' $G/jbig2dec/jbig2.h)"; \
      printf 'GS_LCMS2MT_VERSION=%s\n' "$(sed -n 's/^#define LCMS_VERSION  *(\([0-9]\)\([0-9][0-9]\)0 - 2000).*/\1.\2/p' $G/lcms2mt/include/lcms2mt.h)"; \
      printf 'GS_JPEG_VERSION=%s\n' "$(sed -n 's/^#define JVERSION[[:space:]]*"\([0-9a-z]*\) .*/\1/p' $G/jpeg/jversion.h)"; \
    } > /out/gs-bundled.env \
 && cat /out/gs-bundled.env \
 && ! grep -Eq '=$' /out/gs-bundled.env \
 && [ "$(wc -l < /out/gs-bundled.env)" -eq 5 ] \
 && mkdir $L/gcc-runtime \
 && cp -L "$(ls /usr/share/doc/gcc-*-base/copyright /usr/share/doc/libstdc++6/copyright 2>/dev/null | head -n 1)" $L/gcc-runtime/copyright \
 && grep -qi 'runtime library exception' $L/gcc-runtime/copyright \
 && strip /out/payload/ocr/gs/bin/gs /out/payload/ocr/qpdf/bin/qpdf /out/payload/ocr/tesseract/bin/tesseract \
 && /out/payload/ocr/gs/bin/gs --version \
 && /out/payload/ocr/qpdf/bin/qpdf --version \
 && TESSDATA_PREFIX=/out/payload/ocr/tesseract/share/tessdata /out/payload/ocr/tesseract/bin/tesseract --list-langs \
 && rm -rf /build

# --------------------------------------------------------------------------------------
# Runtime base: Ubuntu 26.04 with every runtime tool and the RaioPDF payload. It installs
# only what runs: Python (for the OCRmyPDF venv), tini, fontconfig and the DejaVu fonts.
# /usr/bin/pebble comes with the base image and nothing here uses it, so it is removed.
#
# qpdf, Ghostscript and Tesseract are the ocr-tools-build stage's binaries, not Ubuntu
# packages. OCRmyPDF checks the tesseract and gs it finds before doing any work, and
# scripts/ci/image-tools-check.sh runs it (default PDF/A output through Ghostscript, and
# RaioPDF's OCR progress wrapper) on a scanned page in this image on every build, so a pin
# that trips OCRmyPDF's gates fails there.
# --------------------------------------------------------------------------------------
FROM ${UBUNTU_IMAGE} AS runtime-base
ARG PAYLOAD
SHELL ["/bin/sh", "-eu", "-c"]
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get upgrade -y \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      python3 tini fontconfig fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/* /var/cache/apt/archives/*.deb \
 && rm -f /usr/bin/pebble \
 && . /etc/os-release && [ "$ID" = ubuntu ] && [ "$VERSION_ID" = 26.04 ] \
 && python3 -c 'import sys; assert sys.version_info[:2] == (3, 14), sys.version' \
 && groupadd -g 65532 togavsu \
 && useradd -u 65532 -g 65532 -d /nonexistent -M -s /usr/sbin/nologin togavsu \
 && install -d -o 65532 -g 65532 -m 0750 /var/lib/togavsu-pdf

# The engine-sidecar-core payload layout (raio/installer/assemble-linux-x64.sh,
# raio/crates/engine-sidecar-core/src/runtime.rs), with the source-built OCR tools.
COPY --from=fetch /opt/jre ${PAYLOAD}/jre
COPY --from=stirling-build /out/stirling.jar /out/stirling.jar.source ${PAYLOAD}/engine/
COPY --from=mcp-build /out/payload/mcp ${PAYLOAD}/mcp
COPY --from=fetch /opt/node/bin/node ${PAYLOAD}/mcp/node/bin/node
COPY --from=fetch /opt/node/LICENSE ${PAYLOAD}/mcp/node/LICENSE
COPY --from=ocr-venv ${PAYLOAD}/ocr/python ${PAYLOAD}/ocr/python
COPY raio/installer/ocr/raiopdf_ocr_progress.py raio/installer/ocr/raiopdf_ocr_progress_plugin.py ${PAYLOAD}/ocr/
COPY scripts/image/ocrmypdf scripts/image/raiopdf-ocr-progress ${PAYLOAD}/ocr/
COPY --from=ocr-tools-build /out/payload/ocr/gs ${PAYLOAD}/ocr/gs
COPY --from=ocr-tools-build /out/payload/ocr/qpdf ${PAYLOAD}/ocr/qpdf
COPY --from=ocr-tools-build /out/payload/ocr/tesseract ${PAYLOAD}/ocr/tesseract
COPY --from=fetch /opt/typst ${PAYLOAD}/typst
COPY formbook/ ${PAYLOAD}/formbook/
# RaioPDF's bundled court packs and packs.manifest.json: pdf serve reads them from here
# (rules/data in the payload) and checks each pack against the manifest before serving it.
COPY raio/packages/rules/data/ ${PAYLOAD}/rules/data/
# The OCR tools are real files in the payload, and no copy of them is on PATH: a caller
# that still reached for /usr/bin/gs, qpdf or tesseract fails instead of finding a
# packaged one. The image carries no libxml2, libarchive or libcurl package; the build
# stops if a package brings one in.
RUN chmod 0755 "$PAYLOAD/ocr/ocrmypdf" "$PAYLOAD/ocr/raiopdf-ocr-progress" \
 && chmod 0644 "$PAYLOAD/ocr/raiopdf_ocr_progress.py" "$PAYLOAD/ocr/raiopdf_ocr_progress_plugin.py" \
 && find "$PAYLOAD/rules/data" -type d -exec chmod 0755 {} + \
 && find "$PAYLOAD/rules/data" -type f -exec chmod 0644 {} + \
 && for f in ocr/gs/bin/gs ocr/qpdf/bin/qpdf ocr/tesseract/bin/tesseract ocr/gs/lib/PDFA_def.ps \
      ocr/gs/iccprofiles/srgb.icc ocr/tesseract/share/tessdata/eng.traineddata; do \
      if [ -L "$PAYLOAD/$f" ] || [ ! -f "$PAYLOAD/$f" ]; then echo "payload $f is not a regular file" >&2; exit 1; fi; \
    done \
 && [ -z "$(find "$PAYLOAD/ocr/gs" "$PAYLOAD/ocr/qpdf" "$PAYLOAD/ocr/tesseract" -type l)" ] \
 && for tool in gs qpdf tesseract; do \
      if command -v "$tool" >/dev/null 2>&1; then echo "$tool is on PATH outside the payload" >&2; exit 1; fi; \
    done \
 && if dpkg-query -W -f='${Package}\n' | grep -E '^(libxml2|libarchive|libcurl)'; then \
      echo "an Ubuntu package brought libxml2, libarchive or libcurl into the image" >&2; exit 1; \
    fi \
 && for f in jre/bin/java engine/stirling.jar mcp/app/index.mjs mcp/node/bin/node ocr/ocrmypdf \
      ocr/raiopdf-ocr-progress ocr/python/bin/python3 ocr/tesseract/bin/tesseract \
      ocr/tesseract/share/tessdata/eng.traineddata ocr/tesseract/share/tessdata/configs/hocr \
      ocr/gs/bin/gs ocr/gs/lib/PDFA_def.ps ocr/gs/iccprofiles/srgb.icc ocr/qpdf/bin/qpdf \
      typst/typst typst/packages/preview/cmarker/0.1.10/typst.toml \
      typst/packages/preview/cmarker/0.1.10/plugin.wasm formbook/LICENSE \
      rules/data/packs.manifest.json rules/data/missouri-efiling.json; do \
      test -e "$PAYLOAD/$f" || { echo "payload is missing $f" >&2; exit 1; }; \
    done

# Credit and license notices (PRD section 2) and SOURCE.md.
COPY NOTICE LICENSE /usr/share/togavsu-pdf/
COPY raio/licenses/ /usr/share/togavsu-pdf/licenses/raiopdf/
COPY raio/LICENSE /usr/share/togavsu-pdf/licenses/raiopdf/LICENSE
COPY raio/installer/RAIOPDF-LICENSE-NOTICES.txt /usr/share/togavsu-pdf/RAIOPDF-LICENSE-NOTICES.txt
COPY formbook/LICENSE /usr/share/togavsu-pdf/licenses/formbook/LICENSE
COPY --from=ocr-tools-build /out/licenses /usr/share/togavsu-pdf/licenses/ocr-tools
COPY scripts/image/write-source-md.sh /usr/lib/togavsu-pdf/write-source-md.sh
# The pins the OCR tools were built from: write-source-md.sh takes their versions, source
# URLs, SHA-256 values and the date they were last checked from it. It writes SOURCE.md and
# /usr/share/licenses/togavsu/source-built.txt, the list of everything compiled from source
# for this image (an image scan reads package lists and can't see those programs).
COPY raio/installer/PINS.linux-x64.env /usr/lib/togavsu-pdf/PINS.linux-x64.env
# The versions of the libraries Ghostscript built from its own source archive, read from
# that archive in the ocr-tools-build stage.
COPY --from=ocr-tools-build /out/gs-bundled.env /usr/lib/togavsu-pdf/gs-bundled.env
COPY --from=source-info /out/build-info.env /usr/lib/togavsu-pdf/build-info.env
RUN cp "$PAYLOAD/mcp/node/LICENSE" /usr/share/togavsu-pdf/licenses/node-LICENSE \
 && cp "$PAYLOAD/typst/LICENSE" /usr/share/togavsu-pdf/licenses/typst-LICENSE \
 && cp "$PAYLOAD/typst/NOTICE" /usr/share/togavsu-pdf/licenses/typst-NOTICE \
 && cp "$PAYLOAD/typst/packages/preview/cmarker/0.1.10/LICENSE" /usr/share/togavsu-pdf/licenses/cmarker-LICENSE \
 && cp "$PAYLOAD/jre/NOTICE" /usr/share/togavsu-pdf/licenses/temurin-NOTICE \
 && install -d -m 0755 /usr/share/licenses/togavsu \
 && sh /usr/lib/togavsu-pdf/write-source-md.sh "$PAYLOAD" /usr/lib/togavsu-pdf/PINS.linux-x64.env \
      /usr/share/licenses/togavsu/source-built.txt > /usr/share/togavsu-pdf/SOURCE.md \
 && test -s /usr/share/licenses/togavsu/source-built.txt \
 && rm /usr/lib/togavsu-pdf/write-source-md.sh /usr/lib/togavsu-pdf/PINS.linux-x64.env /usr/lib/togavsu-pdf/gs-bundled.env

# Public, immutable runtime assets must remain readable even from a private checkout.
RUN chmod -R a+rX,go-w "$PAYLOAD/formbook" /usr/share/togavsu-pdf /usr/share/licenses/togavsu

# GLIBC_TUNABLES is not set here: raio-serverd sets glibc.rtld.execstack=2 for the
# engine JVM alone (engine-sidecar-core's linux_engine_glibc_tunables).
ENV LANG=C.UTF-8 \
    HOME=/tmp \
    RAIO_SERVERD_PAYLOAD_DIR=${PAYLOAD}
WORKDIR /var/lib/togavsu-pdf
USER 65532:65532
RUN test -r "$PAYLOAD/rules/data/packs.manifest.json" \
 && test -r "$PAYLOAD/ocr/raiopdf_ocr_progress.py" \
 && test -r "$PAYLOAD/ocr/raiopdf_ocr_progress_plugin.py" \
 && unreadable="$(find "$PAYLOAD/rules/data" "$PAYLOAD/formbook" /usr/share/togavsu-pdf /usr/share/licenses/togavsu \( -type f ! -readable -o -type d ! -executable \) -print)" \
 && test -z "$unreadable"
EXPOSE 8080

# --------------------------------------------------------------------------------------
# Engine check: RaioPDF's live engine verification against this image's JRE and JAR,
# run as the module user. Not part of the module image.
# --------------------------------------------------------------------------------------
FROM runtime-base AS engine-check
ARG PAYLOAD
USER root
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends curl \
 && rm -rf /var/lib/apt/lists/*
COPY raio/engine/verify-live.sh /opt/engine-check/verify-live.sh
USER 65532:65532
RUN JAVA_BIN="$PAYLOAD/jre/bin/java" JAR_PATH="$PAYLOAD/engine/stirling.jar" bash /opt/engine-check/verify-live.sh

# --------------------------------------------------------------------------------------
# raio-serverd's tests against this image's payload (CI's serverd-payload job). Not part
# of the module image. The tests are compiled here, as the module user, with the Rust
# release raio-serverd builds with; scripts/ci/serverd-payload-tests.sh runs them with
# `docker run` as that user with no network. RAIO_SERVERD_TEST_STRICT=1 makes a missing
# prerequisite (payload, program, package cache) fail instead of skip.
# --------------------------------------------------------------------------------------
FROM runtime-base AS serverd-test
ARG PAYLOAD
USER root
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates gcc libc6-dev \
 && rm -rf /var/lib/apt/lists/* \
 && install -d -o 65532 -g 65532 /src
COPY --from=rust-toolchain --chown=65532:65532 /usr/local/rustup /usr/local/rustup
COPY --from=rust-toolchain --chown=65532:65532 /usr/local/cargo /usr/local/cargo
COPY --chown=65532:65532 raio/ /src/raio/
COPY --chown=65532:65532 formbook/ /src/formbook/
# The tests build their fixtures with qpdf and gs by name, so this stage (and only this
# stage) puts the payload's source-built tools on PATH; the module image has none there.
ENV RUSTUP_HOME=/usr/local/rustup \
    CARGO_HOME=/usr/local/cargo \
    PATH=/usr/local/cargo/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:${PAYLOAD}/ocr/qpdf/bin:${PAYLOAD}/ocr/gs/bin:${PAYLOAD}/ocr/tesseract/bin \
    RAIO_SERVERD_TEST_STRICT=1 \
    RAIO_SERVERD_TEST_PAYLOAD=${PAYLOAD} \
    RAIO_SERVERD_TEST_ENGINE_PAYLOAD=${PAYLOAD} \
    RAIO_SERVERD_TEST_TYPST_PACKAGES=${PAYLOAD}/typst/packages \
    RAIOPDF_TYPST=${PAYLOAD}/typst/typst
USER 65532:65532
WORKDIR /src/raio
RUN cargo test --locked --manifest-path apps/serverd/Cargo.toml --no-run
CMD ["cargo", "test", "--locked", "--offline", "--manifest-path", "apps/serverd/Cargo.toml"]

# --------------------------------------------------------------------------------------
# The module image.
# --------------------------------------------------------------------------------------
FROM runtime-base AS runtime
COPY --from=go-build /out/pdf /usr/local/bin/pdf
COPY --from=serverd-build /out/raio-serverd /usr/local/bin/raio-serverd
COPY --from=ui-build /out/ui /usr/share/togavsu-pdf/ui
USER root
RUN chmod -R a+rX,go-w /usr/share/togavsu-pdf/ui
USER 65532:65532
RUN unreadable="$(find /usr/share/togavsu-pdf/ui \( -type f ! -readable -o -type d ! -executable \) -print)" && test -z "$unreadable"
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/pdf", "serve"]
