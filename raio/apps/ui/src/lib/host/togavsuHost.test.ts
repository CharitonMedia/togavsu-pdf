// @vitest-environment jsdom
// Togavsu: new file. Tests for the Togavsu host: command mapping, the context
// header, NDJSON job progress, pickers and error mapping.
import { afterEach, describe, expect, it, vi } from "vitest";
import { createTogavsuHost, HostCommandError, publishedOutputsAsNames } from "./togavsuHost";
import type { TogavsuPickers } from "./togavsuPickers";
import { CONTEXT_HEADER } from "./togavsuApi";
import {
  bodyJson,
  createFakeFetch,
  errorResponse,
  jsonResponse,
  ndjsonResponse,
  type RecordedRequest,
  type Route,
} from "./fakeModuleApi";

const TOKEN = "ctx-token-123";
const MATTER = { id: "m-1", number: "2026-0001", name: "Sample v. Placeholder" };
const FILE = {
  file_id: "f-1",
  version_id: "v-1",
  name: "Complaint.pdf",
  size: 1200,
  attorney_only: false,
  updated_at: "2026-12-18T00:00:00Z",
};
const DOC = {
  id: "doc-1",
  name: "Complaint.pdf",
  size: 1200,
  matter_id: "m-1",
  file_id: "f-1",
  version_id: "v-1",
  attorney_only: false,
};

function pickers(overrides: Partial<TogavsuPickers> = {}): TogavsuPickers {
  return {
    pickMatterFiles: vi.fn(async () => [{ matter: MATTER, file: FILE }]),
    pickMatter: vi.fn(async () => MATTER),
    pickSaveTarget: vi.fn(async ({ suggestedName }) => ({ matter: MATTER, name: suggestedName })),
    chooseForNewerVersion: vi.fn(async () => null),
    ...overrides,
  };
}

let allRequests: RecordedRequest[] = [];

function setup(routes: Record<string, Route>, pickerOverrides: Partial<TogavsuPickers> = {}, startupDocumentId: string | null = null) {
  const fake = createFakeFetch(routes);
  allRequests = fake.requests;
  const picker = pickers(pickerOverrides);
  const host = createTogavsuHost({
    contextToken: TOKEN,
    pickers: picker,
    apiBase: "/m/pdf/api",
    fetch: fake.fetch,
    startupDocumentId,
    baseUri: "http://module.test/m/pdf/app/",
  });
  return { host, requests: fake.requests, picker };
}

afterEach(() => {
  // Every request carries the context header, and the token never lands in a URL.
  for (const request of allRequests) {
    expect(request.headers.get(CONTEXT_HEADER)).toBe(TOKEN);
    expect(request.url).not.toContain(TOKEN);
  }
  allRequests = [];
});

describe("togavsu host: remote commands", () => {
  it("posts a host command as JSON and returns the JSON answer", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/host/path_op_page_count": () => jsonResponse({ pageCount: 7 }),
    });
    await expect(host.invoke("path_op_page_count", { grant: "doc-1" })).resolves.toEqual({ pageCount: 7 });
    expect(requests).toHaveLength(1);
    expect(requests[0]!.headers.get("Content-Type")).toBe("application/json");
    expect(bodyJson(requests[0]!)).toEqual({ grant: "doc-1" });
  });

  it("sends host commands as JSON with no x-raio headers (the core's preflight refuses them)", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/host/path_op_compress": () => jsonResponse({ ok: true }),
    });
    await host.invoke("path_op_compress", { grant: "doc-1" }, { headers: { "x-raio-file-name": "a.pdf" } });
    expect(requests[0]!.headers.get("Content-Type")).toBe("application/json");
    expect(requests[0]!.headers.get("x-raio-file-name")).toBeNull();
    // A raw-body command the module doesn't serve fails here without a request.
    await expect(host.invoke("path_op_apply_edits", new Uint8Array([37, 80, 68, 70])))
      .rejects.toMatchObject({ code: "UNAVAILABLE" });
    expect(requests).toHaveLength(1);
  });

  it("follows a job's NDJSON stream, hands events to listeners and returns the result", async () => {
    const { host } = setup({
      "POST /m/pdf/api/host/path_op_ocr": () => jsonResponse({ job_id: "job-9" }, 202),
      "GET /m/pdf/api/jobs/job-9/events": () => ndjsonResponse([
        { event: "raiopdf-ocr-progress", payload: { jobToken: "job-9", completed: 1, total: 2 } },
        { event: "raiopdf-ocr-progress", payload: { jobToken: "job-9", completed: 2, total: 2 } },
        { event: "other-event", payload: {} },
        { result: { outputGrant: "doc-2", verifiedPages: 2 } },
      ], 7),
    });
    const seen: unknown[] = [];
    const unlisten = await host.listen<{ completed: number }>("raiopdf-ocr-progress", (event) => {
      seen.push(event.payload.completed);
    });
    await expect(host.invoke("path_op_ocr", { grant: "doc-1", jobToken: "job-9" })).resolves.toEqual({
      outputGrant: "doc-2",
      verifiedPages: 2,
    });
    expect(seen).toEqual([1, 2]);
    unlisten();
  });

  it("rejects with the job's error code when the stream ends in an error", async () => {
    const { host } = setup({
      "POST /m/pdf/api/host/path_op_redact_areas": () => jsonResponse({ job_id: "job-3" }, 202),
      "GET /m/pdf/api/jobs/job-3/events": () => ndjsonResponse([
        { error: { code: "VERIFY_FAILED", message: "Redaction could not be verified." } },
      ]),
    });
    const failure = host.invoke("path_op_redact_areas", { grant: "doc-1" });
    await expect(failure).rejects.toBeInstanceOf(HostCommandError);
    await expect(failure).rejects.toMatchObject({ code: "VERIFY_FAILED", message: "Redaction could not be verified." });
  });

  it("asks for the job state when the stream closes without a final line", async () => {
    const { host } = setup({
      "POST /m/pdf/api/host/batch_cleanup": () => jsonResponse({ job_id: "job-4" }, 202),
      "GET /m/pdf/api/jobs/job-4/events": () => ndjsonResponse([]),
      "GET /m/pdf/api/jobs/job-4": () => jsonResponse({ status: "done", result: { files: [] } }),
    });
    await expect(host.invoke("batch_cleanup", { inputGrants: [], outputDir: "togavsu-matter:m-1", operations: {} }))
      .resolves.toEqual({ files: [] });
  });

  it("answers desktop-only commands as unavailable without a request", async () => {
    const { host, requests } = setup({});
    for (const command of ["open_in_new_window", "print_pdf", "word_convert_docx", "mcp_status", "set_unsaved_state"]) {
      await expect(host.invoke(command, {})).rejects.toMatchObject({ code: "UNAVAILABLE" });
    }
    expect(requests).toHaveLength(0);
  });

  it("maps the server's 404 UNAVAILABLE to the same unavailable error", async () => {
    const { host } = setup({
      "POST /m/pdf/api/host/some_new_command": () => errorResponse(404, "UNAVAILABLE"),
    });
    await expect(host.invoke("some_new_command", {})).rejects.toMatchObject({ code: "UNAVAILABLE" });
  });

  it("returns the engine base URL from engine_start", async () => {
    const { host } = setup({
      "POST /m/pdf/api/host/engine_start": () =>
        jsonResponse({ baseUrl: "/m/pdf/api/engine", authToken: "", disabled: false }),
    });
    await expect(host.invoke("engine_start")).resolves.toMatchObject({ baseUrl: "/m/pdf/api/engine" });
    await expect(host.invoke("engine_stop")).resolves.toBeNull();
  });
});

