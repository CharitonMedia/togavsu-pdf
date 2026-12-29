// Togavsu: new file. HTTP client for the module server (docs/contracts/host-api.md).
// Every request carries the context token header. The token lives only in
// this closure: it is never put in a URL, a log or storage.

import { readNdjson } from "./ndjson";

export const CONTEXT_HEADER = "X-Togavsu-Context-Token";

/** Default module API base; the app is served at /m/pdf/app/. */
export const DEFAULT_API_BASE = "/m/pdf/api";

export type FetchLike = (input: string, init?: RequestInit) => Promise<Response>;

/** Error from the module server, `{"error": {"code", "message"}}`, some with `"details"`. */
export class TogavsuApiError extends Error {
  constructor(
    readonly code: string,
    message: string,
    readonly status: number,
    readonly details: unknown = null,
  ) {
    super(message);
    this.name = "TogavsuApiError";
  }
}

export interface MatterSummary {
  id: string;
  number: string;
  name: string;
}

export interface MatterFile {
  file_id: string;
  version_id: string;
  name: string;
  size: number;
  attorney_only: boolean;
  updated_at: string;
}

/** Which files a matter file list holds: PDFs only, or every file. */
export type MatterFileType = "pdf" | "any";

export interface WorkspaceDocument {
  id: string;
  name: string;
  size: number;
  matter_id: string | null;
  file_id: string | null;
  version_id: string | null;
  attorney_only: boolean;
  dirty?: boolean;
  /** Togavsu autosave: the document has autosaved unsaved edits. */
  has_draft?: boolean;
  sha256?: string;
}

/** `GET /documents/{id}/draft`: the autosaved edits, or null. */
export interface DocumentDraft {
  draft: unknown;
  updated_at: string | null;
}

/** `GET /config`, with the server's names. */
export interface ModuleConfigResponse {
  default_pack?: unknown;
  ocr_languages?: unknown;
  large_doc_threshold_bytes?: unknown;
  node_lane_max_bytes?: unknown;
  max_input_bytes?: unknown;
}

/** One firm value as `GET /packs/{id}` lists it. */
export interface PackFirmValue {
  pointer: string;
  value: unknown;
  changed_by: string;
  changed_by_name?: string | null;
  changed_at: string;
}

/** `GET /packs/{id}`: the pack as shipped (or the firm pack) and its firm values. */
export interface PackResponse {
  id: string;
  source: "bundled" | "firm";
  pack: unknown;
  firm_values: PackFirmValue[];
}

/** Keepalive bodies are capped at 64 KiB by browsers; stay under it. */
export const KEEPALIVE_MAX_BYTES = 60 * 1024;

export interface SavedDocument {
  id: string;
  file_id: string;
  version_id: string;
}

/** The version a `NEWER_VERSION` refusal names: saved after the one the person opened. */
export interface NewerVersion {
  version_id: string;
  number: number;
  saved_at: string;
  saved_by_name: string;
}

/** Reads a save's `NEWER_VERSION` refusal, or null for any other error. */
export function newerVersionFrom(error: unknown): NewerVersion | null {
  if (!(error instanceof TogavsuApiError) || error.code !== "NEWER_VERSION") {
    return null;
  }
  const { version_id, number, saved_at, saved_by_name } = (error.details ?? {}) as Partial<NewerVersion>;
  if (!version_id) {
    return null;
  }
  return { version_id, number: number ?? 0, saved_at: saved_at ?? "", saved_by_name: saved_by_name ?? "" };
}

export interface JobStreamHandlers {
  onEvent: (event: string, payload: unknown) => void;
}

