// @vitest-environment jsdom
// Togavsu: new file. Autosave in the module frame: unsaved work goes to the
// server a short while after each change and when the page is hidden, and
// discarded work is removed there too.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { bodyJson, createFakeFetch, errorResponse, jsonResponse, type Route } from "./fakeModuleApi";
import { CONTEXT_HEADER, createTogavsuApi } from "./togavsuApi";
import { createTogavsuAutosave, parseDraft, parseDraftCarries, serializeDraft } from "./togavsuAutosave";

const TOKEN = "ctx-autosave";
const DOC = { id: "doc-1", name: "Motion.pdf", size: 10, matter_id: "m-1", file_id: "f-1", version_id: "v-1", attorney_only: false };

function setup(routes: Record<string, Route> = {}) {
  const fake = createFakeFetch({
    "PUT /m/pdf/api/documents/doc-1/working": () => jsonResponse({ ...DOC, dirty: true }),
    "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
    "DELETE /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: false }),
    "DELETE /m/pdf/api/documents/doc-1": () => jsonResponse({ id: "doc-1", closed: true }),
    ...routes,
  });
  const api = createTogavsuApi({ contextToken: TOKEN, apiBase: "/m/pdf/api", fetch: fake.fetch });
  const listeners = new Map<string, EventListener>();
  const target = {
    addEventListener: (type: string, listener: EventListener) => listeners.set(type, listener),
    removeEventListener: (type: string) => listeners.delete(type),
  } as unknown as Window;
  const warn = vi.fn();
  const autosave = createTogavsuAutosave(api, { target, delayMs: 1000, retryFirstMs: 2000, retryMaxMs: 8000, warn });
  const sent = () => fake.requests.map((request) => `${request.method} ${new URL(request.url, "http://module.test/").pathname}`);
  return { autosave, requests: fake.requests, listeners, sent, warn };
}

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
});