describe("togavsu host: files and pickers", () => {
  it("opens a picked matter file as a workspace document", async () => {
    const { host, requests, picker } = setup({
      "POST /m/pdf/api/documents": () => jsonResponse(DOC),
    });
    const opened = await host.invoke<Record<string, unknown>>("open_pdf_dialog");
    expect(picker.pickMatterFiles).toHaveBeenCalledWith(expect.objectContaining({ multiple: false }));
    expect(bodyJson(requests[0]!)).toEqual({ file_id: "f-1", version_id: "v-1" });
    expect(opened).toMatchObject({ bytesToken: "doc-1", fileGrant: "doc-1", name: "Complaint.pdf", sizeBytes: 1200 });
  });

  it("streams a document at or over the large-document threshold", async () => {
    const big = { ...DOC, size: 200 * 1024 * 1024 };
    const { host } = setup({ "POST /m/pdf/api/documents": () => jsonResponse(big) });
    await expect(host.invoke("open_pdf_dialog")).resolves.toMatchObject({ bytesToken: null, fileGrant: "doc-1" });
  });

  it("lists PDFs by default and every file when asked", async () => {
    const { host, requests } = setup({
      "GET /m/pdf/api/matters/m-1/files": () => jsonResponse([FILE]),
    });
    await host.api.listMatterFiles("m-1");
    await host.api.listMatterFiles("m-1", { type: "any" });
    expect(requests.map((request) => request.url)).toEqual([
      "/m/pdf/api/matters/m-1/files?type=pdf",
      "/m/pdf/api/matters/m-1/files",
    ]);
  });

  it("asks the continuation picker for every file, then keeps packages and manifests", async () => {
    const { host, picker } = setup({
      "POST /m/pdf/api/host/read_production_continuation": () => jsonResponse({ nextNumber: 3 }),
    }, {
      pickMatter: vi.fn(async () => MATTER),
      pickMatterFiles: vi.fn(async () => [{ matter: MATTER, file: { ...FILE, name: "Production.zip" } }]),
    });
    const target = await host.invoke<{ grant: string }>("pick_output_directory");
    await expect(host.invoke("read_production_continuation", { directoryGrant: target!.grant }))
      .resolves.toEqual({ nextNumber: 3 });
    const options = vi.mocked(picker.pickMatterFiles).mock.calls[0]![0];
    expect(options.fileType).toBe("any");
    expect(options.accept?.({ ...FILE, name: "Production.zip" })).toBe(true);
    expect(options.accept?.({ ...FILE, name: "manifest.json" })).toBe(true);
    expect(options.accept?.(FILE)).toBe(false);
  });

  it("returns null when the open picker is cancelled", async () => {
    const { host, requests } = setup({}, { pickMatterFiles: vi.fn(async () => null) });
    await expect(host.invoke("open_pdf_dialog")).resolves.toBeNull();
    expect(requests).toHaveLength(0);
  });

  it("opens the startup document once", async () => {
    const { host } = setup({
      "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
      "GET /m/pdf/api/documents": () => jsonResponse([{ ...DOC, dirty: true }]),
    }, {}, "doc-1");
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: "doc-1" });
    await expect(host.invoke("take_startup_pdf")).resolves.toBeNull();
  });

  it("opens again, after the startup document, every document made in the app with autosaved work", async () => {
    const draft = { version: 1, value: { editing: { pendingEdits: [], importedAnnotIds: [], formValues: {} }, pendingRedactions: [] } };
    const { host } = setup({
      "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
      "GET /m/pdf/api/documents": () => jsonResponse([
        { ...DOC, id: "merged", name: "Merged.pdf", file_id: null, dirty: true, has_draft: false },
        // A matter file opens from the matter, and a clean upload has nothing to bring back.
        { ...DOC, id: "doc-2", dirty: true, has_draft: true },
        { ...DOC, id: "dropped", name: "Dropped.pdf", file_id: null, dirty: false, has_draft: false },
        { ...DOC, id: "extract", name: "Extracted Pages.pdf", file_id: null, dirty: false, has_draft: true },
        // The startup document isn't opened twice.
        { ...DOC, id: "doc-1", file_id: null, dirty: true },
      ]),
      "GET /m/pdf/api/documents/extract/draft": () => jsonResponse({ draft, updated_at: "2026-12-19T00:00:00Z" }),
      "PUT /m/pdf/api/documents/merged/recovery-claim": () => jsonResponse({ id: "merged" }),
      "PUT /m/pdf/api/documents/extract/recovery-claim": () => jsonResponse({ id: "extract" }),
    }, {}, "doc-1");
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: "doc-1" });
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: "merged", name: "Merged.pdf" });
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: "extract", name: "Extracted Pages.pdf" });
    await expect(host.invoke("take_startup_pdf")).resolves.toBeNull();
    expect(host.autosave.takeRestore("merged")).toEqual({ documentId: "merged", dirty: true, draft: null });
    expect(host.autosave.takeRestore("extract")).toMatchObject({ documentId: "extract", dirty: false });
  });

  it("moves on to the next recovered document when one can't be read", async () => {
    const { host } = setup({
      "GET /m/pdf/api/documents": () => jsonResponse([
        { ...DOC, id: "broken", file_id: null, dirty: false, has_draft: true },
        { ...DOC, id: "merged", name: "Merged.pdf", file_id: null, dirty: true },
      ]),
      "GET /m/pdf/api/documents/broken/draft": () => errorResponse(422, "INVALID_INPUT", "bad draft"),
      "PUT /m/pdf/api/documents/broken/recovery-claim": () => jsonResponse({ id: "broken" }),
      "DELETE /m/pdf/api/documents/broken/recovery-claim": () => jsonResponse({ released: true }),
      "PUT /m/pdf/api/documents/merged/recovery-claim": () => jsonResponse({ id: "merged" }),
    });
    await expect(host.invoke("take_startup_pdf")).rejects.toMatchObject({ code: "INVALID_INPUT" });
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: "merged" });
    await expect(host.invoke("take_startup_pdf")).resolves.toBeNull();
  });

  // Togavsu: a streamed output replaces its source at startup and is claimed once.
  it("reopens the source as its recovered output, without opening that output twice", async () => {
    const output = { ...DOC, id: "output", file_id: null, dirty: true, size: 100_000_000 };
    const { host } = setup({
      "GET /m/pdf/api/documents/doc-1": (request) => {
        expect(new URL(request.url, "http://module.test").searchParams.get("recover")).toBe("1");
        return jsonResponse(output);
      },
      "PUT /m/pdf/api/documents/output/recovery-claim": () => jsonResponse({ id: output.id }),
      "GET /m/pdf/api/documents": () => jsonResponse([DOC, output]),
    }, {}, "doc-1");
    await expect(host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: output.id, bytesToken: null });
    expect(host.autosave.takeRestore(output.id)).toMatchObject({ dirty: true });
    await expect(host.invoke("take_startup_pdf")).resolves.toBeNull();
  });

  // Togavsu: a second frame skips a document until the first tab releases it.
  it("claims a recovered document in only one browser tab", async () => {
    const output = { ...DOC, id: "output", file_id: null, dirty: true };
    let owner: string | null = null;
    const tabId = (request: RecordedRequest) => new URL(request.url, "http://module.test").searchParams.get("tab_id");
    const routes = {
      "GET /m/pdf/api/documents": () => jsonResponse([output]),
      "PUT /m/pdf/api/documents/output/recovery-claim": (request: RecordedRequest) => {
        if (owner && owner !== tabId(request)) return errorResponse(409, "RECOVERY_CLAIMED");
        owner = tabId(request);
        return jsonResponse({ id: output.id });
      },
      "DELETE /m/pdf/api/documents/output/recovery-claim": (request: RecordedRequest) => {
        if (owner === tabId(request)) owner = null;
        return jsonResponse({ released: true });
      },
    };
    const first = setup(routes).host;
    const second = setup(routes).host;
    await expect(first.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: output.id });
    await expect(second.invoke("take_startup_pdf")).resolves.toBeNull();
    first.autosave.setOpenDocuments([output.id]);
    first.autosave.setOpenDocuments([]);
    await vi.waitFor(() => expect(owner).toBeNull());
    await expect(setup(routes).host.invoke("take_startup_pdf")).resolves.toMatchObject({ fileGrant: output.id });
  });

  // Togavsu: a failed byte read happens before the document enters the tab list.
  it("releases a recovery claim when the initial content read fails", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/documents": () => jsonResponse({ ...DOC, dirty: true }),
      "PUT /m/pdf/api/documents/doc-1/recovery-claim": () => jsonResponse({ id: DOC.id }),
      "DELETE /m/pdf/api/documents/doc-1/recovery-claim": () => jsonResponse({ released: true }),
      "GET /m/pdf/api/documents/doc-1/content": () => errorResponse(502, "CONTENT_UNAVAILABLE"),
    });
    await expect(host.invoke("open_pdf_dialog")).resolves.toMatchObject({ bytesToken: DOC.id });
    await expect(host.invoke("read_opened_pdf_bytes", { token: DOC.id })).rejects.toMatchObject({ code: "CONTENT_UNAVAILABLE" });
    expect(requests.at(-1)).toMatchObject({ method: "DELETE", url: expect.stringContaining("/recovery-claim?tab_id=") });
    expect(host.autosave.takeRestore(DOC.id)).toBeNull();
  });

  it("reads byte ranges with a Range header and maps 416 to OUT_OF_BOUNDS", async () => {
    const { host, requests } = setup({
      "GET /m/pdf/api/documents/doc-1/content": (request) =>
        request.headers.get("Range") === "bytes=100-149"
          ? new Response(new Uint8Array(50), { status: 206 })
          : errorResponse(416, "RANGE"),
    });
    const bytes = await host.invoke<ArrayBuffer>("read_pdf_range", { grant: "doc-1", offset: 100, length: 50 });
    expect(bytes.byteLength).toBe(50);
    expect(requests[0]!.headers.get("Range")).toBe("bytes=100-149");
    await expect(host.invoke("read_pdf_range", { grant: "doc-1", offset: 9000, length: 5 }))
      .rejects.toMatchObject({ code: "OUT_OF_BOUNDS" });
  });

  it("saves a new version, and asks for a matter when the document needs Save As", async () => {
    const { host, requests, picker } = setup({
      "POST /m/pdf/api/documents/doc-1/save": () => jsonResponse({ id: "doc-1", file_id: "f-1", version_id: "v-2" }),
      "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
      "POST /m/pdf/api/documents/up-doc/save": () => errorResponse(409, "SAVE_AS_REQUIRED"),
      "GET /m/pdf/api/documents/up-doc": () => jsonResponse({ ...DOC, id: "up-doc", name: "Dropped.pdf", file_id: null }),
      // The upload itself is published, so its autosaved work goes with it.
      "POST /m/pdf/api/documents/up-doc/save-as": () => jsonResponse({ id: "up-doc", file_id: "f-9", version_id: "v-1" }),
    });
    await expect(host.invoke("save_pdf_to_path", new Uint8Array([1, 2]), {
      headers: { "x-raio-file-grant": encodeURIComponent("doc-1") },
    })).resolves.toEqual({ fileGrant: "doc-1", name: "Complaint.pdf" });

    await expect(host.invoke("save_pdf_to_path", new Uint8Array([1, 2, 3]), {
      headers: { "x-raio-file-grant": "up-doc" },
    })).resolves.toEqual({ fileGrant: "up-doc", name: "Dropped.pdf" });
    expect(picker.pickSaveTarget).toHaveBeenCalledWith(expect.objectContaining({ suggestedName: "Dropped.pdf" }));
    const saveAs = requests.find((request) => request.url.includes("/up-doc/save-as"))!;
    expect(saveAs.url).toContain("matter_id=m-1");
    expect(saveAs.url).toContain("name=Dropped.pdf");
    expect(Array.from(saveAs.body!)).toEqual([1, 2, 3]);
    expect(requests.some((request) => request.url.includes("/uploads"))).toBe(false);
  });

  describe("when someone saved a newer version meanwhile", () => {
    const newer = (id: string, number: number) =>
      ({ version_id: id, number, saved_at: "2026-12-29T16:14:00Z", saved_by: "u-2", saved_by_name: "Riley Placeholder" });
    // The module refuses until the save names the newest version.
    function newerVersionRoutes(current: () => { version_id: string }): Record<string, Route> {
      return {
        "POST /m/pdf/api/documents/doc-1/save": (request) =>
          new URL(request.url, "http://module.test/").searchParams.get("replace_version") === current().version_id
            ? jsonResponse({ id: "doc-1", file_id: "f-1", version_id: "v-9" })
            : errorResponse(409, "NEWER_VERSION", "This file has a newer version.", current()),
        "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
        "POST /m/pdf/api/documents/doc-1/save-as": () => jsonResponse({ id: "doc-1", file_id: "f-9", version_id: "v-1" }),
      };
    }
    const save = (host: ReturnType<typeof setup>["host"]) => host.invoke("save_pdf_to_path", new Uint8Array([1, 2]), {
      headers: { "x-raio-file-grant": "doc-1" },
    });
    const saves = (requests: RecordedRequest[]) => requests
      .filter((request) => request.method === "POST")
      .map((request) => request.url.split("/documents/")[1]);

    it("names the newer version and saves nothing when the person cancels", async () => {
      const chooseForNewerVersion = vi.fn(async () => null);
      const { host, requests } = setup(newerVersionRoutes(() => newer("v-2", 2)), { chooseForNewerVersion });
      await expect(save(host)).resolves.toBeNull();
      expect(chooseForNewerVersion).toHaveBeenCalledWith({
        fileName: "Complaint.pdf",
        newer: { version_id: "v-2", number: 2, saved_at: "2026-12-29T16:14:00Z", saved_by_name: "Riley Placeholder" },
      });
      expect(saves(requests)).toEqual(["doc-1/save"]);
    });

    it("saves on top only of the version the person was shown", async () => {
      // Another version comes in while they decide, so they are asked again.
      let current = newer("v-2", 2);
      const { host, requests } = setup(newerVersionRoutes(() => current), {
        chooseForNewerVersion: async () => {
          current = newer("v-3", 3);
          return "saveOnTop";
        },
      });
      await expect(save(host)).resolves.toEqual({ fileGrant: "doc-1", name: "Complaint.pdf" });
      expect(saves(requests)).toEqual(["doc-1/save", "doc-1/save?replace_version=v-2", "doc-1/save?replace_version=v-3"]);
    });

    it("keeps both when the person saves theirs as a new file", async () => {
      const { host, requests, picker } = setup(newerVersionRoutes(() => newer("v-2", 2)), {
        chooseForNewerVersion: vi.fn(async () => "saveAsNew" as const),
      });
      await expect(save(host)).resolves.toEqual({ fileGrant: "doc-1", name: "Complaint copy.pdf" });
      expect(picker.pickSaveTarget).toHaveBeenCalledWith(expect.objectContaining({ suggestedName: "Complaint copy.pdf" }));
      expect(saves(requests)).toEqual(["doc-1/save", "doc-1/save-as?matter_id=m-1&name=Complaint%20copy.pdf"]);
      const saveAs = requests.find((request) => request.url.includes("/save-as"))!;
      expect(Array.from(saveAs.body!)).toEqual([1, 2]);
    });
  });

  it("stages a dropped file through /uploads with running offsets", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-7" }),
      "PUT /m/pdf/api/uploads/u-7": () => new Response(null, { status: 204 }),
      "POST /m/pdf/api/uploads/u-7/finish": () => jsonResponse({ ...DOC, id: "dropped", file_id: null }),
    });
    const token = await host.invoke<string>("dropped_pdf_begin", {}, {
      headers: { "x-raio-dropped-pdf-size": "5", "x-raio-file-name": encodeURIComponent("My File.pdf") },
    });
    expect(token).toBe("u-7");
    expect(bodyJson(requests[0]!)).toEqual({ name: "My File.pdf", size: 5 });
    await host.invoke("dropped_pdf_append", new Uint8Array([1, 2, 3]), { headers: { "x-raio-dropped-pdf-token": "u-7" } });
    await host.invoke("dropped_pdf_append", new Uint8Array([4, 5]), { headers: { "x-raio-dropped-pdf-token": "u-7" } });
    // The offset is in the query: the core's preflight doesn't allow X-Upload-Offset.
    const puts = requests.filter((request) => request.method === "PUT");
    expect(puts.map((request) => new URL(request.url, "http://module.test/").searchParams.get("offset"))).toEqual(["0", "3"]);
    expect(puts.map((request) => request.headers.get("X-Upload-Offset"))).toEqual([null, null]);
    await expect(host.invoke("dropped_pdf_finish", {}, { headers: { "x-raio-dropped-pdf-token": "u-7" } }))
      .resolves.toMatchObject({ fileGrant: "dropped" });
  });

  it("adds every PDF on a picked matter through scan and claim", async () => {
    const files = [FILE, { ...FILE, file_id: "f-2", version_id: "v-5", name: "Answer.pdf" }];
    let opened = 0;
    const { host } = setup({
      "GET /m/pdf/api/matters/m-1/files": () => jsonResponse(files),
      "POST /m/pdf/api/documents": (request) => {
        opened += 1;
        const body = bodyJson(request) as { file_id: string };
        return jsonResponse({ ...DOC, id: `doc-${body.file_id}`, name: `${body.file_id}.pdf` });
      },
    });
    const summary = await host.invoke<{ token: string; totalPdfs: number; folderName: string }>("scan_folder_for_add");
    expect(summary).toMatchObject({ totalPdfs: 2, folderName: "2026-0001 Sample v. Placeholder" });
    const claimed = await host.invoke<{ files: { grant: string }[] }>("claim_folder_scan", {
      token: summary.token,
      includeSubfolders: true,
    });
    expect(claimed.files.map((file) => file.grant)).toEqual(["doc-f-1", "doc-f-2"]);
    expect(opened).toBe(2);
    await expect(host.invoke("claim_folder_scan", { token: summary.token, includeSubfolders: true }))
      .rejects.toMatchObject({ code: "SCAN_EXPIRED" });
  });

  it("turns the output folder into a matter for the builders and shows outputs by name", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/host/build_production_set": () => jsonResponse({
        packageRoot: { document_id: "d-zip", file_id: "f-zip", name: "Production.zip" },
        nextNumber: 11,
        outputs: [{ document_id: "d-1", file_id: "f-1", name: "ABC000001.pdf" }],
      }),
    });
    const target = await host.pickOutputTarget();
    expect(target).toBe("togavsu-matter:m-1");
    expect(host.describeOutputTarget(target!)).toBe("Matter 2026-0001 Sample v. Placeholder");
    const result = await host.invoke("build_production_set", { args: { sourceGrants: ["doc-1"], outputDir: target } });
    // The module reads the production set's fields at the top level.
    expect(bodyJson(requests[0]!)).toEqual({ sourceGrants: ["doc-1"], outputDir: { matter_id: "m-1" }, continueFrom: null });
    expect(result).toEqual({ packageRoot: "Production.zip", nextNumber: 11, outputs: ["ABC000001.pdf"] });
  });

  it("refuses a builder run with no matter picked", async () => {
    const { host, requests } = setup({});
    await expect(host.invoke("batch_cleanup", { inputGrants: [], outputDir: "/tmp/somewhere" }))
      .rejects.toMatchObject({ code: "OUTPUT_TARGET_REQUIRED" });
    expect(requests).toHaveLength(0);
  });

  it("sends the protected copy's matter target in place of the shell's target token", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/host/protect_to_target": () => jsonResponse({ fileGrant: "doc-p", name: "Protected.pdf" }),
    });
    const picked = await host.invoke<{ targetToken: string; name: string }>("pick_protected_output_target", {
      suggestedName: "Protected.pdf",
    });
    await host.invoke("protect_to_target", {
      inputGrant: "doc-1",
      targetToken: picked.targetToken,
      openPassword: "pw",
      allowPrinting: true,
      allowCopying: false,
    });
    expect(bodyJson(requests[0]!)).toEqual({
      inputGrant: "doc-1",
      openPassword: "pw",
      allowPrinting: true,
      allowCopying: false,
      target: { matter_id: "m-1", name: "Protected.pdf" },
    });
  });

  it("opens Print in a new tab pointed at the one-time print URL", async () => {
    const tab = { location: { href: "about:blank" }, close: vi.fn() };
    const fake = createFakeFetch({
      "POST /m/pdf/api/documents/doc-1/print": () => jsonResponse({ url: "/m/pdf/api/print/one-time" }),
      "POST /m/pdf/api/print": () => jsonResponse({ url: "/m/pdf/api/print/bytes-token" }),
    });
    allRequests = fake.requests;
    const host = createTogavsuHost({
      contextToken: TOKEN,
      pickers: pickers(),
      apiBase: "/m/pdf/api",
      fetch: fake.fetch,
      baseUri: "http://module.test/m/pdf/app/",
      openBlankTab: () => tab,
    });
    await host.printInNewTab!({ documentId: "doc-1" });
    expect(tab.location.href).toBe("http://module.test/m/pdf/api/print/one-time");
    await host.printInNewTab!({ bytes: new Uint8Array([1]), name: "a.pdf" });
    expect(tab.location.href).toBe("http://module.test/m/pdf/api/print/bytes-token");
    expect(fake.requests[1]!.headers.get("Content-Type")).toBe("application/pdf");
    // The name travels in the query, never in an x-raio header.
    expect(fake.requests[1]!.url).toBe("/m/pdf/api/print?name=a.pdf");
    expect(fake.requests[1]!.headers.get("x-raio-file-name")).toBeNull();
    // A copy made after the tab opened (pending annotations flattened into it).
    await host.printInNewTab!({ prepare: async () => ({ bytes: new Uint8Array([2]), name: "b.pdf" }) });
    expect(fake.requests[2]!.url).toBe("/m/pdf/api/print?name=b.pdf");
    expect(Array.from(fake.requests[2]!.body!)).toEqual([2]);
  });

  it("closes the print tab when there is nothing to print", async () => {
    const tab = { location: { href: "about:blank" }, close: vi.fn() };
    const fake = createFakeFetch({});
    allRequests = fake.requests;
    const host = createTogavsuHost({
      contextToken: TOKEN,
      pickers: pickers(),
      apiBase: "/m/pdf/api",
      fetch: fake.fetch,
      baseUri: "http://module.test/m/pdf/app/",
      openBlankTab: () => tab,
    });
    await host.printInNewTab!({ prepare: async () => null });
    expect(tab.close).toHaveBeenCalled();
    expect(fake.requests).toHaveLength(0);
  });

  it("limits the engine fetch to the module's engine path", async () => {
    const { host, requests } = setup({
      "GET /m/pdf/api/engine/api/v1/info/status": () => jsonResponse({ status: "UP" }),
    });
    const response = await host.engineFetch!("http://localhost:3000/m/pdf/api/engine/api/v1/info/status");
    expect(response.ok).toBe(true);
    expect(requests[0]!.headers.get(CONTEXT_HEADER)).toBe(TOKEN);
    await expect(host.engineFetch!("https://elsewhere.example/m/pdf/api/engine/x")).rejects.toThrow(TypeError);
    await expect(host.engineFetch!("http://localhost:3000/m/pdf/api/prefs")).rejects.toThrow(TypeError);
  });
});

