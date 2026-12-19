# Contract: RaioPDF UI (togavsu host) ↔ Go server

What the web host adapter in `raio/apps/ui/src/lib/host/` calls. All paths are under `/m/pdf/api/`. Every request carries `X-Togavsu-Context-Token`. Change this file first, in its own commit, before changing either side.

## Rules

- A **document id** is the workspace document id (UUIDv7 string). The UI uses it wherever RaioPDF uses a `FileGrant`. Ids belong to the viewer: another user's id is 404.
- Command payloads and results are **the Tauri command's own** (the TypeScript types in `raio/apps/ui/src/lib/pathOps.ts`, `filePort.ts` and the call sites), with grants replaced by document ids. Output grants come back as new unsaved document ids, except a builder's (Host commands), whose outputs are published on a matter.
- Byte uploads are raw request bodies (`Content-Type: application/pdf`) with the same `x-raio-*` headers the Tauri raw-body commands use.
- Errors: HTTP 4xx/5xx with `{"error": {"code", "message"}}`, codes from `PathOpErrorCode` where one fits.
- Progress: endpoints that run a job answer `202 {"job_id"}` unless called with `?wait=true`. Progress streams are read with `fetch` as NDJSON from `GET /jobs/{job_id}/events` (not EventSource, which can't send the header). Each line is `{"event": "<tauri event name>", "payload": {...}}`, then a final `{"result": ...}` or `{"error": ...}`. `GET /jobs/{job_id}` gives status and the final result; `POST /jobs/{job_id}/cancel` cancels. A Tauri `jobToken`/cancel token in a payload is used as the job id.

## App settings

- `GET /config` → the module settings the app reads, for every firm user: `{"default_pack", "ocr_languages": ["eng"], "large_doc_threshold_bytes", "node_lane_max_bytes", "max_input_bytes"}`

## Matters and files (pickers)

- `GET /matters?query=` → matters the viewer can see: `[{"id", "number", "name"}]`
- `GET /matters/{matter_id}/files?type=pdf` → `[{"file_id", "version_id", "name", "size", "attorney_only", "updated_at"}]`

## Documents

- `POST /documents` `{"file_id", "version_id"?}` → `{"id", "name", "size", "matter_id", "file_id", "version_id", "attorney_only"}` (opens a working copy)
- `GET /documents` → the viewer's open documents
- `GET /documents/{id}` → the same object plus `"dirty"` and `"sha256"`
- `GET /documents/{id}/content` → bytes; supports `Range` (replaces `read_pdf_range`, `read_opened_pdf_bytes`)
- `POST /documents/{id}/save` raw body (new bytes), or an empty body to save the working file as it is → writes a new version of the source core file; `{"id", "file_id", "version_id"}`. For a document with no source file (an upload or an op output) it answers 409 `{"error": {"code": "SAVE_AS_REQUIRED"}}`.
- `POST /documents/{id}/save-as?matter_id=&name=` with a raw body (new bytes) or an empty body (copy the working file as is, for streamed documents) → publishes a new core file; `{"id", "file_id", "version_id"}`
- `DELETE /documents/{id}` → closes and removes the working copy
- `POST /uploads` `{"name", "size"}` → `{"upload_id"}`; `PUT /uploads/{upload_id}` raw chunk with `X-Upload-Offset`, or `?offset=` (the core answers the frame's CORS preflight itself and its header list has no `X-Upload-Offset`, so the UI sends the query form); each answer is `{"upload_id", "received", "size"}`; `POST /uploads/{upload_id}/finish` → a document object (no source file); `DELETE /uploads/{upload_id}` aborts. Replaces `dropped_pdf_*`.
- The app page is opened as `/m/pdf/app/?doc=<id>&context=<token>` (replaces `take_startup_pdf`).

## Host commands

`POST /host/{command}` with the Tauri command's JSON args, answering what the Tauri command answers. An output that comes back as a new unsaved document carries `outputGrant` (or `fileGrant` where the Tauri type names it so) set to its document id. Supported in module mode:

- `path_ops_status`, every `path_op_*` command, `protect_to_target` (its target is `{"matter_id", "name"}` from the picker instead of `pick_protected_output_target`), `path_op_cancel`, `path_op_release_output`
- Builders: `build_production_set`, `batch_cleanup`, `build_filing_packet`, `path_op_build_binder` and `path_op_split_by_max_bytes` (PRD section 4). Each takes `outputDir: {"matter_id"}`, the matter its outputs are published on (for the first three it replaces the Tauri `outputDir`; the two path ops gain it); a call without it, or with a matter the viewer can't see, is refused before anything runs. Every output is published as a core file on that matter, plus one ZIP of the whole package where RaioPDF writes a package (production set, batch cleanup, filing packet; a binder and split parts are no package), before the job reports success; a publish that fails fails the job. Outputs follow the sources' attorney-only flag; production set outputs are attorney-only while `production_attorney_only` is on. Results list published outputs as `{"document_id", "file_id", "name"}` in place of paths, and `published` lists them all (`package_zip` names the ZIP). For the two path ops, an output's `outputGrant` is the `document_id` of the published file (a working copy of it, opened for the viewer) and `output` is its `{"document_id", "file_id", "name"}`: `path_op_build_binder` answers the Tauri `PathOpOutput` with those two fields, `path_op_split_by_max_bytes` the Tauri `PathOpsSplitResult` with them on every part. A PDF output's `document_id` is null only for side files that aren't PDFs.
- `read_production_continuation` with `{"file_id"}` of a previous package ZIP or manifest
- `hash_file_for_grant`, `diagnostics_scrub_text`, `diagnostics_record_event`
- `engine_start` → `{"baseUrl": "/m/pdf/api/engine", "authToken": "", "disabled": false, "ocrToolchain": {...}}`; `engine_stop` → no-op

Short commands (`path_ops_status`, `path_op_page_count`, `path_op_document_facts`, `path_op_inspect_protection`, `path_op_cancel`, `path_op_release_output`, `hash_file_for_grant`, `diagnostics_scrub_text`, `diagnostics_record_event`, `engine_start`, `engine_stop`) answer directly; every other command runs as a job.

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
- `GET /packs` answers a list whose entries carry `"id"`; the UI then reads each `GET /packs/{id}`. The module's default pack (setting `default_pack`) is passed to the UI at startup (`installHostCourtPacks({packs, defaultPackId})`, from `GET /config`).
- `GET /templates` answers serverd's list as is: `[{"court", "name", "doctypes", "fields"}]`. A render failure answers 4xx with Typst's message in `error.message`; the UI shows it in plain words. The UI reads the rendered bytes from `GET /documents/{id}/content`.

## Jobs

- `GET /jobs?matter_id=` → the viewer's recent jobs (newest first): `[{"id", "kind", "name", "status", "matter_id", "created_at", "finished_at"}]`
- `GET /jobs/{job_id}` → the same object plus `"progress"` (the last progress payload), `"result"` and `"error"`
- `GET /jobs/{job_id}/events` → NDJSON as in Rules; `POST /jobs/{job_id}/cancel` → `{"ok": true}`
- Status is `queued`, `running`, `succeeded`, `failed` or `cancelled`. Another user's job is 404.

## Agent API

For agents (PRD section 6), not the UI. Same auth as every endpoint above: the context token header, firm roles only, 404 for anything the viewer can't reach. A **file reference** is the id of one of the viewer's workspace documents or a core file id the viewer can read (its current version); paths are refused (422 `INVALID_INPUT`) and never answered. Errors as in Rules.

- `GET /tools` → `[{"name", "title", "description", "annotations", "writes", "input_schema", "output_schema"}]` for RaioPDF's 28 MCP tools, from `raio/apps/mcp/togavsu-tool-listing.json` (the MCP server's `tools/list`, kept in sync by its test). `writes` is `"file"`, `"files"`, `"package"` or `""`. `input_schema` is the MCP input schema with `path`, `input`, `inputs`, `main` (also `sources[].path`, `exhibits[].path`) described as file references, `continueFrom` as the core file id of a previous package ZIP or manifest, `output`/`outputDir` removed, and, for a tool that writes, `matter_id` (required) and `output_name` added. `GET /tools/{tool}` → one entry; an unknown tool is 404 `UNKNOWN_TOOL`.
- `POST /tools/{tool}` with those fields → `202 {"job_id"}`, or the result with `?wait=true`. Before the job: every reference is checked, `matter_id` is checked for a tool that writes, and a `pack` (or `packId`) is checked: none named is the `default_pack` setting; a firm pack, or a bundled pack with firm values, is 409 `FIRM_PACK_VALUES` (the one-shot lane reads bundled packs only); an unknown one is 422. The job copies each source into its folder under the file's name, runs serverd's `/tools/{tool}`, then publishes every output on `matter_id` (attorney-only when a source is, and for production sets while `production_attorney_only` is on), each PDF with a working copy, plus one ZIP of the package for production sets, batch cleanup and filing packets. A publish that fails fails the job. The result is the tool's structured result with each output path replaced by its core file id, a package folder by the ZIP's file id, a source path by the reference the caller sent, any other work folder path in a message by its last name, plus `published` (`[{"document_id", "file_id", "name"}]`) and `package_zip`. A default output is named `<first source>-<tool word>.pdf` (`output_name` replaces it, or names the package folder and `<name>.zip`). Jobs are `kind: "tool"`.
- `GET /ops` → `[{"name", "summary", "answers": "at once"|"job", "matter": "required"|"optional"|"none", "input_schema"}]` for raio-serverd's ops (serverd.md), `diagnostics_scrub_text` aside.
- `POST /ops/{op}` with the op's arguments as serverd.md names them, file arguments (`grant`, `*Grant`, `*Grants`, a source's or exhibit's `grant`) as file references, plus `matter_id` and, for `protect`, `output_name`. Output locations (`output_dir`, `outputDir`, `target`, `directoryGrant`) are refused. A core file is opened as a working copy for the viewer first; the op then runs as its host command does: `status`, `page_count`, `document_facts` and `inspect_protection` answer at once, `render_template` answers a document (201) like `POST /templates/render`, `read_production_continuation` takes `{"file_id"}`, `protect` publishes on `matter_id` under `output_name`, the builders, `build_binder` and `split_by_max_bytes` publish on `matter_id` (required), and every other op publishes on `matter_id` when named and otherwise answers new unsaved document ids. Each op's input schema (`GET /ops`) requires what raio-serverd requires (`raio/apps/serverd/op-args.json`), except arguments the module fills when a call leaves them out: RaioPDF's own defaults (`inspect_protection.password` none, `protect.allowPrinting` and `allowCopying` true, `build_binder.options` no slip sheets, `outputName` binder.pdf, each exhibit's `kind` grant, `apply_edits.payload.outputName` edited.pdf, the production set's `includeIndex`, `includeFilenameInIndex` and `includeFilenameInPrivilegeLog` true and `combinedPdf` and `includeLoadFiles` false, the filing packet's `layoutMode` separate-files and `prefixFilenames` true), shown as each argument's `default`, and the filing packet's `pack`, the `default_pack` setting. A court pack with firm values is refused for the filing packet and batch cleanup (409 `FIRM_PACK_VALUES`), as on the tool lane. `batch_cleanup.operations` and `build_filing_packet.selectedStepIds` have no fixed default (RaioPDF's depend on the pack), so the op lane requires them; the tool lane takes RaioPDF's defaults. Jobs are `kind: "op"`.
- `/openapi.json` lists every endpoint; `docs/openapi.json` in the repository is the same document, checked by a test.