describe("togavsu autosave", () => {
  it("sends new bytes and the draft once, a short while after the first change", async () => {
    const { autosave, requests, sent } = setup();
    const bytes = new Uint8Array([37, 80, 68, 70, 1]);
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    autosave.update("doc-1", { draft: { n: 2 }, bytes });
    await vi.advanceTimersByTimeAsync(999);
    expect(requests).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1);
    await autosave.flushAll();
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/working", "PUT /m/pdf/api/documents/doc-1/draft"]);
    expect(Array.from(requests[0]!.body!)).toEqual(Array.from(bytes));
    expect(parseDraft(bodyJson(requests[1]!))).toEqual({ n: 2 });
    for (const request of requests) {
      expect(request.headers.get(CONTEXT_HEADER)).toBe(TOKEN);
    }

    // The same work again sends nothing; clearing it removes the draft.
    autosave.update("doc-1", { draft: { n: 2 }, bytes });
    await vi.runAllTimersAsync();
    expect(requests).toHaveLength(2);
    autosave.update("doc-1", { draft: null, bytes: null });
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    expect(sent().at(-1)).toBe("DELETE /m/pdf/api/documents/doc-1/draft");
  });

  it("sends waiting work with keepalive when the page is hidden", async () => {
    const seen: RequestInit[] = [];
    const fake = createFakeFetch({
      "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
    });
    const api = createTogavsuApi({
      contextToken: TOKEN,
      apiBase: "/m/pdf/api",
      fetch: (input, init) => {
        seen.push(init ?? {});
        return fake.fetch(input, init);
      },
    });
    const listeners = new Map<string, EventListener>();
    const autosave = createTogavsuAutosave(api, {
      target: {
        addEventListener: (type: string, listener: EventListener) => listeners.set(type, listener),
        removeEventListener: () => undefined,
      } as unknown as Window,
    });
    autosave.update("doc-1", { draft: { comment: "Check with Riley Placeholder" }, bytes: null });
    listeners.get("pagehide")!(new Event("pagehide"));
    await autosave.flushAll();
    expect(seen).toHaveLength(1);
    expect(seen[0]!.keepalive).toBe(true);
    expect(seen[0]!.method).toBe("PUT");
  });

  it("removes discarded work on the server: the draft, or the whole working copy when its bytes changed", async () => {
    const { autosave, sent } = setup();
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    await autosave.discard("doc-1");
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/draft", "DELETE /m/pdf/api/documents/doc-1/draft"]);

    const second = setup();
    second.autosave.update("doc-1", { draft: null, bytes: new Uint8Array([37, 80, 68, 70]) });
    await vi.runAllTimersAsync();
    await second.autosave.flushAll();
    await second.autosave.discard("doc-1");
    expect(second.sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/working", "DELETE /m/pdf/api/documents/doc-1"]);
  });

  it("does not bring back a clean document, and reads a known draft before the document opens", async () => {
    let failures = 2;
    const { autosave, warn, requests } = setup({
      "GET /m/pdf/api/documents/doc-1/draft": () => (failures-- > 0
        ? jsonResponse({ error: { code: "INTERNAL", message: "store offline" } }, 500)
        : jsonResponse({ draft: JSON.parse(serializeDraft({ n: 1 })) as unknown, updated_at: null })),
    });
    await autosave.noteOpened({ ...DOC, dirty: false, has_draft: false });
    expect(autosave.takeRestore("doc-1")).toBeNull();
    // A read that fails for now is tried again; the open waits for it.
    const opened = autosave.noteOpened({ ...DOC, dirty: true, has_draft: true });
    await vi.runAllTimersAsync();
    await opened;
    expect(requests).toHaveLength(3);
    expect(autosave.takeRestore("doc-1")).toEqual({ documentId: "doc-1", dirty: true, draft: { n: 1 } });
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("store offline"));

    // A refused read stops the open, and nothing replaces the draft meanwhile.
    const refused = setup({
      "GET /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ error: { code: "INVALID_INPUT", message: "bad draft" } }, 422),
    });
    await expect(refused.autosave.noteOpened({ ...DOC, dirty: false, has_draft: true })).rejects.toThrow("bad draft");
    expect(refused.autosave.takeRestore("doc-1")).toBeNull();
  });

  it("keeps work whose request failed and tries again by itself, waiting longer each time, until it goes through", async () => {
    let failures = 3;
    const { autosave, sent, warn, requests } = setup({
      "PUT /m/pdf/api/documents/doc-1/draft": () => (failures-- > 0
        ? errorResponse(503, "UNAVAILABLE", "module restarting")
        : jsonResponse({ id: "doc-1", has_draft: true })),
    });
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.advanceTimersByTimeAsync(1000);
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/draft"]);
    expect(warn).toHaveBeenCalledTimes(1);
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("module restarting"));

    // 2 s, then 4 s, then 8 s (the longest wait) between tries.
    await vi.advanceTimersByTimeAsync(1999);
    expect(requests).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(requests).toHaveLength(2);
    await vi.advanceTimersByTimeAsync(4000);
    expect(requests).toHaveLength(3);
    await vi.advanceTimersByTimeAsync(8000);
    expect(requests).toHaveLength(4);
    expect(parseDraft(bodyJson(requests[3]!))).toEqual({ n: 1 });
    // It went through: nothing more is sent, and one warning covered the run of failures.
    await vi.runAllTimersAsync();
    expect(requests).toHaveLength(4);
    expect(warn).toHaveBeenCalledTimes(1);
  });

  it("sends the newest work on the retry when newer work came in after a failure", async () => {
    let fail = true;
    const { autosave, requests } = setup({
      "PUT /m/pdf/api/documents/doc-1/draft": () => {
        if (fail) {
          fail = false;
          return errorResponse(500, "INTERNAL");
        }
        return jsonResponse({ id: "doc-1", has_draft: true });
      },
    });
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.advanceTimersByTimeAsync(1000);
    autosave.update("doc-1", { draft: { n: 2 }, bytes: null });
    await vi.runAllTimersAsync();
    expect(requests).toHaveLength(2);
    expect(parseDraft(bodyJson(requests[1]!))).toEqual({ n: 2 });
  });

  it("never sends older work again after a newer snapshot was queued behind a request that failed", async () => {
    let release: (response: Response) => void = () => undefined;
    let calls = 0;
    const { autosave, requests } = setup({
      "PUT /m/pdf/api/documents/doc-1/draft": () => {
        calls += 1;
        if (calls === 1) {
          // The first request is still on its way when the next edit's wait ends.
          return new Promise<Response>((resolve) => {
            release = resolve;
          });
        }
        return jsonResponse({ id: "doc-1", has_draft: true });
      },
    });
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.advanceTimersByTimeAsync(1000);
    autosave.update("doc-1", { draft: { n: 2 }, bytes: null });
    await vi.advanceTimersByTimeAsync(1000);
    release(errorResponse(503, "UNAVAILABLE"));
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    expect(requests.map((request) => parseDraft(bodyJson(request)))).toEqual([{ n: 1 }, { n: 2 }]);
  });

  it("keeps work the module refused and sends it on the next flush", async () => {
    let refuse = true;
    const { autosave, requests } = setup({
      "PUT /m/pdf/api/documents/doc-1/working": () => (refuse
        ? errorResponse(422, "INVALID_INPUT", "not a PDF")
        : jsonResponse({ ...DOC, dirty: true })),
    });
    const bytes = new Uint8Array([37, 80, 68, 70, 9]);
    autosave.update("doc-1", { draft: null, bytes });
    await vi.runAllTimersAsync();
    // A refusal isn't tried again by itself...
    expect(requests).toHaveLength(1);
    refuse = false;
    // ...but the work is still there for the next flush (the page being hidden).
    await autosave.flushAll();
    expect(requests).toHaveLength(2);
    expect(Array.from(requests[1]!.body!)).toEqual(Array.from(bytes));
  });

  it("holds work back while a save runs, drops it after the save and sends it again when the save fails", async () => {
    const { autosave, sent } = setup();
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await expect(autosave.saving("doc-1", async (id) => ({ result: "saved", documentId: id! }))).resolves.toBe("saved");
    await vi.runAllTimersAsync();
    expect(sent()).toEqual([]);

    autosave.update("doc-1", { draft: { n: 2 }, bytes: null });
    await expect(autosave.saving("doc-1", async () => {
      // Edits made while the save runs wait for it.
      autosave.update("doc-1", { draft: { n: 3 }, bytes: null });
      throw new Error("save failed");
    })).rejects.toThrow("save failed");
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/draft"]);

    // A cancelled save (no matter picked) sends the work again too.
    autosave.update("doc-1", { draft: { n: 4 }, bytes: null });
    await expect(autosave.saving("doc-1", async () => null)).resolves.toBeNull();
    await vi.runAllTimersAsync();
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/draft", "PUT /m/pdf/api/documents/doc-1/draft"]);
  });

  it("stages a document made in the app as an unsaved workspace copy and autosaves there", async () => {
    const { autosave, sent, requests } = setup({
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
      "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
      "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", name: "Merged.pdf", file_id: null }),
      "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
      "PUT /m/pdf/api/documents/copy-doc/draft": () => jsonResponse({ id: "copy-doc", has_draft: true }),
    });
    const key = autosave.newCopy("Merged.pdf");
    expect(autosave.isCopyKey(key)).toBe(true);
    expect(autosave.documentIdFor(key)).toBeNull();
    const first = new Uint8Array([37, 80, 68, 70, 1]);
    autosave.update(key, { draft: null, bytes: first, unsaved: true });
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    expect(sent()).toEqual([
      "POST /m/pdf/api/uploads",
      "PUT /m/pdf/api/uploads/u-1",
      "POST /m/pdf/api/uploads/u-1/finish",
      // An empty body marks the copy as unsaved work, so startup opens it again.
      "PUT /m/pdf/api/documents/copy-doc/working",
    ]);
    expect(bodyJson(requests[0]!)).toEqual({ name: "Merged.pdf", size: first.byteLength });
    expect(requests[3]!.body).toBeNull();
    expect(autosave.documentIdFor(key)).toBe("copy-doc");

    // Later edits go to the copy.
    const second = new Uint8Array([37, 80, 68, 70, 2]);
    autosave.update(key, { draft: { n: 1 }, bytes: second, unsaved: true });
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    expect(sent().slice(4)).toEqual(["PUT /m/pdf/api/documents/copy-doc/working", "PUT /m/pdf/api/documents/copy-doc/draft"]);
    expect(Array.from(requests[4]!.body!)).toEqual(Array.from(second));
  });

  it("clears the work a copy carries on once it is saved, and the copy itself once it is discarded", async () => {
    const routes: Record<string, Route> = {
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
      "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
      "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", file_id: null }),
      "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
      "DELETE /m/pdf/api/documents/copy-doc": () => jsonResponse({ id: "copy-doc", closed: true }),
    };
    const { autosave, sent } = setup(routes);
    // The source had autosaved edits.
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    const key = autosave.newCopy("Extracted Pages.pdf", ["doc-1"]);
    autosave.update(key, { draft: null, bytes: new Uint8Array([37, 80, 68, 70]), unsaved: true });
    await vi.runAllTimersAsync();
    await autosave.flushAll();
    const before = sent().length;
    await expect(autosave.saving(key, async (id) => {
      expect(id).toBe("copy-doc");
      return { result: "ok", documentId: id! };
    })).resolves.toBe("ok");
    await vi.runAllTimersAsync();
    // The source's edits are saved with the copy now: its draft goes.
    expect(sent().slice(before)).toEqual(["DELETE /m/pdf/api/documents/doc-1/draft"]);
    // The saved copy goes on under its document id.
    expect(autosave.documentIdFor(key)).toBe("copy-doc");

    const second = setup(routes);
    const other = second.autosave.newCopy("Merged.pdf");
    second.autosave.update(other, { draft: null, bytes: new Uint8Array([37, 80, 68, 70]), unsaved: true });
    await vi.runAllTimersAsync();
    await second.autosave.discard(other);
    expect(second.sent().at(-1)).toBe("DELETE /m/pdf/api/documents/copy-doc");
  });

  it("passes the work an op output carried on to the copy that stands in for it", async () => {
    const { autosave, sent } = setup({
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
      "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
      "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", file_id: null }),
      "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
      "DELETE /m/pdf/api/documents/copy-doc": () => jsonResponse({ id: "copy-doc", closed: true }),
    });
    // The source's pending annotations were autosaved, then applied into an op output.
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    autosave.carryOver("doc-1", "out-1");
    // The output reopened in memory: its copy carries the source's work on,
    // whichever of the two the app records first.
    const key = autosave.newCopy("Edited.pdf", [], "out-1");
    autosave.carryOver("doc-2", "out-1");
    autosave.update(key, { draft: null, bytes: new Uint8Array([37, 80, 68, 70]), unsaved: true });
    await vi.runAllTimersAsync();
    await autosave.discard(key);
    expect(sent()).toContain("DELETE /m/pdf/api/documents/doc-1/draft");
    expect(sent()).toContain("DELETE /m/pdf/api/documents/copy-doc");
    // doc-2 had no autosaved work here, so the module was asked what it holds.
    expect(sent()).toContain("GET /m/pdf/api/documents/doc-2");
  });

  it("keeps the documents a copy carries on with its draft, so they are cleared after a reload too", async () => {
    let stored: string | null = null;
    const routes: Record<string, Route> = {
      "PUT /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: true }),
      "DELETE /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ id: "doc-1", has_draft: false }),
      // After the reload the new controller asks the module what doc-1 holds.
      "GET /m/pdf/api/documents/doc-1": () => jsonResponse({ ...DOC, dirty: false, has_draft: true }),
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
      "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
      "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", file_id: null }),
      "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
      "PUT /m/pdf/api/documents/copy-doc/draft": (request) => {
        stored = new TextDecoder().decode(request.body!);
        return jsonResponse({ id: "copy-doc", has_draft: true });
      },
      "GET /m/pdf/api/documents/copy-doc/draft": () => jsonResponse({ draft: stored === null ? null : JSON.parse(stored) as unknown, updated_at: null }),
    };
    const first = setup(routes);
    first.autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    const key = first.autosave.newCopy("Merged.pdf", ["doc-1"]);
    first.autosave.update(key, { draft: null, bytes: new Uint8Array([37, 80, 68, 70]), unsaved: true });
    await vi.runAllTimersAsync();
    // With no edits of its own, the copy's draft holds only what it carries on.
    expect(parseDraft(stored)).toBeNull();
    expect(parseDraftCarries(stored)).toEqual(["doc-1"]);
    first.autosave.dispose();

    // The frame comes back: a new controller opens the copy again and saves it.
    const second = setup(routes);
    await second.autosave.noteOpened({ ...DOC, id: "copy-doc", file_id: null, dirty: true, has_draft: true });
    await expect(second.autosave.saving("copy-doc", async (id) => ({ result: "ok", documentId: id! }))).resolves.toBe("ok");
    await vi.runAllTimersAsync();
    expect(second.sent()).toContain("DELETE /m/pdf/api/documents/doc-1/draft");
  });

  it("never removes the work a copy carried on from a document open in another tab", async () => {
    const { autosave, sent } = setup({
      "POST /m/pdf/api/uploads": () => jsonResponse({ upload_id: "u-1" }),
      "PUT /m/pdf/api/uploads/u-1": () => jsonResponse({ upload_id: "u-1" }),
      "POST /m/pdf/api/uploads/u-1/finish": () => jsonResponse({ ...DOC, id: "copy-doc", file_id: null }),
      "PUT /m/pdf/api/documents/copy-doc/working": () => jsonResponse({ ...DOC, id: "copy-doc", dirty: true }),
      "PUT /m/pdf/api/documents/copy-doc/draft": () => jsonResponse({ id: "copy-doc", has_draft: true }),
      "DELETE /m/pdf/api/documents/copy-doc": () => jsonResponse({ id: "copy-doc", closed: true }),
    });
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    const key = autosave.newCopy("Merged.pdf", ["doc-1"]);
    autosave.update(key, { draft: null, bytes: new Uint8Array([37, 80, 68, 70]), unsaved: true });
    await vi.runAllTimersAsync();
    // doc-1 is open again in a tab of its own (after a reload, say).
    autosave.setOpenDocuments(["doc-1", key]);
    await autosave.discard(key);
    expect(sent()).toContain("DELETE /m/pdf/api/documents/copy-doc");
    expect(sent()).not.toContain("DELETE /m/pdf/api/documents/doc-1/draft");
  });

  it("drops the draft with the bytes that hold its edits, in one request", async () => {
    const { autosave, sent, requests } = setup();
    autosave.update("doc-1", { draft: { comment: "Ask Avery Sample" }, bytes: null, unsaved: true });
    await vi.runAllTimersAsync();
    // The comment was applied into the page bytes: no draft is left.
    const applied = new Uint8Array([37, 80, 68, 70, 7]);
    autosave.update("doc-1", { draft: null, bytes: applied, unsaved: true });
    await vi.runAllTimersAsync();
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/draft", "PUT /m/pdf/api/documents/doc-1/working"]);
    expect(requests[1]!.url).toBe("/m/pdf/api/documents/doc-1/working?drop_draft=1");
    // New bytes beside a draft that still stands keep the draft.
    autosave.update("doc-1", { draft: { comment: "Call Riley Placeholder" }, bytes: applied, unsaved: true });
    await vi.runAllTimersAsync();
    autosave.update("doc-1", { draft: { comment: "Call Riley Placeholder" }, bytes: new Uint8Array([37, 80, 68, 70, 8]), unsaved: true });
    await vi.runAllTimersAsync();
    expect(requests.at(-1)!.url).toBe("/m/pdf/api/documents/doc-1/working");
  });

  it("keeps trying to remove discarded work until it goes", async () => {
    let failures = 2;
    const { autosave, sent } = setup({
      "DELETE /m/pdf/api/documents/doc-1/draft": () => (failures-- > 0
        ? errorResponse(502, "BAD_GATEWAY")
        : jsonResponse({ id: "doc-1", has_draft: false })),
    });
    autosave.update("doc-1", { draft: { n: 1 }, bytes: null });
    await vi.runAllTimersAsync();
    const done = autosave.discard("doc-1");
    await vi.runAllTimersAsync();
    await done;
    expect(sent()).toEqual([
      "PUT /m/pdf/api/documents/doc-1/draft",
      "DELETE /m/pdf/api/documents/doc-1/draft",
      "DELETE /m/pdf/api/documents/doc-1/draft",
      "DELETE /m/pdf/api/documents/doc-1/draft",
    ]);
  });

  it("marks a changed document whose bytes are already on the server as unsaved", async () => {
    const { autosave, sent, requests } = setup();
    autosave.update("doc-1", { draft: null, bytes: null, unsaved: true });
    await vi.runAllTimersAsync();
    expect(sent()).toEqual(["PUT /m/pdf/api/documents/doc-1/working"]);
    expect(requests[0]!.body).toBeNull();
    // Once is enough.
    autosave.update("doc-1", { draft: null, bytes: null, unsaved: true });
    await vi.runAllTimersAsync();
    expect(requests).toHaveLength(1);
  });

  it("keeps bytes and sets through the draft's JSON", () => {
    const value = { image: new Uint8Array([0, 255, 7]), ids: new Set(["a", "b"]), nested: [{ text: "x" }] };
    const parsed = parseDraft(serializeDraft(value)) as { image: Uint8Array; ids: string[]; nested: unknown[] };
    expect(Array.from(parsed.image)).toEqual([0, 255, 7]);
    expect(parsed.ids).toEqual(["a", "b"]);
    expect(parsed.nested).toEqual([{ text: "x" }]);
    expect(parseDraft({ version: 99, value: {} })).toBeNull();
    expect(parseDraftCarries(serializeDraft(value, ["doc-1"]))).toEqual(["doc-1"]);
    expect(parseDraftCarries(serializeDraft(value))).toEqual([]);
  });
});