describe("publishedOutputsAsNames", () => {
  it("leaves ordinary values alone", () => {
    expect(publishedOutputsAsNames({ a: 1, b: ["x"], c: null })).toEqual({ a: 1, b: ["x"], c: null });
  });

  it("names side files that have no document", () => {
    expect(publishedOutputsAsNames({
      indexLocation: { document_id: null, file_id: "f-idx", name: "index.csv" },
      published: [{ document_id: "d-1", file_id: "f-1", name: "ABC000001.pdf" }],
    })).toEqual({ indexLocation: "index.csv", published: ["ABC000001.pdf"] });
  });
});

describe("togavsu host: builders against the module's contract", () => {
  it("sends a production set's continuation as the picked package's file id", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/host/read_production_continuation": () => jsonResponse({ prefix: "ABC", nextNumber: 12 }),
      "POST /m/pdf/api/host/build_production_set": () => jsonResponse({ nextNumber: 14 }),
    }, {
      pickMatterFiles: vi.fn(async () => [{ matter: MATTER, file: { ...FILE, file_id: "f-zip", name: "PROD001.zip" } }]),
    });
    const target = await host.pickOutputTarget();
    await host.invoke("read_production_continuation", { directoryGrant: target });
    await host.invoke("build_production_set", { args: { sources: [{ grant: "doc-1" }], outputDir: target, continueFrom: target } });
    expect(bodyJson(requests[0]!)).toEqual({ file_id: "f-zip" });
    expect(bodyJson(requests[1]!)).toEqual({ sources: [{ grant: "doc-1" }], outputDir: { matter_id: "m-1" }, continueFrom: { file_id: "f-zip" } });
  });

  it("publishes a binder on the first source document's matter and keeps the Tauri result", async () => {
    const output = { document_id: "d-bind", file_id: "f-bind", name: "Binder.pdf" };
    const { host, requests, picker } = setup({
      "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
      "POST /m/pdf/api/host/path_op_build_binder": () => jsonResponse({ outputGrant: "d-bind", output, pageCount: 4 }),
    });
    const result = await host.invoke("path_op_build_binder", { grant: "doc-1", exhibits: [{ grant: "doc-2" }] });
    expect(bodyJson(requests[1]!)).toEqual({ grant: "doc-1", exhibits: [{ grant: "doc-2" }], outputDir: { matter_id: "m-1" } });
    expect(result).toEqual({ outputGrant: "d-bind", output, pageCount: 4 });
    expect(picker.pickMatter).not.toHaveBeenCalled();
  });

  it("asks for a matter when split parts come from a document on no matter", async () => {
    const { host, requests, picker } = setup({
      "GET /m/pdf/api/documents/up-1": () => jsonResponse({ ...DOC, id: "up-1", matter_id: null, file_id: null }),
      "POST /m/pdf/api/host/path_op_split_by_max_bytes": () => jsonResponse({ parts: [] }),
    });
    await host.invoke("path_op_split_by_max_bytes", { grant: "up-1", maxBytes: 1000 });
    expect(picker.pickMatter).toHaveBeenCalledTimes(1);
    expect(bodyJson(requests[1]!)).toEqual({ grant: "up-1", maxBytes: 1000, outputDir: { matter_id: "m-1" } });
  });

  it("refuses a file larger than the module takes before uploading it", async () => {
    const { host, requests } = setup({});
    host.setConfig({ ...host.config, maxInputBytes: 4 });
    await expect(host.invoke("dropped_pdf_begin", {}, { headers: { "x-raio-dropped-pdf-size": "5" } }))
      .rejects.toMatchObject({ code: "TOO_LARGE" });
    expect(requests).toHaveLength(0);
  });
});

