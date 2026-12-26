# Togavsu PDF module: PRD

Status: approved scope (Patrick, Dec 18 2026). This document has no open questions; every choice below is made. Build agents follow it as written, and where it is silent they follow RaioPDF's own behavior.

## 1. What this is

`pdf` ("PDF") is a Togavsu marketplace module that brings RaioPDF, Macrify LLC's free PDF suite for law firms, into Togavsu. RaioPDF's engine, legal workflows and screens run inside the module container and inside Togavsu's module frame. Documents come from and go back to Togavsu's matter files. Every feature is also a JSON endpoint for agents.

It is RaioPDF imported whole, not a rewrite. We keep its code, its tests and its behavior, and change only what a server inside Togavsu needs: where files come from and go, how the screens reach the engine, and what desktop-only parts are dropped. formbook's court templates and rules for Missouri and the federal courts in Missouri come along for captions, cover pages and filing rules.

Patrick's decisions this PRD carries out:

1. Import RaioPDF whole instead of a clean-room build. GPL-3.0 is fine for this module.
2. Give clear credit and reference to RaioPDF and formbook in the module.
3. OCR and other C-library tools live in this module's image (no separate dependencies module). The image is built on Ubuntu 26.04, pinned by digest and patched at build, and kept as small as the features allow.
4. Word to and from PDF is left out.
5. Court rules: Missouri and federal court packs, built from formbook and the courts' published rules, and every rule is a firm setting the attorney can change. Togavsu never hard-codes a legal rule.
6. Module name "PDF", id `pdf`, repo CharitonMedia/togavsu-pdf.

Discovery is not part of this module. It moved to pure-Go stamping in discovery 1.0.3 (togavsu-discovery PR 8) and stays independent.

## 2. Sources and credit

