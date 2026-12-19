# Contract: RaioPDF UI (togavsu host) ↔ Go server

What the web host adapter in `raio/apps/ui/src/lib/host/` calls. All paths are under `/m/pdf/api/`. Every request carries `X-Togavsu-Context-Token`. Change this file first, in its own commit, before changing either side.

## Rules

- A **document id** is the workspace document id (UUIDv7 string). The UI uses it wherever RaioPDF uses a `FileGrant`. Ids belong to the viewer: another user's id is 404.
- Command payloads and results are **the Tauri command's own** (the TypeScript types in `raio/apps/ui/src/lib/pathOps.ts`, `filePort.ts` and the call sites), with grants replaced by document ids. Output grants come back as new unsaved document ids.
- Byte uploads are raw request bodies (`Content-Type: application/pdf`) with the same `x-raio-*` headers the Tauri raw-body commands use.
- Errors: HTTP 4xx/5xx with `{"error": {"code", "message"}}`, codes from `PathOpErrorCode` where one fits.
- Cross-origin: the app runs in an opaque origin, so every request arrives with `Origin: null`. Responses under `/m/pdf/api/` answer CORS preflights allowing `X-Togavsu-Context-Token`, `Content-Type`, `Range`, `X-Upload-Offset` and the `x-raio-*` headers, and expose `Content-Range` and `Content-Length`. Files under `/m/pdf/app/` (module scripts, styles, fonts, the pdf.js worker and `pdfjs/` assets) are served with `Access-Control-Allow-Origin` so the frame can load them. The UI sends no cookies; the context token is the credential.
- Progress: endpoints that run a job answer `202 {"job_id"}` unless called with `?wait=true`. Progress streams are read with `fetch` as NDJSON from `GET /jobs/{job_id}/events` (not EventSource, which can't send the header). Each line is `{"event": "<tauri event name>", "payload": {...}}`, then a final `{"result": ...}` or `{"error": ...}`. `GET /jobs/{job_id}` gives status and the final result; `POST /jobs/{job_id}/cancel` cancels. A Tauri `jobToken`/cancel token in a payload is used as the job id.

## Matters and files (pickers)

- `GET /matters?query=` → matters the viewer can see: `[{"id", "number", "name"}]`
- `GET /matters/{matter_id}/files?type=pdf` → `[{"file_id", "version_id", "name", "size", "attorney_only", "updated_at"}]`. `type` is optional: `type=pdf` lists the PDFs (Open, Add files, folder scan); with no `type` the list holds every file on the matter the viewer can see (the "Continue from prior production" picker, which needs package ZIPs and manifests).

## Documents

- `POST /documents` `{"file_id", "version_id"?}` → `{"id", "name", "size", "matter_id", "file_id", "version_id", "attorney_only"}` (opens a working copy)
- `GET /documents` → the viewer's open documents
- `GET /documents/{id}` → the same object plus `"dirty"` and `"sha256"`
- `GET /documents/{id}/content` → bytes; supports `Range` (replaces `read_pdf_range`, `read_opened_pdf_bytes`). A range past the end is 416; a working copy that changed since it was opened is 409 `FILE_CHANGED`.
- `POST /documents/{id}/save` raw body → writes a new version of the source core file; `{"id", "file_id", "version_id"}`. For a document with no source file (an upload or an op output) it answers 409 `{"error": {"code": "SAVE_AS_REQUIRED"}}`.
- `POST /documents/{id}/save-as?matter_id=&name=` with a raw body (new bytes) or an empty body (copy the working file as is, for streamed documents) → publishes a new core file; `{"id", "file_id", "version_id"}`
- `DELETE /documents/{id}` → closes and removes the working copy
- `POST /uploads` `{"name", "size"}` → `{"upload_id"}`; `PUT /uploads/{upload_id}` raw chunk with `X-Upload-Offset`; `POST /uploads/{upload_id}/finish` → a document object (no source file); `DELETE /uploads/{upload_id}` aborts. Replaces `dropped_pdf_*`.
- `POST /documents/{id}/print` (empty body) or `POST /print` (raw PDF body, `x-raio-file-name`) → `{"url": "/m/pdf/api/print/<token>"}`. `GET /print/{token}` serves the PDF inline (`Content-Type: application/pdf`, `Content-Disposition: inline`) to a new browser tab, which can't send the context header: the token is single use, expires a short time after it is made, and is bound to the viewer. Replaces the desktop printer commands (Print opens the PDF in a new tab for the browser's print dialog).
- The app page is opened as `/m/pdf/app/?doc=<id>&context=<token>` (replaces `take_startup_pdf`).

## Host commands

`POST /host/{command}` with the Tauri command's JSON args, answering what the Tauri command answers. Supported in module mode:

- `path_ops_status`, every `path_op_*` command, `protect_to_target` (`targetToken` is replaced by `"target": {"matter_id", "name"}` from the in-app picker; `pick_protected_output_target` is answered in the UI), `path_op_cancel`, `path_op_release_output`
- `build_production_set`, `batch_cleanup`, `build_filing_packet`: `outputDir` is replaced by `{"matter_id"}` (in `build_production_set` it sits inside `args`, as in the shell), and `build_production_set`'s `continueFrom` is `{"file_id"}` of the prior package ZIP or manifest (or null); results list published outputs as `{"document_id", "file_id", "name"}` in place of paths
- `read_production_continuation` with `{"file_id"}` of a previous package ZIP or manifest
- `hash_file_for_grant`, `diagnostics_scrub_text`, `diagnostics_record_event`
- `engine_start` → `{"baseUrl": "/m/pdf/api/engine", "authToken": "", "disabled": false, "ocrToolchain": {...}}`; `engine_stop` → no-op