export interface TogavsuApi {
  readonly apiBase: string;
  /** Raw request with the context header; throws `TogavsuApiError` on 4xx/5xx. */
  request(path: string, init?: RequestInit): Promise<Response>;
  /**
   * Like `request`, but a 4xx/5xx answer comes back as the response for the
   * caller to read (it still throws when the module can't be reached).
   */
  rawRequest(path: string, init?: RequestInit): Promise<Response>;
  json<T>(path: string, init?: RequestInit): Promise<T>;
  /**
   * Fetch for an absolute URL under this API's `/engine` path, with the
   * context header. Any other URL is refused so the token can't leak.
   */
  engineFetch(input: string, init?: RequestInit): Promise<Response>;
  /** Follows a job's NDJSON progress stream until its result or error. */
  followJob(jobId: string, handlers: JobStreamHandlers): Promise<unknown>;
  listMatters(query?: string): Promise<MatterSummary[]>;
  /**
   * Files on a matter. `type: "pdf"` (the default) lists PDFs only; `"any"`
   * lists every file, for pickers that need package ZIPs and manifests.
   */
  listMatterFiles(matterId: string, options?: { type?: MatterFileType }): Promise<MatterFile[]>;
  openDocument(fileId: string, versionId?: string): Promise<WorkspaceDocument>;
  /** The viewer's open documents, last used first. */
  listDocuments(): Promise<WorkspaceDocument[]>;
  getDocument(id: string, recover?: boolean): Promise<WorkspaceDocument>;
  // Togavsu: browser tabs claim a workspace document before restoring it.
  claimRecovery(id: string, tabId: string, takeOver: boolean): Promise<void>;
  releaseRecovery(id: string, tabId: string): Promise<void>;
  readContent(id: string, range?: { offset: number; length: number }): Promise<ArrayBuffer>;
  /** `replaceVersion`: the newer version (from a `NEWER_VERSION` refusal) to save on top of. */
  saveDocument(id: string, bytes: Uint8Array, replaceVersion?: string): Promise<SavedDocument>;
  saveDocumentAs(
    id: string,
    target: { matterId: string; name: string },
    bytes?: Uint8Array,
  ): Promise<SavedDocument>;
  closeDocument(id: string): Promise<void>;
  uploadBegin(name: string, size: number): Promise<string>;
  uploadChunk(uploadId: string, offset: number, chunk: Uint8Array): Promise<void>;
  uploadFinish(uploadId: string): Promise<WorkspaceDocument>;
  uploadAbort(uploadId: string): Promise<void>;
  /** Uploads bytes whole as an unsaved document. */
  uploadBytes(name: string, bytes: Uint8Array): Promise<WorkspaceDocument>;
  loadPrefs(): Promise<Record<string, string>>;
  putPref(key: string, value: string): Promise<void>;
  deletePref(key: string): Promise<void>;
  /** One-time print URL for a document's working copy or for given bytes. */
  printUrl(source: { documentId: string } | { bytes: Uint8Array; name: string }): Promise<string>;
  /** `GET /config`. */
  loadConfig(): Promise<ModuleConfigResponse | null>;
  /** `GET /packs/{id}`. */
  getPack(id: string): Promise<PackResponse>;
  /** Autosave: new bytes into the working copy, with no version written. */
  putWorking(id: string, bytes: Uint8Array, options?: { keepalive?: boolean; dropDraft?: boolean }): Promise<WorkspaceDocument>;
  /**
   * Autosave: marks the working copy as holding unsaved work without changing
   * its bytes (an empty `PUT /documents/{id}/working`).
   */
  markUnsaved(id: string, options?: { keepalive?: boolean; recoveryFrom?: string }): Promise<WorkspaceDocument>;
  /** Autosave: the document's draft (unsaved edits), or null. */
  getDraft(id: string): Promise<DocumentDraft>;
  /** Autosave: store the draft, already serialized as JSON. */
  putDraft(id: string, json: string, options?: { keepalive?: boolean }): Promise<void>;
  deleteDraft(id: string, options?: { keepalive?: boolean }): Promise<void>;
}

/** Upload chunk size; the same 8 MiB the desktop drop staging used. */
export const UPLOAD_CHUNK_BYTES = 8 * 1024 * 1024;

