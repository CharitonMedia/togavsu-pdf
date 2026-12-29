// Togavsu: new file. A small stand-in for Togavsu and the PDF module, for the
// browser smoke test. It serves the module UI build under /m/pdf/app/ with the
// core's sandbox CSP (so the app runs in an opaque origin), a parent page that
// frames it, and a fake /m/pdf/api/ that follows docs/contracts/host-api.md.
// Synthetic data only (the core's fixture firm).

import { createServer } from "node:http";
import { readFile, stat } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const CONTEXT_TOKEN = "smoke-context-token";
export const SANDBOX =
  "allow-scripts allow-forms allow-downloads allow-popups allow-popups-to-escape-sandbox allow-top-navigation-by-user-activation";

const MATTER = { id: "matter-0001", number: "2026-0001", name: "Sample v. Placeholder" };

/** The module's default pack setting (`default_pack`), served by GET /config. */
export const DEFAULT_PACK_ID = "testcounty-circuit";

/**
 * Packs as the module serves them (GET /packs/{id}): the bundled Missouri pack
 * as shipped with one firm value, and a firm pack copied from it for the
 * fixture county. The app merges the firm values itself.
 */
async function modulePacks() {
  const bundled = JSON.parse(await readFile(
    fileURLToPath(new URL("../../../packages/rules/data/missouri-efiling.json", import.meta.url)),
    "utf8",
  ));
  const missouri = {
    id: bundled.id,
    name: bundled.name,
    source: "bundled",
    pack: bundled,
    firm_values: [{
      pointer: "/maxFileBytes",
      value: 6_000_000,
      changed_by: "user-jordan",
      changed_by_name: "Jordan Testwell",
      changed_at: "2026-12-18",
    }],
  };
  const countyPack = { ...bundled, id: DEFAULT_PACK_ID, name: "Testcounty Circuit", portal: "Testcounty Circuit Clerk" };
  const county = { id: countyPack.id, name: countyPack.name, source: "firm", pack: countyPack, firm_values: [] };
  return new Map([[missouri.id, missouri], [county.id, county]]);
}

const CONTENT_TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".mjs": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".svg": "image/svg+xml",
  ".json": "application/json",
  ".wasm": "application/wasm",
  ".ttf": "font/ttf",
  ".woff": "font/woff",
  ".woff2": "font/woff2",
};

/**
 * @param {{ distDir: string, fixturePdf: Uint8Array, fixtureName?: string }} options
 */
