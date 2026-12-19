// @vitest-environment jsdom
// Togavsu: new file. Autosave in the module frame: unsaved work goes to the
// server a short while after each change and when the page is hidden, and
// discarded work is removed there too.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { bodyJson, createFakeFetch, jsonResponse, type Route } from "./fakeModuleApi";
import { CONTEXT_HEADER, createTogavsuApi } from "./togavsuApi";
import { createTogavsuAutosave, parseDraft, serializeDraft } from "./togavsuAutosave";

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
  const autosave = createTogavsuAutosave(api, { target, delayMs: 1000, warn });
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

  it("does not bring back a clean document and tells the person when the draft can't be read", async () => {
    const { autosave, warn } = setup({
      "GET /m/pdf/api/documents/doc-1/draft": () => jsonResponse({ error: { code: "INTERNAL", message: "store offline" } }, 500),
    });
    await autosave.noteOpened({ ...DOC, dirty: false, has_draft: false });
    expect(autosave.takeRestore("doc-1")).toBeNull();
    await autosave.noteOpened({ ...DOC, dirty: true, has_draft: true });
    expect(autosave.takeRestore("doc-1")).toEqual({ documentId: "doc-1", dirty: true, draft: null });
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("store offline"));
  });

  it("keeps bytes and sets through the draft's JSON", () => {
    const value = { image: new Uint8Array([0, 255, 7]), ids: new Set(["a", "b"]), nested: [{ text: "x" }] };
    const parsed = parseDraft(serializeDraft(value)) as { image: Uint8Array; ids: string[]; nested: unknown[] };
    expect(Array.from(parsed.image)).toEqual([0, 255, 7]);
    expect(parsed.ids).toEqual(["a", "b"]);
    expect(parsed.nested).toEqual([{ text: "x" }]);
    expect(parseDraft({ version: 99, value: {} })).toBeNull();
  });
});