export function createTogavsuApi(options: {
  contextToken: string | null;
  apiBase?: string | undefined;
  fetch?: FetchLike | undefined;
}): TogavsuApi {
  const apiBase = (options.apiBase ?? DEFAULT_API_BASE).replace(/\/+$/, "");
  const doFetch: FetchLike = options.fetch ?? ((input, init) => globalThis.fetch(input, init));
  const token = options.contextToken;

  async function rawRequest(path: string, init: RequestInit = {}): Promise<Response> {
    const headers = new Headers(init.headers);
    if (token) {
      headers.set(CONTEXT_HEADER, token);
    }
    let response: Response;
    try {
      // Cross-origin from the sandboxed frame: no cookies, the token is the auth.
      response = await doFetch(`${apiBase}${path}`, { ...init, headers, credentials: "omit" });
    } catch (error) {
      throw new TogavsuApiError(
        "NETWORK",
        error instanceof Error && error.message
          ? `The PDF module could not be reached: ${error.message}`
          : "The PDF module could not be reached.",
        0,
      );
    }
    return response;
  }

  async function request(path: string, init: RequestInit = {}): Promise<Response> {
    const response = await rawRequest(path, init);
    if (!response.ok) {
      throw await toApiError(response);
    }
    return response;
  }

  async function json<T>(path: string, init?: RequestInit): Promise<T> {
    const response = await request(path, init);
    if (response.status === 204) {
      return undefined as T;
    }
    const text = await response.text();
    return (text ? JSON.parse(text) : undefined) as T;
  }

  function jsonInit(method: string, body: unknown): RequestInit {
    return {
      method,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    };
  }

  function pdfInit(method: string, bytes: Uint8Array): RequestInit {
    return {
      method,
      headers: { "Content-Type": "application/pdf" },
      body: new Blob([new Uint8Array(bytes)], { type: "application/pdf" }),
    };
  }

  async function followJob(jobId: string, handlers: JobStreamHandlers): Promise<unknown> {
    const response = await request(`/jobs/${encodeURIComponent(jobId)}/events`, {
      headers: { Accept: "application/x-ndjson" },
    });
    if (response.body) {
      for await (const line of readNdjson(response.body)) {
        if (!line || typeof line !== "object") {
          continue;
        }
        const record = line as Record<string, unknown>;
        if ("error" in record) {
          throw errorFromBody(record, 500);
        }
        if ("result" in record) {
          return record.result;
        }
        if (typeof record.event === "string") {
          handlers.onEvent(record.event, record.payload);
        }
      }
    }
    // The stream ended without a final line: ask for the job's state once.
    const status = await json<{ status?: string; result?: unknown; error?: unknown }>(
      `/jobs/${encodeURIComponent(jobId)}`,
    );
    if (status && "result" in status && status.result !== undefined) {
      return status.result;
    }
    if (status && status.error !== undefined) {
      throw errorFromBody(status as Record<string, unknown>, 500);
    }
    throw new TogavsuApiError("JOB_INCOMPLETE", "The job ended without a result.", 500);
  }

  async function engineFetch(input: string, init: RequestInit = {}): Promise<Response> {
    const base = typeof document !== "undefined" ? document.baseURI : "http://localhost/";
    const url = new URL(input, base);
    const engineBase = new URL(`${apiBase}/engine`, base);
    if (url.origin !== engineBase.origin || !url.pathname.startsWith(`${engineBase.pathname}/`)) {
      throw new TypeError("The engine client asked for a URL outside the module's engine path.");
    }
    const headers = new Headers(init.headers);
    if (token) {
      headers.set(CONTEXT_HEADER, token);
    }
    return doFetch(url.href, { ...init, headers, credentials: "omit" });
  }

  const api: TogavsuApi = {
    apiBase,
    request,
    rawRequest,
    json,
    engineFetch,
    followJob,
    listMatters(query) {
      const search = query ? `?query=${encodeURIComponent(query)}` : "";
      return json<MatterSummary[]>(`/matters${search}`);
    },
    listMatterFiles(matterId, options) {
      // Only the PDF filter goes in the query; "any" asks for every file.
      const filter = (options?.type ?? "pdf") === "pdf" ? "?type=pdf" : "";
      return json<MatterFile[]>(`/matters/${encodeURIComponent(matterId)}/files${filter}`);
    },
    openDocument(fileId, versionId) {
      return json<WorkspaceDocument>(
        "/documents",
        jsonInit("POST", versionId ? { file_id: fileId, version_id: versionId } : { file_id: fileId }),
      );
    },
    listDocuments() {
      return json<WorkspaceDocument[]>("/documents");
    },
    getDocument(id, recover) {
      return json<WorkspaceDocument>(`/documents/${encodeURIComponent(id)}${recover ? "?recover=1" : ""}`);
    },
    // Togavsu: the tab ID is a coordination key, scoped by the viewer token.
    async claimRecovery(id, tabId, takeOver) {
      const query = new URLSearchParams({ tab_id: tabId });
      if (takeOver) query.set("take_over", "1");
      await request(`/documents/${encodeURIComponent(id)}/recovery-claim?${query}`, { method: "PUT" });
    },
    async releaseRecovery(id, tabId) {
      const query = new URLSearchParams({ tab_id: tabId });
      await request(`/documents/${encodeURIComponent(id)}/recovery-claim?${query}`, { method: "DELETE", keepalive: true });
    },
    async readContent(id, range) {
      const headers: Record<string, string> = {};
      if (range) {
        if (range.length <= 0) {
          return new ArrayBuffer(0);
        }
        headers.Range = `bytes=${range.offset}-${range.offset + range.length - 1}`;
      }
      const response = await request(`/documents/${encodeURIComponent(id)}/content`, { headers });
      return response.arrayBuffer();
    },
    saveDocument(id, bytes, replaceVersion) {
      const query = replaceVersion ? `?replace_version=${encodeURIComponent(replaceVersion)}` : "";
      return json<SavedDocument>(`/documents/${encodeURIComponent(id)}/save${query}`, pdfInit("POST", bytes));
    },
    saveDocumentAs(id, target, bytes) {
      const query = `?matter_id=${encodeURIComponent(target.matterId)}&name=${encodeURIComponent(target.name)}`;
      const path = `/documents/${encodeURIComponent(id)}/save-as${query}`;
      return json<SavedDocument>(path, bytes ? pdfInit("POST", bytes) : { method: "POST" });
    },
    async closeDocument(id) {
      await request(`/documents/${encodeURIComponent(id)}`, { method: "DELETE" });
    },
    async uploadBegin(name, size) {
      const result = await json<{ upload_id: string }>("/uploads", jsonInit("POST", { name, size }));
      return result.upload_id;
    },
    async uploadChunk(uploadId, offset, chunk) {
      // The offset goes in the query: the core's preflight answer doesn't allow
      // the X-Upload-Offset header from the frame.
      await request(`/uploads/${encodeURIComponent(uploadId)}?offset=${offset}`, {
        method: "PUT",
        headers: { "Content-Type": "application/octet-stream" },
        body: new Blob([new Uint8Array(chunk)]),
      });
    },
    uploadFinish(uploadId) {
      return json<WorkspaceDocument>(`/uploads/${encodeURIComponent(uploadId)}/finish`, { method: "POST" });
    },
    async uploadAbort(uploadId) {
      await request(`/uploads/${encodeURIComponent(uploadId)}`, { method: "DELETE" });
    },
    async uploadBytes(name, bytes) {
      const uploadId = await api.uploadBegin(name, bytes.byteLength);
      try {
        for (let offset = 0; offset < bytes.byteLength; offset += UPLOAD_CHUNK_BYTES) {
          await api.uploadChunk(
            uploadId,
            offset,
            bytes.subarray(offset, Math.min(offset + UPLOAD_CHUNK_BYTES, bytes.byteLength)),
          );
        }
        return await api.uploadFinish(uploadId);
      } catch (error) {
        await api.uploadAbort(uploadId).catch(() => undefined);
        throw error;
      }
    },
    loadPrefs() {
      return json<Record<string, string>>("/prefs");
    },
    async putPref(key, value) {
      await request(`/prefs/${encodeURIComponent(key)}`, {
        method: "PUT",
        headers: { "Content-Type": "text/plain; charset=utf-8" },
        body: value,
        // Lets a write made just before a reload finish; keepalive bodies are
        // capped at 64 KiB, so large values (signatures) go without it.
        keepalive: value.length < 60_000,
      });
    },
    async deletePref(key) {
      await request(`/prefs/${encodeURIComponent(key)}`, { method: "DELETE" });
    },
    async printUrl(source) {
      const result = "documentId" in source
        ? await json<{ url: string }>(`/documents/${encodeURIComponent(source.documentId)}/print`, { method: "POST" })
        : await json<{ url: string }>(`/print?name=${encodeURIComponent(source.name)}`, pdfInit("POST", source.bytes));
      return result.url;
    },
    loadConfig() {
      return json<ModuleConfigResponse | null>("/config");
    },
    getPack(id) {
      return json<PackResponse>(`/packs/${encodeURIComponent(id)}`);
    },
    putWorking(id, bytes, options) {
      // drop_draft: the bytes hold the draft's edits, so the module drops the draft with them.
      const query = options?.dropDraft ? "?drop_draft=1" : "";
      return json<WorkspaceDocument>(`/documents/${encodeURIComponent(id)}/working${query}`, {
        ...pdfInit("PUT", bytes),
        keepalive: Boolean(options?.keepalive) && bytes.byteLength < KEEPALIVE_MAX_BYTES,
      });
    },
    markUnsaved(id, options) {
      // Togavsu: a streamed operation output can lead back to the source version.
      const query = options?.recoveryFrom ? `?recovery_from=${encodeURIComponent(options.recoveryFrom)}` : "";
      return json<WorkspaceDocument>(`/documents/${encodeURIComponent(id)}/working${query}`, {
        method: "PUT",
        keepalive: Boolean(options?.keepalive),
      });
    },
    getDraft(id) {
      return json<DocumentDraft>(`/documents/${encodeURIComponent(id)}/draft`);
    },
    async putDraft(id, body, options) {
      await request(`/documents/${encodeURIComponent(id)}/draft`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body,
        keepalive: Boolean(options?.keepalive) && body.length < KEEPALIVE_MAX_BYTES,
      });
    },
    async deleteDraft(id, options) {
      await request(`/documents/${encodeURIComponent(id)}/draft`, {
        method: "DELETE",
        keepalive: Boolean(options?.keepalive),
      });
    },
  };
  return api;
}

async function toApiError(response: Response): Promise<TogavsuApiError> {
  let body: unknown;
  try {
    body = await response.json();
  } catch {
    body = null;
  }
  if (body && typeof body === "object") {
    return errorFromBody(body as Record<string, unknown>, response.status);
  }
  return new TogavsuApiError(
    response.status === 404 ? "NOT_FOUND" : `HTTP_${response.status}`,
    `The PDF module answered ${response.status}.`,
    response.status,
  );
}

function errorFromBody(body: Record<string, unknown>, status: number): TogavsuApiError {
  const error = body.error;
  if (error && typeof error === "object") {
    const { code, message, details } = error as { code?: unknown; message?: unknown; details?: unknown };
    return new TogavsuApiError(
      typeof code === "string" ? code : `HTTP_${status}`,
      typeof message === "string" && message ? message : "The PDF module reported an error.",
      status,
      details ?? null,
    );
  }
  if (typeof error === "string") {
    return new TogavsuApiError(`HTTP_${status}`, error, status);
  }
  return new TogavsuApiError(`HTTP_${status}`, "The PDF module reported an error.", status);
}
