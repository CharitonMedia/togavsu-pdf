# Contract: Go server ↔ raio-serverd

Internal to the module image. The Go server (`pdf serve`) starts `raio-serverd` and is its only client. Change this file first, in its own commit, before changing either side.

## Start

The Go server runs `/usr/local/bin/raio-serverd` with:

| Env | Meaning |
| --- | --- |
| `RAIO_SERVERD_TOKEN` | 64 hex chars, new each boot. Required on every request as `X-Raio-Serverd-Token`. Wrong or missing: 401, no effect. |
| `RAIO_SERVERD_WORK_ROOT` | Absolute path (`/var/lib/togavsu-pdf`). Every input and output path must resolve inside it, after symlinks; anything else is `INVALID_INPUT` and nothing runs. |
| `RAIO_SERVERD_PAYLOAD_DIR` | Where java, stirling.jar, qpdf, gs, ocrmypdf, the OCR progress wrapper, node, the MCP bundle, typst and formbook live (the `engine-sidecar-core` payload layout, plus `typst/` and `formbook/`). |
| `RAIO_ENGINE_MAX_HEAP_MB`, `RAIO_ENGINE_IDLE_MINUTES`, `RAIO_NODE_LANE_MAX_MB` | Initial limits from module settings. |

It binds 127.0.0.1 on a free port and prints one JSON line on stdout when ready: `{"port": <n>}`. Logs go to stderr, scrubbed with `diagnostics-core`. It exits when stdin closes (the Go server holds the pipe), stopping the engine first.

## Responses

Long-running calls (`/ops/*`, `/tools/*`) answer `200` with `Content-Type: application/x-ndjson`, one JSON object per line:

- `{"progress": {...}}` any number of times, with the same fields the Tauri shell's progress events carry (`raiopdf-ocr-progress`, `raiopdf-protect-progress`, builder progress);
- then exactly one of `{"result": {...}}` or `{"error": {"code": "<PathOpErrorCode or MCP error code>", "message": "..."}}`.

Short calls answer plain JSON. Errors before a call starts (auth, bad path, unknown op) are HTTP 4xx with `{"error": {...}}`.

## Endpoints

- `GET /health` → `{"ok": true, "engine": {"running": bool}, "tools": {"java": ver, "qpdf": ver, "gs": ver, "ocrmypdf": ver, "tesseract": ver, "node": ver, "typst": ver}}`
- `POST /config` with any of `{"engine_max_heap_mb", "engine_idle_minutes", "node_lane_max_mb"}` → `{"ok": true}`. Heap applies at the next engine start.
- `POST /ops/{op}` → NDJSON. Body: `{"job_id": "<uuid>", "args": {...}}`. `{op}` is a Tauri path-op command name without its prefix (`page_count`, `document_facts`, `inspect_protection`, `protect`, `decrypt`, `extract_pages`, `merge`, `insert_pages`, `replace_page`, `split_by_max_bytes`, `repair`, `linearize`, `compress`, `scrub_metadata`, `bates_stamp`, `page_numbers`, `watermark`, `sanitize`, `normalize`, `ocr`, `redact_areas`, `prepare_filing`, `build_binder`, `apply_edits`, `status`), the shell commands that are not path ops but run the same way (`build_production_set`, `batch_cleanup`, `build_filing_packet`, `read_production_continuation`, `diagnostics_scrub_text`), the engine-backed agent ops (`pdfa_convert`, `replace_text`, `table_of_authorities`), plus `render_template` (section below). For those five shell commands, `args` are the shell command's own arguments with grants and directory grants replaced by paths and `outputDir` by `output_dir`; raio-serverd runs the shell's own conversion (`to_one_shot_input` and the rest) to reach the one-shot lane, so the Go server never rebuilds an MCP input. `diagnostics_scrub_text` takes `{"text"}` and returns `{"text"}` scrubbed by `diagnostics-core`. `args` are the Tauri command's arguments with every file grant replaced by an absolute path inside the work root and every output location replaced by `"output_dir": "<path>"`. The result is the Tauri command's return value with every output grant replaced by `"path": "<absolute path>"`. Same verification and fail-closed behavior as the shell. `raio/apps/serverd/op-args.json` lists every op with the arguments raio-serverd requires (at any depth) and the ones it takes; raio-serverd's tests hold it to the argument structs. An op not listed is 404 `UNKNOWN_OP`; a call missing a required argument is 400 `INVALID_INPUT` and nothing runs. `build_production_set` takes the production set's arguments at the top level (`continueFrom` is the prior package's folder) and, like the shell, refuses a key it doesn't know; the other ops ignore keys they don't take.
- `POST /tools/{tool}` → NDJSON. Body: `{"job_id": "<uuid>", "args": {...}}`. Runs the Node one-shot lane (`raio-mcp --one-shot <tool>`) for any of the 28 MCP tools and the one-shot-only `build_binder` and `apply_edits`, with the MCP tool's own input schema (paths inside the work root). For `prepare_for_filing`, `build_filing_packet` and `batch_cleanup`, `args` may also carry `firmPack` (`{"id", "source", "pack", "firm_values"}`, the module's `GET /packs/{id}` payload); the Node lane merges it with `@raiopdf/rules` and registers the effective pack for that run before validating and running the tool. The result is the tool's structured result.
- `POST /cancel/{job_id}` → `{"ok": true}`; the running call ends with `PATH_OP_CANCELLED`.
- `ANY /engine/{rest}` → the `engine-sidecar-core` auth proxy: Stirling's `/api/v1/*` and the `/local/*` endpoints, exactly as `SidecarPdfEngine` calls them. raio-serverd adds the proxy's own token itself; callers send only `X-Raio-Serverd-Token`. The first call starts the engine; it stops after `RAIO_ENGINE_IDLE_MINUTES` unused.
- `GET /templates` → formbook courts and document types available: `[{"court": "<path under formbook/courts>", "name": "...", "doctypes": ["opening-brief", ...], "fields": [...]}]`.

