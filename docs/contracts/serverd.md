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
- `POST /ops/{op}` → NDJSON. Body: `{"job_id": "<uuid>", "args": {...}}`. `{op}` is a Tauri path-op command name without its prefix (`page_count`, `document_facts`, `inspect_protection`, `protect`, `decrypt`, `extract_pages`, `merge`, `insert_pages`, `replace_page`, `split_by_max_bytes`, `repair`, `linearize`, `compress`, `scrub_metadata`, `bates_stamp`, `page_numbers`, `watermark`, `sanitize`, `normalize`, `ocr`, `redact_areas`, `prepare_filing`, `build_binder`, `apply_edits`, `status`), the shell commands that are not path ops but run the same way (`build_production_set`, `batch_cleanup`, `build_filing_packet`, `read_production_continuation`, `diagnostics_scrub_text`), plus `render_template` (section below). For those five, `args` are the shell command's own arguments with grants and directory grants replaced by paths and `outputDir` by `output_dir`; raio-serverd runs the shell's own conversion (`to_one_shot_input` and the rest) to reach the one-shot lane, so the Go server never rebuilds an MCP input. `diagnostics_scrub_text` takes `{"text"}` and returns `{"text"}` scrubbed by `diagnostics-core`. `args` are the Tauri command's arguments with every file grant replaced by an absolute path inside the work root and every output location replaced by `"output_dir": "<path>"`. The result is the Tauri command's return value with every output grant replaced by `"path": "<absolute path>"`. Same verification and fail-closed behavior as the shell.
- `POST /tools/{tool}` → NDJSON. Body: `{"job_id": "<uuid>", "args": {...}}`. Runs the Node one-shot lane (`raio-mcp --one-shot <tool>`) for any of the 28 MCP tools and the one-shot-only `build_binder` and `apply_edits`, with the MCP tool's own input schema (paths inside the work root). The result is the tool's structured result.
- `POST /cancel/{job_id}` → `{"ok": true}`; the running call ends with `PATH_OP_CANCELLED`.
- `ANY /engine/{rest}` → the `engine-sidecar-core` auth proxy: Stirling's `/api/v1/*` and the `/local/*` endpoints, exactly as `SidecarPdfEngine` calls them. raio-serverd adds the proxy's own token itself; callers send only `X-Raio-Serverd-Token`. The first call starts the engine; it stops after `RAIO_ENGINE_IDLE_MINUTES` unused.
- `GET /templates` → formbook courts and document types available: `[{"court": "<path under formbook/courts>", "name": "...", "doctypes": ["opening-brief", ...], "fields": [...]}]`.

## render_template

`POST /ops/render_template` with `{"job_id", "args": {"court": "<path>", "doctype": "<name>", "part": "caption"|"cover", "fields": {...}, "output_dir": "<path>"}}` runs Typst 0.15.1 on the formbook template with the fields as its YAML header and returns `{"path": "<pdf>"}`. Typst errors return `{"error": {"code": "OP_FAILED", "message": "<typst's message>"}}`.