describe("togavsu host: autosave", () => {
  it("brings back autosaved work when a document is opened, once", async () => {
    const draft = JSON.stringify({ version: 1, value: { editing: { pendingEdits: [], importedAnnotIds: [], formValues: { name: "Avery Sample" } }, pendingRedactions: [] } });
    const { host } = setup({
      "POST /m/pdf/api/documents": () => jsonResponse({ ...DOC, dirty: true, has_draft: true }),
      "PUT /m/pdf/api/documents/doc-1/recovery-claim": () => jsonResponse({ id: DOC.id }),
      "GET /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ draft: JSON.parse(draft) as unknown, updated_at: "2026-12-19T00:00:00Z" }),
    });
    await host.invoke("open_pdf_dialog");
    const restore = host.autosave.takeRestore("doc-1");
    expect(restore).toEqual({
      documentId: "doc-1",
      dirty: true,
      draft: { editing: { pendingEdits: [], importedAnnotIds: [], formValues: { name: "Avery Sample" } }, pendingRedactions: [] },
    });
    expect(host.autosave.takeRestore("doc-1")).toBeNull();
  });

  it("settles autosave before a Save and starts clean after it", async () => {
    vi.useFakeTimers();
    try {
      const { host, requests } = setup({
        "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
        "POST /m/pdf/api/documents/doc-1/save": () => jsonResponse({ id: "doc-1", file_id: "f-1", version_id: "v-2" }),
        "GET /m/pdf/api/documents/doc-1": () => jsonResponse(DOC),
      });
      host.autosave.update("doc-1", { draft: { editing: { pendingEdits: [] } }, bytes: null });
      await host.invoke("save_pdf_to_path", new Uint8Array([37, 80, 68, 70]), { headers: { "x-raio-file-grant": "doc-1" } });
      await vi.runAllTimersAsync();
      // The Save made the waiting draft moot: it was never sent.
      expect(requests.map((request) => `${request.method} ${new URL(request.url, "http://module.test/").pathname}`)).toEqual([
        "POST /m/pdf/api/documents/doc-1/save",
        "GET /m/pdf/api/documents/doc-1",
      ]);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("togavsu host: Save As and autosave", () => {
  const paths = (requests: readonly RecordedRequest[]) =>
    requests.map((request) => `${request.method} ${new URL(request.url, "http://module.test/").pathname}`);

  it("publishes the source document itself on Save As, so its autosaved work never comes back on it", async () => {
    vi.useFakeTimers();
    try {
      const { host, requests } = setup({
        "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
        "POST /m/pdf/api/documents/doc-1/save-as": () => jsonResponse({ id: "doc-1", file_id: "f-2", version_id: "v-1" }),
      });
      host.autosave.update("doc-1", { draft: { n: 1 }, bytes: null, unsaved: true });
      await vi.runAllTimersAsync();
      host.autosave.update("doc-1", { draft: { n: 2 }, bytes: null, unsaved: true });
      await expect(host.invoke("save_pdf_dialog", new Uint8Array([37, 80, 68, 70]), {
        headers: { "x-raio-suggested-name": "Motion%20copy.pdf", "x-togavsu-autosave-key": "doc-1" },
      })).resolves.toEqual({ fileGrant: "doc-1", name: "Motion copy.pdf" });
      await vi.runAllTimersAsync();
      // The waiting draft was moot: the Save As published those edits, and the
      // module dropped the draft with it. No upload of a second document.
      expect(paths(requests)).toEqual([
        "PUT /m/pdf/api/documents/doc-1/draft",
        "POST /m/pdf/api/documents/doc-1/save-as",
      ]);
      expect(requests[1]!.url).toContain("name=Motion%20copy.pdf");
    } finally {
      vi.useRealTimers();
    }
  });

  it("publishes a document made in the app from its staged copy, and clears the work it carried on", async () => {
    vi.useFakeTimers();
    try {
      const { host, requests } = setup({
        "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
        "DELETE /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: false }),
        "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
        "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
        "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", name: "Merged.pdf", file_id: null }),
        "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
        "POST /m/pdf/api/documents/copy-doc/save-as": () => jsonResponse({ id: "copy-doc", file_id: "f-3", version_id: "v-1" }),
      });
      host.autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
      await vi.runAllTimersAsync();
      const key = host.autosave.newCopy("Merged.pdf", ["doc-1"]);
      host.autosave.update(key, { draft: null, bytes: new Uint8Array([37, 80, 68, 70, 1]), unsaved: true });
      await vi.runAllTimersAsync();
      await expect(host.invoke("save_pdf_dialog", new Uint8Array([37, 80, 68, 70, 2]), {
        headers: { "x-raio-suggested-name": "Merged.pdf", "x-togavsu-autosave-key": encodeURIComponent(key) },
      })).resolves.toEqual({ fileGrant: "copy-doc", name: "Merged.pdf" });
      await vi.runAllTimersAsync();
      expect(paths(requests).slice(-2)).toEqual([
        "POST /m/pdf/api/documents/copy-doc/save-as",
        "DELETE /m/pdf/api/documents/doc-1/draft",
      ]);
      expect(Array.from(requests.at(-2)!.body!)).toEqual([37, 80, 68, 70, 2]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("publishes a fresh upload when the copy isn't staged yet or its working copy is gone", async () => {
    const { host, requests } = setup({
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-2" }),
      "PUT /m/pdf/api/uploads/u-2": () => jsonResponse({ upload_id: "u-2" }),
      "POST /m/pdf/api/uploads/u-2/finish": () => jsonResponse({ ...DOC, id: "fresh", file_id: null }),
      "POST /m/pdf/api/documents/fresh/save-as": () => jsonResponse({ id: "fresh", file_id: "f-4", version_id: "v-1" }),
      "POST /m/pdf/api/documents/gone/save-as": () => errorResponse(404, "NOT_FOUND"),
    });
    const key = host.autosave.newCopy("Extracted Pages.pdf");
    await expect(host.invoke("save_pdf_dialog", new Uint8Array([37, 80, 68, 70]), {
      headers: { "x-raio-suggested-name": "Extracted%20Pages.pdf", "x-togavsu-autosave-key": key },
    })).resolves.toEqual({ fileGrant: "fresh", name: "Extracted Pages.pdf" });
    await expect(host.invoke("save_pdf_dialog", new Uint8Array([37, 80, 68, 70]), {
      headers: { "x-raio-suggested-name": "Old.pdf", "x-togavsu-autosave-key": "gone" },
    })).resolves.toEqual({ fileGrant: "fresh", name: "Old.pdf" });
    expect(paths(requests).filter((path) => path.endsWith("/save-as"))).toEqual([
      "POST /m/pdf/api/documents/fresh/save-as",
      "POST /m/pdf/api/documents/gone/save-as",
      "POST /m/pdf/api/documents/fresh/save-as",
    ]);
  });

  it("keeps the work when the person cancels the matter pick", async () => {
    vi.useFakeTimers();
    try {
      const { host, requests } = setup({
        "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
      }, { pickSaveTarget: vi.fn(async () => null) });
      host.autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
      await expect(host.invoke("save_pdf_dialog", new Uint8Array([37, 80, 68, 70]), {
        headers: { "x-togavsu-autosave-key": "doc-1" },
      })).resolves.toBeNull();
      await vi.runAllTimersAsync();
      expect(paths(requests)).toEqual(["PUT /m/pdf/api/documents/doc-1/draft"]);
    } finally {
      vi.useRealTimers();
    }
  });
});