## render_template

`POST /ops/render_template` with `{"job_id", "args": {"court": "<path>", "doctype": "<name>", "part": "caption"|"cover", "fields": {...}, "output_dir": "<path>"}}` runs Typst 0.15.1 on the formbook template with the fields as its YAML header and returns `{"path": "<pdf>"}`. Typst errors return `{"error": {"code": "OP_FAILED", "message": "<typst's message>"}}`.

## Details fixed by the first implementation

Added with slice 2 (raio-serverd). Nothing above changed; these pin down what it left open.

**Op arguments.** `args` keep the Tauri command's argument names as the UI sends them (camelCase). Grant arguments keep their names and hold paths; `grant` also accepts `path`. Every op that writes takes `output_dir`. The Tauri `jobToken` is the body's `job_id`.

| Op | `args` |
| --- | --- |
| `page_count`, `document_facts` | `grant` |
| `inspect_protection` | `grant`, `password` |
| `protect` | `inputGrant`, `openPassword`, `allowPrinting`, `allowCopying`, `output_dir`, optional `outputName` (default `<stem>-protected.pdf`) |
| `decrypt` | `grant`, `password`, `output_dir` |
| `extract_pages` | `grant`, `pageIndexes`, `output_dir` |
| `merge` | `inputGrants`, `output_dir` |
| `insert_pages` | `grant`, `insertGrant`, `atIndex`, `output_dir` |
| `replace_page` | `grant`, `replacementGrant`, `pageIndex`, `output_dir` |
| `split_by_max_bytes` | `grant`, `maxBytes`, `output_dir` |
| `repair`, `linearize`, `compress`, `scrub_metadata`, `sanitize`, `normalize` | `grant`, `output_dir` |
| `bates_stamp`, `page_numbers`, `watermark` | `grant`, `options`, `output_dir` |
| `ocr` | `grant`, optional `mode` (`skip-text` default, `force-ocr`), `pageIndexes`, and the additions `languages` (default `["eng"]`) and `deskew` |
| `redact_areas` | `grant`, `areas` (`pageIndex`, `x`, `y`, `w`, `h`), `output_dir` |
| `prepare_filing` | `grant`, `plan`, `output_dir` |
| `build_binder` | `grant`, `exhibits` (`kind: "grant"` with `grant`, or `kind: "bytes"` with `bytes`; `label`, `description`, `sourceFileName`), `options`, `outputName`, `output_dir` |
| `apply_edits` | `grant`, `payload` (`edits`, `applyOptions`, `flatten`, `outputName`), `output_dir` |
| `batch_cleanup`, `build_filing_packet` | Shell arguments (see above), plus optional `firmPack` (`{"id", "source", "pack", "firm_values"}`) forwarded to the Node one-shot lane so the effective pack is merged with `@raiopdf/rules` before the run. |
| `pdfa_convert` | `grant`, `output_dir`, optional `flavor` (`pdfa-1`, `pdfa-2b` default, `pdfa-3b`), optional `strict` (`false` default). Runs `SidecarPdfEngine.convertToPdfA` (`/local/pdfa`) through the Node lane and answers the output descriptor plus `flavor` and `strict`. |
| `replace_text` | `grant`, `operations` (`[{find, replace}]`, non-empty), `output_dir`, optional `wholeWord` (`false` default), `pageIndexes` (`"all"` default or 0-based integers), `allowSignatureInvalidation` (`false` default), `allowPdfAIdentificationRemoval` (`false` default). Runs `SidecarPdfEngine.replaceText` (`/api/v1/general/edit-text`) through the Node lane and answers the output descriptor plus `warnings`. |
| `table_of_authorities` | `grant`, `output_dir`, optional `entries` (`[{kind, citation, pages}]` with 1-based pages; omitted detects citations in `grant`), optional `title` (`"Table of Authorities"` default), optional `passimThreshold` (`5` default), optional `prepend` (`false` default: standalone TOA PDF; `true` prepends the table to `grant` and shifts page numbers and bookmarks). Runs `@raiopdf/engine-local` and `@raiopdf/rules` through the Node lane and answers the output descriptor plus `authorityCount` and `prepended`. |
| `status` | none |

