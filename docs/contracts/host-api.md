# Contract: RaioPDF UI (togavsu host) ↔ Go server

What the web host adapter in `raio/apps/ui/src/lib/host/` calls. All paths are under `/m/pdf/api/`. Every request carries `X-Togavsu-Context-Token`. Change this file first, in its own commit, before changing either side.

## Rules

- A **document id** is the workspace document id (UUIDv7 string). The UI uses it wherever RaioPDF uses a `FileGrant`. Ids belong to the viewer: another user's id is 404.
- Command payloads and results are **the Tauri command's own** (the TypeScript types in `raio/apps/ui/src/lib/pathOps.ts`, `filePort.ts` and the call sites), with grants replaced by document ids. Output grants come back as new unsaved document ids, except a builder's (Host commands), whose outputs are published on a matter.
- Byte uploads are raw request bodies (`Content-Type: application/pdf`). A name or an offset travels in the query, never in an `x-raio-*` or other custom header, because the core's preflight answer doesn't allow those headers.
- Errors: HTTP 4xx/5xx with `{"error": {"code", "message"}}`, codes from `PathOpErrorCode` where one fits.
- Cross-origin: the app runs in an opaque origin, so every request arrives with `Origin: null`. The core's `/m/` proxy answers the CORS preflight itself (its allowed headers include `X-Togavsu-Context-Token` and `Content-Type`); the module adds `Access-Control-Allow-Origin: null` to its answers and exposes `Content-Range`, `Accept-Ranges`, `Content-Length` and `Content-Disposition`. Files under `/m/pdf/app/` (module scripts, styles, fonts, the pdf.js worker and `pdfjs/` assets) are served the same way so the frame can load them. The UI sends no cookies; the context token is the credential.
- Progress: endpoints that run a job answer `202 {"job_id"}` unless called with `?wait=true`. Progress streams are read with `fetch` as NDJSON from `GET /jobs/{job_id}/events` (not EventSource, which can't send the header). Each line is `{"event": "<tauri event name>", "payload": {...}}`, then a final `{"result": ...}` or `{"error": ...}`. `GET /jobs/{job_id}` gives status and the final result; `POST /jobs/{job_id}/cancel` cancels. A Tauri `jobToken`/cancel token in a payload is used as the job id.

## App settings

- `GET /config` → the module settings the app reads, for every firm user: `{"default_pack", "ocr_languages": ["eng"], "large_doc_threshold_bytes", "node_lane_max_bytes", "max_input_bytes"}`. The UI uses `default_pack` as the default court pack, `large_doc_threshold_bytes` as its large-document threshold, and `max_input_bytes` to refuse a local file before uploading it; `ocr_languages` and `node_lane_max_bytes` are kept with the host for the tools that read them.

## Matters and files (pickers)

- `GET /matters?query=` → matters the viewer can see: `[{"id", "number", "name"}]`
- `GET /matters/{matter_id}/files?type=pdf` → `[{"file_id", "version_id", "name", "size", "attorney_only", "updated_at"}]`. `type` is optional: `type=pdf` lists the PDFs (Open, Add files, folder scan); with no `type` the list holds every file on the matter the viewer can see (the "Continue from prior production" picker, which needs package ZIPs and manifests).

## Documents

- `POST /documents` `{"file_id", "version_id"?}` → `{"id", "name", "size", "matter_id", "file_id", "version_id", "attorney_only"}` (opens a working copy). When the viewer already has a working copy of that file version with unsaved changes (`dirty`, or a draft), it answers that document (200) instead of opening a new one (201), so autosaved work comes back.
- `GET /documents` → the viewer's open documents
- `GET /documents/{id}` → the same object plus `"dirty"`, `"has_draft"` and `"sha256"`
- `GET /documents/{id}/content` → bytes; supports `Range` (replaces `read_pdf_range`, `read_opened_pdf_bytes`); a range past the end is 416
- `POST /documents/{id}/save` raw body (new bytes), or an empty body to save the working file as it is → writes a new version of the source core file; `{"id", "file_id", "version_id"}`. For a document with no source file (an upload or an op output) it answers 409 `{"error": {"code": "SAVE_AS_REQUIRED"}}`.
- `POST /documents/{id}/save-as?matter_id=&name=` with a raw body (new bytes) or an empty body (copy the working file as is, for streamed documents) → publishes a new core file; `{"id", "file_id", "version_id"}`
- `DELETE /documents/{id}` → closes and removes the working copy
- Autosave (the module frame can't show a leave-page prompt, so the app keeps unsaved work on the server instead):
  - `PUT /documents/{id}/working` raw PDF body → puts the bytes in the working copy without writing a version of the core file, and marks the document `dirty`; answers the `GET /documents/{id}` object. An empty body marks the working copy `dirty` as it is (a document made in the app, or an op output, that is unsaved work by itself). With `?drop_draft=1` the draft is removed in the same request: the app sends it when the new bytes hold the draft's edits, so recovery never finds new bytes beside edits already in them. Save and Save As then publish the working copy as usual.
  - A document made in the app (a merge, extracted pages, an OCR result) is staged as an upload (`/uploads`) and marked `dirty`, and autosaves there. At startup, after `?doc=`, the app opens again every document in `GET /documents` with no `file_id` that is `dirty` or has a draft, so that work comes back too. Save As publishes the document that holds the autosaved work (`save-as` on its id), so the work is saved with it; Save As of a document with a matter file publishes that working copy as the new file in the same way. A failed autosave request is tried again until it goes through or newer work replaces it.
  - `GET /documents/{id}/draft` → `{"draft": <JSON or null>, "updated_at": <RFC 3339 or null>}`: the unsaved edits the app autosaved (pending annotations, form values, redaction areas). The server keeps the JSON as it came and never reads it. `PUT /documents/{id}/draft` with a JSON body (at most `max_input_bytes`) stores it and answers `{"id", "has_draft": true, "updated_at"}`; `DELETE /documents/{id}/draft` removes it. Save and Save As remove the draft. The app sends the draft with `fetch(..., {keepalive: true})` when the page is hidden, so a body under 64 KiB still arrives while the frame closes.
- `POST /uploads` `{"name", "size"}` → `{"upload_id"}`; `PUT /uploads/{upload_id}` raw chunk with `X-Upload-Offset`, or `?offset=` (the core answers the frame's CORS preflight itself and its header list has no `X-Upload-Offset`, so the UI sends the query form); each answer is `{"upload_id", "received", "size"}`; `POST /uploads/{upload_id}/finish` → a document object (no source file); `DELETE /uploads/{upload_id}` aborts. Replaces `dropped_pdf_*`.
- `POST /documents/{id}/print` (empty body) or `POST /print?name=` (raw PDF body) → `{"url": "/m/pdf/api/print/<token>"}`. `GET /print/{token}` serves the PDF inline (`Content-Type: application/pdf`, `Content-Disposition: inline`) to a new browser tab, which can't send the context header, so the token is the credential: it is single use and made for the viewer who asked. A token is kept until it is used or the module restarts; each viewer holds at most 4, and a newer one drops their oldest. Replaces the desktop printer commands (Print opens the PDF in a new tab for the browser's print dialog).
- The app page is opened as `/m/pdf/app/?doc=<id>&context=<token>` (replaces `take_startup_pdf`).

## Host commands

`POST /host/{command}` with the Tauri command's JSON args, answering what the Tauri command answers. An output that comes back as a new unsaved document carries `outputGrant` (or `fileGrant` where the Tauri type names it so) set to its document id. Supported in module mode:

- `path_ops_status`, every `path_op_*` command, `protect_to_target` (its target is `{"matter_id", "name"}` from the picker instead of `pick_protected_output_target`, which the UI answers itself), `path_op_cancel`, `path_op_release_output`
- Builders: `build_production_set`, `batch_cleanup`, `build_filing_packet`, `path_op_build_binder` and `path_op_split_by_max_bytes` (PRD section 4). Each takes `outputDir: {"matter_id"}`, the matter its outputs are published on (for the first three it replaces the Tauri `outputDir`; the two path ops gain it); a call without it, or with a matter the viewer can't see, is refused before anything runs. Every output is published as a core file on that matter, plus one ZIP of the whole package where RaioPDF writes a package (production set, batch cleanup, filing packet; a binder and split parts are no package), before the job reports success; a publish that fails fails the job. Outputs follow the sources' attorney-only flag; production set outputs are attorney-only while `production_attorney_only` is on. Results list published outputs as `{"document_id", "file_id", "name"}` in place of paths, and `published` lists them all (`package_zip` names the ZIP). For the two path ops, an output's `outputGrant` is the `document_id` of the published file (a working copy of it, opened for the viewer) and `output` is its `{"document_id", "file_id", "name"}`: `path_op_build_binder` answers the Tauri `PathOpOutput` with those two fields, `path_op_split_by_max_bytes` the Tauri `PathOpsSplitResult` with them on every part. A PDF output's `document_id` is null only for side files that aren't PDFs.
- `build_production_set` takes the Tauri `args` object's fields at the top level (not nested under `args`), and its `continueFrom` is `{"file_id"}` of the prior package ZIP or manifest (or null); the server downloads that file and passes its package folder on.
- `read_production_continuation` with `{"file_id"}` of a previous package ZIP or manifest
- `hash_file_for_grant`, `diagnostics_scrub_text`, `diagnostics_record_event`
- `engine_start` → `{"baseUrl": "/m/pdf/api/engine", "authToken": "", "disabled": false, "ocrToolchain": {...}}`; `engine_stop` → no-op

Short commands (`path_ops_status`, `path_op_page_count`, `path_op_document_facts`, `path_op_inspect_protection`, `path_op_cancel`, `path_op_release_output`, `hash_file_for_grant`, `diagnostics_scrub_text`, `diagnostics_record_event`, `engine_start`, `engine_stop`) answer directly; every other command runs as a job.

Answered inside the UI without a request: the file dialogs (`open_pdf_dialog`, `save_pdf_dialog`, `save_pdf_copy_dialog`, `pick_pdfs_for_add`, `pick_output_directory`, `scan_folder_for_add`/`claim_folder_scan`, `pick_protected_output_target`) become in-app pickers over `/matters` and `/documents`; `save_pdf_to_path` is `POST /documents/{id}/save` (falling back to a picker and save-as on `SAVE_AS_REQUIRED`); `dropped_pdf_*` is `/uploads`; `read_pdf_range`/`read_opened_pdf_bytes` are `/documents/{id}/content`; `take_startup_pdf` is `GET /documents/{doc}`; `engine_stop` is a no-op. For `path_op_build_binder` and `path_op_split_by_max_bytes` the UI sends `outputDir` itself: the matter of the first source document, or the matter the person picks when the sources have none.

Any other command answers 404 `{"error": {"code": "UNAVAILABLE"}}`; the UI hides features whose commands are unavailable (host capability flags).

## Engine

`ANY /engine/{rest}` proxies to raio-serverd's `/engine/{rest}` (Stirling and `/local/*`). The UI's `SidecarPdfEngine` uses base URL `/m/pdf/api/engine` and sends the context token header on every request.

## Preferences

- `GET /prefs` → `{"<key>": "<value string>", ...}` for the viewer, with firm defaults filled in for keys the viewer hasn't set
- `PUT /prefs/{key}` raw text value; `DELETE /prefs/{key}`
- `PUT /prefs/{key}/firm` (admin) publishes the viewer's value as the firm default for keys that allow it (`raiopdf.exhibit-stamps.v1`, `raio.caseProfiles.v1`, `raiopdf:binder-preset:v1`, `raiopdf.filingPreferences.v1`); `raiopdf.saved-signatures` and every other key are refused (403 `NOT_SHAREABLE`)
- `GET /prefs/firm` (admin) → `[{"key", "value", "set_by", "set_at"}]`; `DELETE /prefs/{key}/firm` (admin) removes a firm default

## Packs and templates

- `GET /packs` → pack summaries `[{"id", "name", "source": "bundled"|"firm", "firm_values"}]` (`firm_values` is a count here)
- `GET /packs/{id}` → `{"id", "source", "pack", "firm_values": [{"pointer", "value", "changed_by", "changed_by_name", "changed_at"}]}`. `pack` is the bundled pack exactly as shipped (after its `packs.manifest.json` hash check) or the firm pack. `firm_values` are in the order they were set, oldest first, which is the order they merge in. The merge itself runs in `@raiopdf/rules`, so the server never re-implements it: the effective pack is `effectivePackFromBundledJson(pack, overrides)` for a bundled pack and `applyFirmOverrides(pack, overrides)` for a firm pack, with each firm value as a `FirmOverride` `{"pointer", "value", "changedBy": changed_by_name (changed_by when the directory has no name), "changedAt": changed_at}`.
- `PUT /packs/{id}/values` (admin) `[{"pointer", "value"}]`, all or nothing; the answer is the `GET /packs/{id}` object.
- `DELETE /packs/{id}/values?pointer=` (admin) resets one value (a pointer holds `/`, so it travels in the query); the answer is the `GET /packs/{id}` object.
- `POST /packs` (admin) `{"from", "id", "name"}` copies a pack into a firm pack; `DELETE /packs/{id}` (admin) removes a firm pack and its firm values.
- `GET /templates` and `POST /templates/render` `{"court", "doctype", "part", "fields", "matter_id"?}` → a document object (unsaved) for the rendered PDF

Shapes (the TypeScript side lives in `raio/packages/rules/src/firmSettings.ts` and `raio/apps/ui/src/lib/courtPacks.ts`, `courtTemplates.ts`):

- A firm value's `pointer` is an RFC 6901 JSON Pointer into the pack; under `/constraints` a segment may be an index or a constraint id (`/constraints/file-size/authority`), and the two spellings name one firm value. `/id` and `/schemaVersion` are refused. `/constraints/-` (a firm constraint added to a bundled pack) is refused by this server for now; a firm pack holds a firm's own constraints.
- `PUT /packs/{id}/values` checks the values in order over the pack and the firm values already set, as `applyFirmOverrides` merges them: each pointer must name a value the pack holds, the new value must be the same JSON kind (a `null` in the pack takes any kind), and the merged pack must keep the loader's cross-field rule (`recommendedMaxFileBytes` no larger than `maxFileBytes`). A refusal is 422 `{"error": {"code": "INVALID_PACK_VALUE", "message"}}` (a malformed pointer or a protected one is 422 `INVALID_INPUT`) and nothing is stored. A value set again at the same pointer replaces the earlier one and moves to the end of the order. Field-level checks (an enum, a date format) are the loader's and run where the UI merges.
- A reset gives the stored values `resetFirmValue` gives: it drops the firm value at the pointer (by index or id), every firm value inside it, and, for `/constraints/<id>`, a constraint the firm added there; a firm value set over an object that holds the pointer (`/ocr` over `/ocr/stance`) keeps its other values and takes the bundled value for that field. The rest keep their order, who and when. A reset that would leave the merged pack failing the checks above is refused with 422 `INVALID_PACK_VALUE` and nothing changes; a pointer no firm value covers is 404.
- The effective pack the UI installs is the pack JSON (schemaVersion 2) with firm values merged, plus `"firmSettings": [{"pointer", "value", "bundledValue"?, "changedBy", "changedAt", "citation", "checkIds"}]`. `citation` is `Firm setting (changed by <name> on <date>)`; it is also appended (after `; `) to the `authority` of every constraint and policy the value feeds, so preflight and Prepare for Filing cite it with no other change. `checkIds` lists the preflight checks, constraints and prep steps that read the value. The togavsu host builds it from `GET /packs/{id}` as above, and its request function answers `loadHostCourtPacks`'s `packs/{id}` with it.
- `POST /packs` (copy into a firm pack) takes `{"from", "id", "name"}`; the id is 2 to 63 lowercase letters, digits or hyphens and may not match a bundled or firm pack. The copy holds plain values: the source pack with its firm values written in, in their order, and no marks or citations.
- `GET /packs` answers a list whose entries carry `"id"`; the UI then reads each `GET /packs/{id}`. The module's default pack (setting `default_pack`) is passed to the UI at startup (`installHostCourtPacks({packs, defaultPackId})`, from `GET /config`). The UI loads `/config`, `/packs` and each `/packs/{id}` before the app renders. If any of them fails, or the host's packs don't pass the pack loader, the UI keeps RaioPDF's bundled packs and logs a warning (no token in it).
- `GET /templates` answers serverd's list as is: `[{"court", "name", "doctypes", "fields"}]`. A render failure answers 4xx with Typst's message in `error.message`; the UI shows it in plain words. The UI reads the rendered bytes from `GET /documents/{id}/content`.

## Jobs

- `GET /jobs?matter_id=` → the viewer's recent jobs (newest first): `[{"id", "kind", "name", "status", "matter_id", "created_at", "finished_at"}]`
- `GET /jobs/{job_id}` → the same object plus `"progress"` (the last progress payload), `"result"` and `"error"`
- `GET /jobs/{job_id}/events` → NDJSON as in Rules; `POST /jobs/{job_id}/cancel` → `{"ok": true}`
- Status is `queued`, `running`, `succeeded`, `failed` or `cancelled`. Another user's job is 404.