export async function startModuleServer({ distDir, fixturePdf: initialPdf, fixtureName = "Complaint.pdf" }) {
  let fixturePdf = initialPdf;
  const state = {
    /** Requests to /m/pdf/api/ that arrived without the context token. */
    missingToken: [],
    /** Every API request: method and path (never the token). */
    apiRequests: [],
    /** Bodies posted to POST /documents/doc-1/save. */
    saves: [],
    /**
     * Togavsu: the versions written to the matter file, oldest first, each with the
     * bytes it holds. A successful Save appends one; a failed Save (failNextSave)
     * appends none, so a test can count versions across a failed save and a retry.
     */
    versions: [{ id: "version-1", bytes: initialPdf }],
    /** Togavsu: one-shot. When true, the next Save answers 503 and changes nothing. */
    failNextSave: false,
    /**
     * Togavsu: a version someone else saved while the document was open here
     * ({ version_id, number, saved_at, saved_by_name }). Until a Save names it in
     * replace_version, it answers 409 NEWER_VERSION and changes nothing.
     */
    newerVersion: null,
    prefs: new Map(),
    prefWrites: [],
    /** Autosave: the document's draft (JSON text) and its working copy bytes. */
    draft: null,
    draftWrites: 0,
    working: null,
    /**
     * Documents made in the app (staged through /uploads), by id: name,
     * bytes, whether they hold unsaved work, their draft, and whether Save As
     * published them.
     */
    staged: new Map(),
    /** Ids of staged documents closed with DELETE /documents/{id}. */
    closed: [],
    // Togavsu: one recovered copy can be held by only one frame.
    recoveryClaims: new Map(),
    largeDocumentThreshold: 52_428_800,
  };
  const uploads = new Map();
  let stagedCounter = 0;
  const packs = await modulePacks();

  const doc = {
    id: "doc-1",
    name: fixtureName,
    size: fixturePdf.byteLength,
    matter_id: MATTER.id,
    file_id: "file-1",
    version_id: "version-1",
    attorney_only: false,
  };

  const server = createServer((request, response) => {
    handle(request, response).catch((error) => {
      response.writeHead(500, { "Content-Type": "text/plain" });
      response.end(String(error?.stack ?? error));
    });
  });

  async function handle(request, response) {
    const url = new URL(request.url ?? "/", "http://module.test");
    const pathname = url.pathname;

    if (pathname === "/" || pathname === "/index.html") {
      // The parent page: Togavsu's module frame, sandboxed like the core's.
      const frameSrc = `/m/pdf/app/?doc=${doc.id}&context=${encodeURIComponent(CONTEXT_TOKEN)}`;
      response.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
      response.end(`<!doctype html><html><head><title>Togavsu</title>
<style>html,body{margin:0;height:100%}iframe{border:0;width:100%;height:100%}</style></head>
<body><iframe id="module" title="PDF" sandbox="${SANDBOX}" src="${frameSrc}"></iframe></body></html>`);
      return;
    }

    if (pathname.startsWith("/m/pdf/app")) {
      await serveApp(pathname, response);
      return;
    }

    if (pathname.startsWith("/m/pdf/api/")) {
      await serveApi(request, response, pathname.slice("/m/pdf/api".length), url);
      return;
    }

    response.writeHead(404, { "Content-Type": "text/plain" });
    response.end("not found");
  }

  async function serveApp(pathname, response) {
    let relative = pathname.replace(/^\/m\/pdf\/app\/?/, "");
    if (!relative) {
      relative = "index.html";
    }
    const filePath = path.join(distDir, relative);
    if (!filePath.startsWith(distDir)) {
      response.writeHead(403).end();
      return;
    }
    let bytes;
    try {
      const info = await stat(filePath);
      bytes = await readFile(info.isDirectory() ? path.join(filePath, "index.html") : filePath);
    } catch {
      response.writeHead(404, appHeaders("text/plain"));
      response.end("not found");
      return;
    }
    response.writeHead(200, appHeaders(CONTENT_TYPES[path.extname(filePath)] ?? "application/octet-stream"));
    response.end(bytes);
  }

  function appHeaders(contentType) {
    return {
      "Content-Type": contentType,
      // The core serves module pages with a sandbox CSP and never allow-same-origin.
      "Content-Security-Policy": `sandbox ${SANDBOX}`,
      // The frame's origin is opaque ("null"): module scripts, fonts and the
      // pdf.js worker load in CORS mode.
      "Access-Control-Allow-Origin": "*",
      "Cache-Control": "no-store",
    };
  }

  function apiHeaders(extra = {}) {
    return {
      "Access-Control-Allow-Origin": "*",
      "Access-Control-Expose-Headers": "Content-Range, Content-Length",
      "Cache-Control": "no-store",
      ...extra,
    };
  }

  function json(response, status, value) {
    response.writeHead(status, apiHeaders({ "Content-Type": "application/json" }));
    response.end(JSON.stringify(value));
  }

  function apiError(response, status, code, message = code) {
    json(response, status, { error: { code, message } });
  }

  async function readBody(request) {
    const chunks = [];
    for await (const chunk of request) {
      chunks.push(chunk);
    }
    return Buffer.concat(chunks);
  }

  async function serveApi(request, response, route, url) {
    const method = request.method ?? "GET";
    if (method === "OPTIONS") {
      response.writeHead(204, apiHeaders({
        "Access-Control-Allow-Methods": "GET, POST, PUT, DELETE",
        "Access-Control-Allow-Headers": request.headers["access-control-request-headers"] ?? "*",
        "Access-Control-Max-Age": "600",
      }));
      response.end();
      return;
    }

    state.apiRequests.push(`${method} ${route}`);
    if (request.headers["x-togavsu-context-token"] !== CONTEXT_TOKEN) {
      state.missingToken.push(`${method} ${route}`);
      apiError(response, 401, "CONTEXT_REQUIRED");
      return;
    }
    if (url.search.includes(CONTEXT_TOKEN)) {
      state.missingToken.push(`token in URL: ${method} ${route}`);
    }

    if (method === "GET" && route === "/prefs") {
      json(response, 200, Object.fromEntries(state.prefs));
      return;
    }
    const prefMatch = /^\/prefs\/([^/]+)$/.exec(route);
    if (prefMatch) {
      const key = decodeURIComponent(prefMatch[1]);
      if (method === "PUT") {
        const value = (await readBody(request)).toString("utf8");
        state.prefs.set(key, value);
        state.prefWrites.push(key);
        response.writeHead(204, apiHeaders());
        response.end();
        return;
      }
      if (method === "DELETE") {
        state.prefs.delete(key);
        response.writeHead(204, apiHeaders());
        response.end();
        return;
      }
    }

    if (method === "GET" && route === "/config") {
      json(response, 200, {
        default_pack: DEFAULT_PACK_ID,
        ocr_languages: ["eng"],
        large_doc_threshold_bytes: state.largeDocumentThreshold,
        node_lane_max_bytes: 209_715_200,
        max_input_bytes: 524_288_000,
      });
      return;
    }
    if (method === "GET" && route === "/packs") {
      json(response, 200, [...packs.values()].map((pack) => ({
        id: pack.id,
        name: pack.name,
        source: pack.source,
        firm_values: pack.firm_values.length,
      })));
      return;
    }
    const packMatch = /^\/packs\/([^/]+)$/.exec(route);
    if (method === "GET" && packMatch) {
      const pack = packs.get(decodeURIComponent(packMatch[1]));
      if (pack) {
        json(response, 200, { id: pack.id, source: pack.source, pack: pack.pack, firm_values: pack.firm_values });
      } else {
        apiError(response, 404, "NOT_FOUND");
      }
      return;
    }
    if (method === "GET" && route === "/templates") {
      json(response, 200, []);
      return;
    }

    if (method === "GET" && route === "/matters") {
      json(response, 200, [MATTER]);
      return;
    }
    if (method === "GET" && route === `/matters/${MATTER.id}/files`) {
      json(response, 200, [{
        file_id: doc.file_id,
        version_id: doc.version_id,
        name: doc.name,
        size: doc.size,
        attorney_only: false,
        updated_at: "2026-12-18T00:00:00Z",
      }]);
      return;
    }

    const docView = () => ({
      ...doc,
      size: (state.working ?? fixturePdf).byteLength,
      dirty: state.working !== null,
      has_draft: state.draft !== null,
    });
    // Togavsu: the fake mirrors the server's linked output and browser claim.
    const recoveryOutput = () => [...state.staged.values()].find((item) => item.recoveryFrom === doc.id && item.dirty);
    const claimMatch = /^\/documents\/([^/]+)\/recovery-claim$/.exec(route);
    if (claimMatch && (method === "PUT" || method === "DELETE")) {
      const id = claimMatch[1];
      const tab = url.searchParams.get("tab_id");
      const owner = state.recoveryClaims.get(id);
      if (method === "DELETE") {
        if (owner === tab) state.recoveryClaims.delete(id);
        json(response, 200, { released: true });
      } else if (owner && owner !== tab && url.searchParams.get("take_over") !== "1") {
        apiError(response, 409, "RECOVERY_CLAIMED");
      } else {
        state.recoveryClaims.set(id, tab);
        json(response, 200, { id });
      }
      return;
    }
    if (method === "POST" && route === "/documents") {
      const output = recoveryOutput();
      json(response, 200, output ? stagedView(output) : docView());
      return;
    }
    if (method === "GET" && route === "/documents") {
      json(response, 200, [docView(), ...[...state.staged.values()].map(stagedView)]);
      return;
    }
    if (method === "POST" && route === "/uploads") {
      const { name, size } = JSON.parse((await readBody(request)).toString("utf8") || "{}");
      const id = `upload-${uploads.size + 1}`;
      uploads.set(id, { name, size, chunks: [] });
      json(response, 201, { upload_id: id });
      return;
    }
    const uploadMatch = /^\/uploads\/([^/]+)(\/finish)?$/.exec(route);
    if (uploadMatch && uploads.has(uploadMatch[1])) {
      const upload = uploads.get(uploadMatch[1]);
      if (method === "PUT" && !uploadMatch[2]) {
        upload.chunks.push(await readBody(request));
        json(response, 200, { upload_id: uploadMatch[1], received: Buffer.concat(upload.chunks).byteLength, size: upload.size });
        return;
      }
      if (method === "POST" && uploadMatch[2]) {
        uploads.delete(uploadMatch[1]);
        stagedCounter += 1;
        const staged = {
          id: `staged-${stagedCounter}`,
          name: upload.name,
          bytes: new Uint8Array(Buffer.concat(upload.chunks)),
          dirty: false,
          draft: null,
          published: false,
        };
        state.staged.set(staged.id, staged);
        json(response, 201, stagedView(staged));
        return;
      }
    }
    const stagedMatch = /^\/documents\/(staged-\d+)(\/[a-z-]+)?$/.exec(route);
    if (stagedMatch && state.staged.has(stagedMatch[1])) {
      const staged = state.staged.get(stagedMatch[1]);
      const action = stagedMatch[2] ?? "";
      if (method === "GET" && action === "") {
        json(response, 200, stagedView(staged));
        return;
      }
      if (method === "DELETE" && action === "") {
        state.staged.delete(staged.id);
        state.closed.push(staged.id);
        json(response, 200, { id: staged.id, closed: true });
        return;
      }
      if (method === "GET" && action === "/content") {
        serveRange(request, response, staged.bytes);
        return;
      }
      if (method === "PUT" && action === "/working") {
        // An empty body marks the copy as unsaved work as it is.
        const body = await readBody(request);
        if (body.byteLength > 0) {
          staged.bytes = new Uint8Array(body);
        }
        if (url.searchParams.get("drop_draft") === "1") {
          staged.draft = null;
        }
        if (url.searchParams.has("recovery_from")) staged.recoveryFrom = url.searchParams.get("recovery_from");
        staged.dirty = true;
        json(response, 200, stagedView(staged));
        return;
      }
      if (action === "/draft") {
        if (method === "GET") {
          json(response, 200, { draft: staged.draft === null ? null : JSON.parse(staged.draft), updated_at: staged.draft === null ? null : "2026-12-19T00:00:00Z" });
          return;
        }
        if (method === "PUT") {
          staged.draft = (await readBody(request)).toString("utf8");
          json(response, 200, { id: staged.id, has_draft: true, updated_at: "2026-12-19T00:00:00Z" });
          return;
        }
        if (method === "DELETE") {
          staged.draft = null;
          json(response, 200, { id: staged.id, has_draft: false });
          return;
        }
      }
    }
    if (method === "GET" && route === `/documents/${doc.id}`) {
      const output = url.searchParams.get("recover") === "1" ? recoveryOutput() : null;
      json(response, 200, output ? stagedView(output) : docView());
      return;
    }
    if (method === "GET" && route === `/documents/${doc.id}/content`) {
      serveRange(request, response, state.working ?? fixturePdf);
      return;
    }
    if (method === "POST" && route === `/documents/${doc.id}/save`) {
      const body = await readBody(request);
      // Togavsu: a failed write changes nothing, so the retry starts clean and
      // writes exactly one version. The flag is one-shot.
      if (state.failNextSave) {
        state.failNextSave = false;
        apiError(response, 503, "SAVE_FAILED", "The write failed.");
        return;
      }
      if (state.newerVersion && url.searchParams.get("replace_version") !== state.newerVersion.version_id) {
        json(response, 409, {
          error: { code: "NEWER_VERSION", message: "This file has a newer version.", details: state.newerVersion },
        });
        return;
      }
      state.newerVersion = null;
      state.saves.push(new Uint8Array(body));
      // Save writes the working copy as a version and drops the draft.
      if (body.byteLength > 0) {
        fixturePdf = new Uint8Array(body);
      } else if (state.working) {
        fixturePdf = state.working;
      }
      state.working = null;
      state.draft = null;
      const versionId = `version-${state.versions.length + 1}`;
      state.versions.push({ id: versionId, bytes: fixturePdf });
      json(response, 200, { id: doc.id, file_id: doc.file_id, version_id: versionId });
      return;
    }
    if (method === "PUT" && route === `/documents/${doc.id}/working`) {
      // An empty body marks the working copy as unsaved work as it is.
      const body = await readBody(request);
      state.working = body.byteLength > 0 ? new Uint8Array(body) : state.working ?? fixturePdf;
      if (url.searchParams.get("drop_draft") === "1") {
        state.draft = null;
      }
      json(response, 200, docView());
      return;
    }
    if (route === `/documents/${doc.id}/draft`) {
      if (method === "GET") {
        json(response, 200, { draft: state.draft === null ? null : JSON.parse(state.draft), updated_at: state.draft === null ? null : "2026-12-19T00:00:00Z" });
        return;
      }
      if (method === "PUT") {
        state.draft = (await readBody(request)).toString("utf8");
        state.draftWrites += 1;
        json(response, 200, { id: doc.id, has_draft: true, updated_at: "2026-12-19T00:00:00Z" });
        return;
      }
      if (method === "DELETE") {
        state.draft = null;
        json(response, 200, { id: doc.id, has_draft: false });
        return;
      }
    }

    const hostMatch = /^\/host\/([a-z_]+)$/.exec(route);
    if (method === "POST" && hostMatch) {
      const command = hostMatch[1];
      const body = await readBody(request);
      if (command === "diagnostics_record_event") {
        json(response, 200, null);
        return;
      }
      if (command === "diagnostics_scrub_text") {
        json(response, 200, JSON.parse(body.toString("utf8") || "{}").text ?? "");
        return;
      }
      if (command === "path_ops_status") {
        json(response, 200, {
          ops: [],
          toolchain: { qpdf: false, ghostscript: false, ocrmypdf: false, node: false },
          filingSteps: {},
        });
        return;
      }
      if (command === "engine_start") {
        json(response, 200, { baseUrl: "/m/pdf/api/engine", authToken: "", disabled: true });
        return;
      }
      apiError(response, 404, "UNAVAILABLE", `${command} is not served by the smoke server.`);
      return;
    }

    apiError(response, 404, "NOT_FOUND");
  }

  function stagedView(staged) {
    return {
      id: staged.id,
      name: staged.name,
      size: staged.bytes.byteLength,
      matter_id: staged.published ? MATTER.id : null,
      file_id: staged.published ? `file-${staged.id}` : null,
      version_id: staged.published ? "version-1" : null,
      attorney_only: false,
      dirty: staged.dirty,
      has_draft: staged.draft !== null,
    };
  }

  function serveRange(request, response, bytes) {
    const range = /^bytes=(\d+)-(\d+)?$/.exec(request.headers.range ?? "");
    if (!range) {
      response.writeHead(200, apiHeaders({ "Content-Type": "application/pdf", "Content-Length": String(bytes.byteLength) }));
      response.end(Buffer.from(bytes));
      return;
    }
    const start = Number(range[1]);
    const end = Math.min(range[2] === undefined ? bytes.byteLength - 1 : Number(range[2]), bytes.byteLength - 1);
    if (start >= bytes.byteLength || start > end) {
      response.writeHead(416, apiHeaders({ "Content-Range": `bytes */${bytes.byteLength}` }));
      response.end();
      return;
    }
    response.writeHead(206, apiHeaders({
      "Content-Type": "application/pdf",
      "Content-Range": `bytes ${start}-${end}/${bytes.byteLength}`,
      "Content-Length": String(end - start + 1),
    }));
    response.end(Buffer.from(bytes.subarray(start, end + 1)));
  }

  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address();
  const origin = `http://127.0.0.1:${typeof address === "object" && address ? address.port : 0}`;

  return {
    origin,
    state,
    /** Puts the document back as it started: the fixture, no draft, no autosaved bytes. */
    resetDocument: () => {
      fixturePdf = initialPdf;
      state.working = null;
      state.draft = null;
      state.staged.clear();
      state.closed.length = 0;
      state.recoveryClaims.clear();
      state.largeDocumentThreshold = 52_428_800;
      // Togavsu: back to the one original version, and the save-failure knob off.
      state.versions = [{ id: "version-1", bytes: initialPdf }];
      state.failNextSave = false;
      state.newerVersion = null;
    },
    // Togavsu: synthesize the result of a page operation with a source link.
    stageRecoveryOutput: (bytes) => {
      const id = `staged-${++stagedCounter}`;
      state.staged.set(id, { id, name: "Recovered Exhibit.pdf", bytes, dirty: true, draft: null, published: false, recoveryFrom: doc.id });
      return id;
    },
    close: () => new Promise((resolve) => server.close(() => resolve())),
  };
}