| Source | Where it comes from | Pinned at | License | Where it lives here |
| --- | --- | --- | --- | --- |
| RaioPDF | github.com/Macrify-LLC/raiopdf via the fork github.com/CharitonMedia/raiopdf | fork main `005c3d8dcacfc6a905a93d4754f84561c2a10871` | GPL-3.0-only, Copyright (c) 2026 Macrify LLC | `raio/` |
| formbook | github.com/davidawad/formbook | `97de24f56d7b6df3772bc7ae155908c412632a59` | GPL-3.0 (templates, rules, lib); fonts under their own licenses (OFL and others, per `fonts/*/`) | `formbook/` (subset, section 7) |
| Stirling-PDF (inside RaioPDF's engine) | github.com/Stirling-Tools/Stirling-PDF | tag `v2.14.0`, commit `41f1cb2c22b8b117eb07f4cc0cf88c8a782c4a50`, MIT core only | MIT | built in the image from `raio/engine/` |

Credit is required in all of these places, naming RaioPDF (Macrify LLC, with links to Macrify-LLC/raiopdf and the CharitonMedia/raiopdf fork) and formbook (David Awad, with a link to davidawad/formbook):

- `README.md`, a Credits section near the top.
- `NOTICE`, listing what came from each source, at which commit, under which license, and what we changed (a short list per directory; keep it current with every PR that edits `raio/` or `formbook/`).
- `LICENSE`, the GPL-3.0 text. Every original copyright and license notice in `raio/` and `formbook/` stays in place, untouched.
- The manifest description and a help page titled "About and credits" (section 9).
- RaioPDF's own About screen (`AboutMacrifySection.tsx`) stays, with one added line naming the Togavsu module, Chariton Media and formbook, and a link to the module's source.
- The image carries `/usr/share/togavsu-pdf/` with `NOTICE`, `LICENSE`, RaioPDF's `licenses/` and `installer/RAIOPDF-LICENSE-NOTICES.txt`, formbook's `LICENSE`, and `SOURCE.md` naming the repository, tag and commit the image was built from, plus where to get the source of each bundled program (pinned source archives for Ghostscript, qpdf and Tesseract; Ubuntu source packages for the base system; upstream tags for the rest). Ghostscript is AGPL-3.0, so the module offers its source to network users through that file and the About page link.

## 3. How it fits together

One container image, three processes, all started by the Go server:

```
browser (Togavsu module frame, opaque origin)
   │  /m/pdf/...  (core proxy adds the context token)
   ▼
pdf serve  (Go, :8080)  ── Togavsu side: context tokens, core files, settings, jobs, prefs, packs,
   │                       OpenAPI, help, module pages, serves the built RaioPDF UI
   │ loopback + per-boot token
   ▼
raio-serverd  (Rust, built on raio/crates/engine-sidecar-core)
   ├── path ops (qpdf, Ghostscript, OCRmyPDF) on files in the module's work folder
   ├── /local/* endpoints and the Stirling proxy (same contract the UI's SidecarPdfEngine uses)
   ├── Stirling-PDF engine (Java 25), started on demand, stopped when idle
   └── Node one-shot lane (raio/apps/mcp bundle): binder, apply_edits, production set,
       batch cleanup, filing packet, plus every MCP tool as a one-shot
```

- **Go server** (`cmd/pdf`, `internal/...`): the module's front door, built on the Togavsu kit like the other modules (`pkg/modulekit`, coretest acceptance). It owns everything Togavsu-specific and is the only process the core talks to.
- **raio-serverd** (`raio/apps/serverd`, new Rust crate in RaioPDF's cargo workspace): a small HTTP server that exposes what the Tauri shell did, reusing `engine-sidecar-core` as a library instead of copying its code. It listens on 127.0.0.1 only and requires the per-boot token the Go server hands it. It never reads core files; it works only on paths inside the work folder the Go server names, and it refuses any path outside it (the same rules as the shell's grants and the MCP server's `paths.ts`).
- **Stirling-PDF**: launched by `engine-sidecar-core`'s `SidecarManager` exactly as the desktop does (loopback, per-boot token, `GLIBC_TUNABLES=glibc.rtld.execstack=2` for the JVM), with heap and idle time from module settings.
- **Node lane**: the esbuild bundle of `raio/apps/mcp` that RaioPDF ships, run in one-shot mode. One-shot mode is extended to every MCP tool (not just the five the shell uses), so the agent API can call any of them with paths in the work folder. The MCP enable flag does not apply: access is controlled by Togavsu scopes and roles.

The UI is RaioPDF's React app (`raio/apps/ui`), built with Vite with `base` set to `/m/pdf/app/`, served by the Go server. A web host adapter (section 5) replaces the Tauri bridge.

## 4. Files, documents and work storage

Firm files stay in Togavsu. The module keeps only working copies.

- **Opening a document.** The viewer picks a PDF on a matter (from the module's matter tab, the PDF home page, or the in-app Open dialog, which lists matter files through the core Files API). The Go server checks the viewer's access with the context token, downloads the file version into the work folder, and creates a workspace document: an id (UUIDv7), the core file id and version id, matter id, the viewer's user id, and the local path. The UI receives only the workspace document id. Workspace document ids replace RaioPDF's file grants: every request is checked against the viewer (same user, same matter access through the core) before any path is used. Another user's id is 404.
- **Reading.** The UI reads whole documents or byte ranges (`read_pdf_range` equivalent) from `GET /m/pdf/api/documents/{id}/content` with HTTP Range support, so the large-document lane works as on the desktop.
- **Saving.** "Save" writes a new version of the same core file when the viewer may write it (`files:write`, `POST /api/v1/files/{file_id}/versions` with a staged upload). "Save as" publishes a new file on a matter the viewer picks. The source version is never changed.
- **Outputs of legal builders** (production sets, filing packets, binders, batch cleanup, split parts): every output PDF is published as a core file on the matter the job names, with the names RaioPDF gives them. Package side files (manifest JSON, index CSV, DAT load file, privilege log CSV) are published as core files too, plus one ZIP of the whole package exactly as RaioPDF lays it out on disk. Production set outputs and privilege logs are published attorney-only by default (setting `production_attorney_only`, default on). Other outputs follow the source file's attorney-only flag.
- **Work folder.** The manifest's `container.data_dir` is `/var/lib/togavsu-pdf`. Layout: `docs/<workspace id>/`, `jobs/<job id>/`, `tmp/`. A workspace document and its files are removed `work_retention_hours` (default 24) after last use, and on uninstall with data deleted. Nothing in the work folder is a firm record. The module implements the `quiesce` endpoint: it pauses new jobs, lets running ones finish, and answers when the folder is consistent.
- **Downloads** still work in the browser (the frame allows downloads), for a person who wants a local copy.

## 5. The web host adapter (UI changes inside `raio/apps/ui`)

The module frame runs in an opaque origin (the core sends `sandbox allow-scripts allow-forms allow-downloads allow-popups allow-popups-to-escape-sandbox allow-top-navigation-by-user-activation`, never `allow-same-origin`). That means: no localStorage, no sessionStorage, no IndexedDB, no same-origin workers, no `window.print()` (no `allow-modals`), and every request to the module is a CORS request that must carry the context token. The adapter handles all of it:

1. **One host layer.** Add `raio/apps/ui/src/lib/host/` with a `Host` interface and two implementations: the existing Tauri path (unchanged for the desktop build) and `togavsuHost` for this module. `isTauriRuntime()` checks scattered across the UI become `host.capabilities` flags (`pathOps`, `legalBuilders`, `print`, `word`, `windows`, `nativeMenus`, `updater`, `crashReports`, `mcpToggle`, `folderScan`). The build picks the host with a Vite mode (`--mode togavsu`); the desktop build is unchanged and its tests still pass.
2. **invoke and listen.** `togavsuHost.invoke(command, args)` maps each Tauri command the module supports to an HTTP call on `/m/pdf/api/host/<command>` (JSON in, JSON or bytes out, raw-body uploads for byte arguments). `listen(event)` maps to a server-sent events stream per job (`/m/pdf/api/jobs/{id}/events`) for OCR, protect and builder progress. Commands the module does not support return the same "unavailable" error the browser build already handles.
3. **Context token.** Read `?context=` from the frame URL once, keep it in memory, and send it as the `X-Togavsu-Context-Token` header on every request (the core's context header). Never put it in a URL the UI builds, a log, or storage.
4. **Engine bridge.** `engine_start` returns `{baseUrl: "/m/pdf/api/engine", authToken: ""}`; the Go server proxies `/m/pdf/api/engine/*` to raio-serverd's Stirling proxy and `/local/*` routes after checking the context token, adding the loopback token itself. The browser never sees the loopback token.
5. **Storage.** A `HostStorage` shim with the `Storage` interface replaces `localStorage`/`sessionStorage` for every key RaioPDF uses (`raiopdf.exhibit-stamps.v1`, `raio.caseProfiles.v1`, `raiopdf.filingPreferences.v1`, `raiopdf.uiPreferences.v1`, `raiopdf.productionLastUsedByPrefix.v1`, `raiopdf:binder-preset:v1`, `raiopdf.saved-signatures`, `raiopdf.errorBoundary.reloadAttempts`). It loads all of the viewer's values at startup from `GET /m/pdf/api/prefs`, serves reads from memory, and writes through with `PUT /m/pdf/api/prefs/{key}`. Values are stored per user in the module schema. Exhibit stamp designs and case profiles can also be shared firm-wide: an admin can publish a user's set as the firm default (`/m/pdf/api/prefs/{key}/firm`), and a user with no value of their own reads the firm default. `navigator.locks` use falls back to an in-memory lock when absent. Saved signatures are per user only and never shared.
6. **pdf.js worker and wasm.** Load the pdf.js worker from a blob URL made from the worker script the module serves (`GlobalWorkerOptions.workerPort`), and the `cmaps`, `standard_fonts` and `wasm` assets from `/m/pdf/app/pdfjs/` with fetch. If a browser refuses a blob worker in the opaque origin, fall back to pdf.js's main-thread mode (`disableWorker`).
7. **Open, save and pick.** File dialogs become Togavsu pickers inside the app: Open lists matters the viewer can see and the PDFs on them; Save and Save As use section 4; "Pick output folder" becomes "pick the matter for outputs"; "Add files" picks several matter files; folder scan picks a matter and offers all its PDFs. Drag and drop of a local file uploads it to the work folder through `/m/pdf/api/uploads` (chunked, `dropped_pdf_*` equivalent) and opens it unsaved; Save then asks which matter it goes on.
8. **Printing.** Print opens the current PDF (with annotations flattened into a copy, as RaioPDF's print pipeline already prepares it) in a new browser tab through a short-lived download URL, where the browser's own print dialog prints it. The in-app printer list and server-side printing are dropped.
9. **Dropped features.** Hidden in the module build: new windows, title bar window controls, native menu sync, the updater, crash-report prompts, the "Open Raio to AI" MCP toggle (agents use the module API), Word import and export, and "show in file manager". The in-app menu bar stays. `beforeunload` replaces the quit guard. External links open with `window.open`.
10. **Base path and branding.** Assets resolve under `/m/pdf/app/`. The UI keeps RaioPDF's look and name inside the frame ("RaioPDF in Togavsu" in the About screen); the Togavsu sidebar entry is "PDF".

Every change inside `raio/` is listed in `NOTICE` and marked in code with a `// Togavsu:` comment on the changed block, so a later sync from upstream RaioPDF can find them.

## 6. The agent API

Every action a person can take is a JSON endpoint under `/m/pdf/api/`, listed in `/m/pdf/api/openapi.json` with an operationId, and described in the help guide. Callers authenticate with a context token (`X-Togavsu-Context-Token`), like every module. Inputs name core files by id; outputs are core file ids on the matter the call names.

- **Documents and storage:** open a core file as a workspace document, read content and ranges, save as new version, save as new file, close, list the viewer's open documents, prefs get and put.
- **Every RaioPDF MCP tool** (28 today: `raiopdf_health`, `raiopdf_diagnostics`, `pdf_page_count`, `ocr_pdf`, `merge_pdfs`, `rotate_pages`, `compress_pdf`, `remove_encryption`, `sanitize_pdf`, `scrub_metadata`, `build_exhibit_binder`, `build_cover_page`, `detect_authorities`, `bates_stamp`, `bates_stamp_folder`, `build_production_set`, `batch_cleanup`, `page_numbers`, `split_pdf`, `extract_pages`, `redact_terms`, `locate_text`, `highlight_text`, `underline_text`, `strikethrough_text`, `add_comment`, `prepare_for_filing`, `build_filing_packet`) at `POST /m/pdf/api/tools/{tool}` with the same input fields, except that `path`/`input`/`inputs`/`main`/`exhibits`/`sources` take core file ids and `output`/`outputDir` become `matter_id` plus an optional output name. Results keep RaioPDF's fields, with output paths replaced by published core file ids.
- **Every path op and shell feature the MCP server lacks:** watermark, PDF/A conversion, protect (AES-256 copy, passwords in the request body only, never logged), normalize, repair, linearize, insert and replace pages, area redaction, replace text, form fill and flatten, apply edits (annotations), table of authorities, case caption and cover page (RaioPDF styles and formbook court templates), prepare for filing (the full run, not just the report), at `POST /m/pdf/api/ops/{op}`.
- **Jobs:** any call that can take longer than a few seconds runs as a job. The call answers `202` with a job id; `GET /m/pdf/api/jobs/{id}` gives status, progress and the result; `GET /m/pdf/api/jobs/{id}/events` streams progress; `POST /m/pdf/api/jobs/{id}/cancel` cancels cooperatively (RaioPDF's cancel flags). `?wait=true` holds the request until the job ends, for simple agents. Jobs run at most `max_parallel_jobs` at a time; the rest queue in order.
- **Packs and rules:** list packs, read the effective pack (bundled values merged with firm settings), set and reset firm values (admin), run preflight on a file.
- **Court templates:** list the bundled formbook courts and document types, render a caption or cover page from a template with caption fields.

RaioPDF's `skills/raiopdf/SKILL.md` is adapted into the help page "Agents" (section 9): the same recommended workflows (e-filing prep, verified redaction, Bates, productions, binders), the same rule to ask the person for legal choices (court, size limit, Bates prefix, what to withhold) instead of guessing, written against these endpoints.

## 7. Court rules and templates

### Packs

RaioPDF's five packs stay (`florida`, `federal-cmecf`, `georgia-efilega`, `georgia-peachcourt`, `indiana-iefs`). Four new packs are added in RaioPDF's own pack format (`raio/packages/rules/data/*.json`, schemaVersion 2, added to `packs.manifest.json` by its generator):

- `missouri-efiling`: Missouri eFiling System, for Missouri circuit courts and the appellate courts.
- `federal-moed-cmecf`: U.S. District Court, Eastern District of Missouri, CM/ECF.
- `federal-mowd-cmecf`: U.S. District Court, Western District of Missouri, CM/ECF.
- `eighth-circuit-cmecf`: U.S. Court of Appeals for the Eighth Circuit, CM/ECF.

Each constraint cites its authority (Missouri Supreme Court Rules and operating rules, local rules, the courts' e-filing procedures) and carries `lastVerified` as the date the source was read for this build. Values come from formbook's `rules.md` for those courts where it covers them, checked against the court's own published rule, and from the courts' published e-filing procedures where formbook doesn't. A value the build agent can't find in a primary source is `stance: unknown` with a note, never a guess. The default pack is a module setting (`default_pack`, default `missouri-efiling`).

### Every rule is a firm setting

Togavsu never hard-codes a legal rule. For every pack, every value a pack holds (page size, orientation, clerk stamp space, file and envelope size limits, filename limits and charset, each policy stance and prep default, and each constraint's label, authority, applicability and check) can be changed by a firm admin. Firm values are stored in the module schema (`pack_overrides`: pack id, JSON pointer, value, who, when) and merged over the bundled pack after RaioPDF's integrity check passes. Preflight and Prepare for Filing read the merged pack; a check whose value came from a firm setting cites "Firm setting (changed by <name> on <date>)" next to the original authority. Admins can reset any value to the bundled one. Admins can also add a firm pack from scratch (copy of any pack, renamed), for a court no bundled pack covers. The screens for this are module pages (section 9) and the API (section 6).

### formbook templates

`formbook/` holds a subset of formbook at the pinned commit:

- `LICENSE`, `README.md`, `lib/`, `schema/`, `data/checks-default.yaml`
- `courts/eighth-circuit/missouri/` (state: Supreme Court, Court of Appeals and its three districts; federal: E.D. Mo., W.D. Mo., and both bankruptcy courts), `courts/eighth-circuit/court-of-appeals/`, `courts/eighth-circuit/bankruptcy-appellate-panel/`, and `courts/eighth-circuit/README.md`
- the fonts those templates use from `fonts/` (with each font's license file)
- no PDFs at all: filed exemplars and rendered outputs are left out to keep the image small. `INPUT-*.md` samples stay.

Rendering uses Typst 0.15.1 (formbook's pinned engine) in the image. The Case caption and cover page tool gains a "Court template" choice listing these courts and document types; it fills the template's caption fields from the caption form (or a case profile) and renders a PDF the person can save or put at the front of the open document. The same is available to agents (section 6). A template that fails to render returns Typst's error in plain words.

formbook marks every court as machine-checked, not reviewed by a lawyer. The tool says so next to the court list, the way formbook's README does.

## 8. Settings

Module settings (manifest `settings`, checked by `settings.CheckModule`):

| Key | Default | Meaning |
| --- | --- | --- |
| `default_pack` | `missouri-efiling` | Pack chosen first in Prepare for Filing and filing packets |
| `ocr_languages` | `eng` | Tesseract languages offered (installed: eng) |
| `production_attorney_only` | `true` | Publish production set outputs and privilege logs attorney-only |
| `engine_max_heap_mb` | `2048` | Stirling JVM heap ceiling |
| `engine_idle_minutes` | `15` | Stop the engine after this long unused |
| `max_parallel_jobs` | `2` | Jobs that run at once |
| `node_lane_max_mb` | `400` | Largest input the Node lane takes (RaioPDF's default) |
| `max_input_mb` | `500` | Largest single file the module opens |
| `work_retention_hours` | `24` | When unused working copies are removed |
| `large_doc_threshold_mb` | `50` | When the viewer switches to the large-document lane |

Per-user preferences (stamp designs, case profiles, filing preferences, binder presets, saved signatures) live in the module schema (section 5).

## 9. Module surface in Togavsu

- **Sidebar:** "PDF", section `documents` if the core has it, else the section documents modules use; opens the PDF home page.
- **Home page:** recent documents the viewer opened, "Open a matter file", and a link to the full RaioPDF app.
- **Matter tab** "PDF": the matter's PDFs with Open, plus the legal builders started from this matter (production set, filing packet, exhibit binder, batch cleanup) and their recent jobs.
- **Matter item** "Open PDF tools" (action).
- **App page** `/m/pdf/app/`: RaioPDF's UI with the web host adapter.
- **Admin pages:** settings, packs (view, change, reset, add firm pack), firm default stamp designs and case profiles, scrubbed diagnostics (RaioPDF's `diagnostics_scrub_text` policy).
- **Help pages:** Overview; Opening and saving; Prepare for Filing and court packs (including how firm settings change a rule); Redaction (what verified redaction does and doesn't promise, from RaioPDF's help); Bates and productions; Exhibits and binders; Court templates (with formbook's not-reviewed notice); Agents; About and credits (section 2). RaioPDF's 42 in-app help articles stay inside the app, with references to desktop-only features edited out.
- **Roles:** admin, attorney and staff use the module. Accountant and client get 404, like discovery. Every signed-in admin, attorney and staff user reaches every matter. Attorney-only files (firm only: admin, attorney and staff read them; clients and accountants don't) are enforced by the core on every file read, and the module re-checks the viewer on every workspace document.
- **Scopes:** `matters:read`, `files:read`, `files:write`, `settings:read`, `module_settings:write` (admin pack and firm-default saves), `users:directory` (names on firm-setting citations), `help:read` if the pinned core requires it for help pages. `network: []`: the module never reaches the internet.

## 10. Image

`Dockerfile`, multi-stage, every download pinned by version and SHA-256:

- **Build stages:** every stage is Ubuntu 26.04, pinned by one digest; no stage uses a Debian-based image. Go 1.27 from the official go.dev tarball (SHA-256 pinned, `GOTOOLCHAIN=local`) for `pdf`; Rust (stable, pinned) through rustup for `raio-serverd`; Node 24.24.0 with pnpm 10.33.2 for the UI build and the MCP bundle (`installer/build-mcp-runtime.mjs`); JDK 25 with RaioPDF's `engine/vendor.sh` and `engine/build.sh` (`PLATFORM=linux-x64`, `STIRLING_FLAVOR=core`) for `stirling.jar`.
- **Runtime base:** `ubuntu:26.04` pinned by digest, `apt-get upgrade` at build, `--no-install-recommends`, package lists removed, `/usr/bin/pebble` removed (nothing uses it). It installs only what runs: Python, tini, fontconfig and the DejaVu fonts.
- **Runtime contents:** Temurin JRE 25 (tarball, SHA-256 pinned); Node 24.24.0 runtime only (no npm); qpdf, Ghostscript and Tesseract with `eng`, built from RaioPDF's pinned sources in a build stage (`installer/assemble-linux-x64.sh --native-ocr-tools`, pins in `installer/PINS.linux-x64.env`); each is one binary that links only glibc, with zlib, libjpeg-turbo, libpng, libtiff and Leptonica linked in. Ghostscript is built against the same pinned zlib, libpng and libtiff, in place of the copies inside its own archive; it builds its own FreeType, OpenJPEG (with the pinned upstream patches in `installer/ghostscript-patches/`), jbig2dec, Little CMS and JPEG library. None of the three comes from an Ubuntu package: a packaged Tesseract brings libarchive, libcurl and libxml2, and the image must not carry them. OCRmyPDF 17.8.0 in a Python venv from hash-pinned requirements (RaioPDF's `installer/ocrmypdf-linux-requirements.txt`, rebuilt for Ubuntu's Python 3.14). Typst 0.15.1 (static musl release binary, SHA-256 pinned). RaioPDF's OCR progress wrapper. The built UI, MCP bundle, `stirling.jar`, `raio-serverd`, `pdf`, `formbook/` subset, and `/usr/share/togavsu-pdf/` notices.
- **Runs as** user 65532, `ENTRYPOINT ["/usr/local/bin/pdf", "serve"]`, port 8080, `tini` (Ubuntu package) as PID 1 so child processes are reaped.
- **Scan:** Trivy (HIGH, CRITICAL) on the built image: `trivy image --scanners vuln --severity HIGH,CRITICAL --exit-code 1`. The image has no HIGH or CRITICAL finding, with or without a fixed version, and CI fails on one (`scripts/ci/trivy-high-critical.sh`). A scan never passes by hiding something: no ignore file, no severity override, no "unfixed" filter, and the package database stays in the image. The Togavsu release check runs the same scan on the built digest before anything is signed.
- **Programs Trivy can't see:** Trivy reads package lists, so it doesn't see a program compiled from source or a library linked into one. Each is built at its newest stable release. Each time a pin in `installer/PINS.linux-x64.env` moves, and before each release, the pinned zlib, libjpeg-turbo, libpng, libtiff, Leptonica, Tesseract, Ghostscript and qpdf, and the libraries Ghostscript builds from its own archive (FreeType, OpenJPEG, jbig2dec, Little CMS, the JPEG library), are checked against their projects' releases and security pages, and the date goes in the pins file. The image records name, version, source URL, checksum and that date for everything compiled from source in `/usr/share/licenses/togavsu/source-built.txt`.

## 11. Repository layout

```
togavsu-pdf/
  AGENTS.md  README.md  NOTICE  LICENSE (GPL-3.0)  Dockerfile  go.mod
  docs/PRD.md  docs/contracts/
  cmd/pdf/                 serve and package subcommands
  internal/                Go server: auth, core files, workspace, jobs, prefs, packs, proxy, pages
  package/                 togavsu-module.yaml, pending.yaml, migrations/
  pages/                   module pages (home, matter tab, admin, help)
  acceptance/              coretest suite (MOD-PDF-*)
  raio/                    RaioPDF tree (+ apps/serverd, + web host adapter, + Missouri/federal packs)
  formbook/                formbook subset
  scripts/ci/              extra CI steps
  .github/workflows/       ci.yml, release.yml
```

Go module path `github.com/CharitonMedia/togavsu-pdf`, pinned to the current Togavsu core main for the kit (it needs `container.data_dir`). The Go server uses only the core's pinned dependencies plus the standard library.

## 12. CI

`.github/workflows/ci.yml` on GitHub-hosted `ubuntu-latest` (the LawLab runners are registered to the core repository only). Postgres 17 from `mirror.gcr.io/library/postgres:17-alpine` to avoid Docker Hub rate limits (it only runs tests; no Debian-based image is used).

- Go: gofmt, go vet, `go test -race -timeout 0 ./...` with the acceptance suite, `togavsu-module check -installable -strict package`, the settings source check.
- RaioPDF: `pnpm install --frozen-lockfile`, typecheck, Vitest for every package and app (desktop and module builds), help-content build, UI build in `togavsu` mode, MCP bundle build. RaioPDF's own tests keep passing; a test that covered a desktop-only feature is kept for the desktop build, not deleted.
- Rust: `cargo test` for `engine-sidecar-core`, `diagnostics-core` and `serverd`.
- Image: buildx build of the Dockerfile (no push), then the module's container smoke test: start the image, wait for health, open a fixture PDF through the API, run OCR, Bates and verified redaction on it, check the outputs.
- Browser smoke: Playwright (RaioPDF already uses it) against the running image behind a test harness page that frames `/m/pdf/app/` with the core's sandbox attribute and CSP, so the opaque-origin rules are tested for real: open, annotate, save, run one builder.

Heavy local checks during the build (image builds, scans, long acceptance runs) run on LawLab in scratch containers named `claude-pdf-*`, removed when done, never on Render-1.

## 13. Acceptance criteria

Each has positive and failure-path tests in the acceptance suite, the container smoke test or the browser smoke test.

- MOD-PDF-01 The package installs on the pinned core with every scope approved; accountant and client get 404 on every page and endpoint.
- MOD-PDF-02 Opening a matter PDF makes a workspace document; another user's id is refused. Staff open an attorney-only file the same as an attorney.
- MOD-PDF-03 Range reads return the right bytes for the large-document lane.
- MOD-PDF-04 Save writes a new version; Save As publishes a new file on the chosen matter; the source version is unchanged.
- MOD-PDF-05 Every one of the 28 MCP tools runs through `/api/tools/{tool}` with core file ids and returns RaioPDF's result fields with core file ids for outputs.
- MOD-PDF-06 Every op in section 6 runs through `/api/ops/{op}`; protect never logs or stores the password.
- MOD-PDF-07 OCR makes a scanned fixture searchable and reports verified, missing and garbled pages honestly.
- MOD-PDF-08 Verified redaction removes the text (re-extraction finds none) and writes no output when verification fails.
- MOD-PDF-09 A production set publishes Bates-numbered PDFs, index, DAT, draft privilege log and the package ZIP; production outputs are attorney-only by default.
- MOD-PDF-10 Prepare for Filing with `missouri-efiling` runs preflight with citations and splits an oversized file under the pack's limit.
- MOD-PDF-11 A firm admin changes a pack value; preflight uses it and cites the firm setting; reset restores the bundled value; only a firm admin can change packs.
- MOD-PDF-12 A formbook template for a Missouri court renders a caption page from caption fields.
- MOD-PDF-13 Jobs queue at `max_parallel_jobs`, stream progress, cancel cleanly, and leave no files in the work folder after retention.
- MOD-PDF-14 Preferences round-trip per user; firm defaults apply to users with no value; saved signatures are never readable by another user.
- MOD-PDF-15 The UI runs in a sandboxed opaque-origin frame: it opens, renders, annotates and saves a document with no storage or same-origin errors.
- MOD-PDF-16 Every screen action has an endpoint in openapi.json with an operationId, and the help guide lists them.
- MOD-PDF-17 Credits: README, NOTICE, help page and About screen name RaioPDF and formbook with links; the image holds the notices and SOURCE.md.
- MOD-PDF-18 The image runs as 65532 with `network: []`, starts the engine on demand and stops it after `engine_idle_minutes`, and passes the Trivy rule in section 10.
- MOD-PDF-19 RaioPDF's own test suites pass in CI.

## 14. Build plan (slices)

Sized by the dependency graph. Slice 0 lands first; slices 1 to 5 then run in parallel on their own branches; slice 6 needs 1 and 2; slice 7 integrates.

0. **Bootstrap (integration lead):** this PRD, AGENTS.md, README with credits, NOTICE, LICENSE, the `raio/` import at the pinned commit, the `formbook/` subset, CI skeleton.
1. **Go server:** manifest, migrations (`mod_pdf`: workspace_documents, jobs, prefs, firm_prefs, pack_overrides, firm_packs), `cmd/pdf`, context-token auth, core files open/save/publish, workspace and retention, job queue with SSE, prefs API, packs API, proxy to raio-serverd, module pages, help pages, OpenAPI, acceptance harness.
2. **raio-serverd:** the Rust HTTP server over `engine-sidecar-core`: path ops, `/local/*`, Stirling lifecycle and proxy, Node one-shot lane for every MCP tool, cancel, NDJSON progress, path jail, token auth; plus the one-shot extension in `raio/apps/mcp`.
3. **Web host adapter:** section 5 in `raio/apps/ui`, the `togavsu` build mode, storage shim, blob worker, pickers, print-in-new-tab, hidden desktop features, Playwright sandbox harness.
4. **Image and CI:** section 10 Dockerfile, section 12 workflows, container smoke test, image scan, release workflow calling the core's `module-release.yml`.
5. **Packs and templates:** the four new packs with citations, firm-setting merge in `raio/packages/rules` (pure functions the Go server and UI both use through the API), formbook subset wiring, Typst rendering in raio-serverd, the Court template choice in the caption tool.
6. **Agent API:** section 6 endpoints mapped onto raio-serverd and the Node lane, result mapping to core file ids, OpenAPI and the Agents help page.
7. **Integration:** full acceptance, browser smoke, image scan, credits check, release drafts.

Release: version 1.0.0, tag `v1.0.0-rc.1`, signed release drafts per the core's `docs/release/README.md`. The core release list gains `pdf` (core PR: `deploy/release/modules.txt` and the module and image counts in the release scripts). Publishing waits for Patrick's yes.