**Results.** `outputGrant` and `fileGrant` become `path`; split and filing parts carry `path`, `name`, `pageIndexes`, `byteLength`, `oversized`. `status.resources` reports `nodeLaneMaxBytes` from `node_lane_max_mb` and `tempDirAvailableBytes` for the work root.

**Outputs.** An op works in a private `.raio-stage-*` folder inside `output_dir` and publishes only after its checks pass; on error or cancel the folder is deleted and nothing is left. An output never replaces an existing file: a name already in `output_dir` is `INVALID_INPUT`. `output_dir` must be a folder inside the work root (not the root itself) and is created when missing. `protect` runs on Linux here (the desktop shell offers it only on Windows).

**Paths.** A path is refused when it is relative, has `.` or `..` segments, leaves the work root, or passes through a symlink anywhere (as `apps/mcp/src/paths.ts` refuses symlinks). For `/tools/*`, every string under a path key (`path`, `input`, `inputs`, `main`, `mainPath`, `output`, `outputDir`, `outputPath`, `tempPath`, `continueFrom`, `packageRoot`, at any depth) is checked before the child starts.

**Progress.** Each progress object carries `event` (`raiopdf-ocr-progress` or `raiopdf-protect-progress`) and `jobToken` (the `job_id`), then the shell event's own fields (`phase`, `description`, `completed`, `total`, `unit` for OCR; `phase` for protect).

**Errors before a call starts.** 400 `INVALID_INPUT` (bad body, args or path; argument errors for ops that carry a password never echo values), 401 `UNAUTHORIZED`, 404 `UNKNOWN_OP` / `UNKNOWN_TOOL` / `NOT_FOUND`, 409 `INVALID_INPUT` when a call with the same `job_id` is running.

**No deadline.** raio-serverd sets no time limit on any call. An op or tool, the Node lane's `build_binder` and `apply_edits` included, runs until it finishes, is cancelled, or its client disconnects; the desktop shell's size-scaled deadline for those two lanes is not used here (the PRD states no time limit).

**Cancel.** A cancel that arrives before its call starts is kept for 60 seconds (the shell's rule). OCR, protect, prepare_filing and the Node lane stop at once; other ops finish their tool run and then end with `PATH_OP_CANCELLED` without publishing. A client that disconnects mid-stream cancels its call.

**Tools.** `/tools/*` errors carry the tool's own code (`PATH_POLICY`, `INVALID_ARGUMENT`, `ENGINE_ERROR`, ...). `node_lane_max_mb` is also the Node lane's input cap for MCP tools (`RAIOPDF_MCP_MAX_INPUT_BYTES`). MCP tools run with no outer deadline, as in RaioPDF's MCP server. A tool that needs the engine shares raio-serverd's engine: its engine host is `raio-serverd` in attach mode, which calls `POST /internal/engine-attach` with a per-boot lane token only Node children get (`X-Raio-Serverd-Lane-Token`); the Go server never calls it. `raiopdf_diagnostics` reads the engine folder through `raio-serverd --diagnostics`.

**Engine.** Engine state and `engine.log` live in `<work root>/engine` unless `RAIOPDF_APP_DATA_DIR` names another folder. `/engine/*` drops `X-Raio-Serverd-Token` and any `X-Togavsu-*` header before forwarding. `/engine/*` answers 503 `ENGINE_UNAVAILABLE` when the payload has no engine and 503 `ENGINE_START_FAILED` when it doesn't start. A new heap applies when the engine next starts; a new idle time applies at once.

**Programs.** Each program is taken from the payload first, then the `RAIOPDF_ENGINE_QPDF` / `_GHOSTSCRIPT` / `_OCRMYPDF` / `_JAVA` overrides (and `RAIOPDF_TYPST`), then `PATH`. The module image carries qpdf, Ghostscript and Tesseract in the payload, built from RaioPDF's pinned sources, and has none of them on `PATH`. Typst is `<payload>/typst/typst` (or `typst/bin/typst`). RaioPDF's progress wrapper is used only from the payload.

**Templates.** `render_template` returns the first page Typst renders. The markdown under the YAML header is the template's sample reduced to its top-level headings, structural markers and inline standard of review label, so templates that require sections render and no sample text reaches the page. Typst runs with formbook's `fonts/` as `--font-path`, `--ignore-system-fonts`, and `<payload>/typst/packages` as `--package-cache-path` when present (formbook templates import `@preview/cmarker:0.1.10`; the image must vendor it, since the module has no network). A missing Typst is `TOOLCHAIN_MISSING`. In `GET /templates`, `fields` is the union of the top-level YAML keys in each document type's `usage/INPUT-*.md`.