Answered inside the UI without a request: the file dialogs (`open_pdf_dialog`, `save_pdf_dialog`, `save_pdf_copy_dialog`, `pick_pdfs_for_add`, `pick_output_directory`, `scan_folder_for_add`/`claim_folder_scan`, `pick_protected_output_target`) become in-app pickers over `/matters` and `/documents`; `save_pdf_to_path` is `POST /documents/{id}/save` (falling back to a picker and save-as on `SAVE_AS_REQUIRED`); `dropped_pdf_*` is `/uploads`; `read_pdf_range`/`read_opened_pdf_bytes` are `/documents/{id}/content`; `take_startup_pdf` is `GET /documents/{doc}`; `engine_stop` is a no-op.

Any other command answers 404 `{"error": {"code": "UNAVAILABLE"}}`; the UI hides features whose commands are unavailable (host capability flags).

## Engine

`ANY /engine/{rest}` proxies to raio-serverd's `/engine/{rest}` (Stirling and `/local/*`). The UI's `SidecarPdfEngine` uses base URL `/m/pdf/api/engine` and sends the context token header on every request.

## Preferences

- `GET /prefs` → `{"<key>": "<value string>", ...}` for the viewer, with firm defaults filled in for keys the viewer hasn't set
- `PUT /prefs/{key}` raw text value; `DELETE /prefs/{key}`
- `PUT /prefs/{key}/firm` (admin) publishes the viewer's value as the firm default for keys that allow it (`raiopdf.exhibit-stamps.v1`, `raio.caseProfiles.v1`, `raiopdf:binder-preset:v1`, `raiopdf.filingPreferences.v1`); `raiopdf.saved-signatures` is refused (403)

## Packs and templates

- `GET /packs` → pack summaries; `GET /packs/{id}` → the effective pack (bundled merged with firm values, each firm value marked); `PUT /packs/{id}/values` (admin) `[{"pointer", "value"}]`; `DELETE /packs/{id}/values/{pointer}` (admin) resets one; `POST /packs` (admin) copies a pack into a firm pack
- `GET /templates` and `POST /templates/render` `{"court", "doctype", "part", "fields", "matter_id"?}` → a document object (unsaved) for the rendered PDF

Shapes (the TypeScript side lives in `raio/packages/rules/src/firmSettings.ts` and `raio/apps/ui/src/lib/courtPacks.ts`, `courtTemplates.ts`):

- A firm value (a `pack_overrides` row) is `{"pointer", "value", "changedBy", "changedAt"}`. `pointer` is an RFC 6901 JSON Pointer into the pack; under `/constraints` a segment may be an index or a constraint id (`/constraints/file-size/authority`), and `/constraints/-` adds a constraint. `/id` and `/schemaVersion` are refused. `changedBy` is the person's display name; `changedAt` is `YYYY-MM-DD` or an ISO 8601 date-time.
- `PUT /packs/{id}/values` is all or nothing: the merged pack must pass the pack loader's validation (`applyFirmOverrides` / `checkFirmOverrides`), else 422 `{"error": {"code": "INVALID_PACK_VALUE", "message"}}` and nothing is stored. A reset that would leave the pack invalid is refused the same way.
- The effective pack (`GET /packs/{id}`) is the pack JSON (schemaVersion 2) with firm values merged, plus `"firmSettings": [{"pointer", "value", "bundledValue"?, "changedBy", "changedAt", "citation", "checkIds"}]`. `citation` is `Firm setting (changed by <name> on <date>)`; it is also appended (after `; `) to the `authority` of every constraint and policy the value feeds, so preflight and Prepare for Filing cite it with no other change. `checkIds` lists the preflight checks, constraints and prep steps that read the value. A bundled pack is merged only after its integrity check passes.
- `POST /packs` (copy into a firm pack) takes `{"from", "id", "name"}`; the id is 2 to 63 lowercase letters, digits or hyphens and may not match a bundled or firm pack. The copy holds plain values (firm values of the source included, no marks or citations).
- `GET /packs` answers a list whose entries carry `"id"`; the UI then reads each `GET /packs/{id}`. The module's default pack (setting `default_pack`) is passed to the UI at startup (`installHostCourtPacks({packs, defaultPackId})`).
- `GET /config` → `{"default_pack": "<pack id>"}`: the module settings the UI reads at startup. The UI loads `/config`, `/packs` and each `/packs/{id}` before the app renders. If any of them fails, or the host's packs don't pass the pack loader, the UI keeps RaioPDF's bundled packs and logs a warning (no token in it).
- `GET /templates` answers serverd's list as is: `[{"court", "name", "doctypes", "fields"}]`. A render failure answers 4xx with Typst's message in `error.message`; the UI shows it in plain words. The UI reads the rendered bytes from `GET /documents/{id}/content`.
