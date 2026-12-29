// @vitest-environment jsdom
// Togavsu: new file. Tests for the host layer pieces: NDJSON parsing, the
// HostStorage shim, the memory lock, and capability gating of the UI.
import { afterEach, describe, expect, it, vi } from "vitest";
import { readNdjson } from "./ndjson";
import {
  appLocalStorage,
  appSessionStorage,
  HostStorage,
  installHostStorage,
  RAIOPDF_STORAGE_KEYS,
  resetHostStorageForTests,
} from "./hostStorage";
import { withMemoryLock } from "./locks";
import { getHost, hostCapabilities, setHost } from "./index";
import { createTogavsuHost, TOGAVSU_CAPABILITIES } from "./togavsuHost";
import { apiBaseFromAppBase } from "./togavsuBoot";
import { isPathOpsRuntime, pathOpPageCount, PathOpsUnavailableError } from "../pathOps";
import { hasHostFiles } from "../filePort";
import { isUpdaterRuntime } from "../appUpdates";
import { readUiPreferences, writeUiPreferences } from "../uiPreferences";
import { createFakeFetch, jsonResponse } from "./fakeModuleApi";

function streamOf(chunks: readonly string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder();
  return new ReadableStream({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk));
      }
      controller.close();
    },
  });
}

async function collect(stream: ReadableStream<Uint8Array>): Promise<unknown[]> {
  const out: unknown[] = [];
  for await (const line of readNdjson(stream)) {
    out.push(line);
  }
  return out;
}

function togavsuHostForTests() {
  const fake = createFakeFetch({
    "POST /m/pdf/api/host/path_op_page_count": () => jsonResponse({ pageCount: 3 }),
  });
  const host = createTogavsuHost({
    contextToken: "t",
    apiBase: "/m/pdf/api",
    fetch: fake.fetch,
    pickers: {
      pickMatterFiles: async () => null,
      pickMatter: async () => null,
      pickSaveTarget: async () => null,
      chooseForNewerVersion: async () => null,
    },
  });
  return { host, requests: fake.requests };
}

afterEach(() => {
  setHost(null);
  resetHostStorageForTests();
  delete (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__;
});

describe("readNdjson", () => {
  it("joins lines split across chunks and skips blank lines", async () => {
    await expect(collect(streamOf(['{"a":', '1}\n\n{"b"', ':2}\n']))).resolves.toEqual([{ a: 1 }, { b: 2 }]);
  });

  it("reads a final line with no newline", async () => {
    await expect(collect(streamOf(['{"event":"x"}\n{"result":5}']))).resolves.toEqual([{ event: "x" }, { result: 5 }]);
  });

  it("throws on a line that is not JSON", async () => {
    await expect(collect(streamOf(["not json\n"]))).rejects.toThrow(/not JSON/);
  });
});

describe("HostStorage", () => {
  it("implements Storage over the loaded values", () => {
    const storage = new HostStorage({ a: "1", b: "2" });
    expect(storage.length).toBe(2);
    expect(storage.getItem("a")).toBe("1");
    expect(storage.getItem("missing")).toBeNull();
    expect(storage.key(1)).toBe("b");
    storage.setItem("c", "3");
    storage.removeItem("a");
    expect(storage.length).toBe(2);
    storage.clear();
    expect(storage.length).toBe(0);
  });

  it("writes every change through to the module, in order per key", async () => {
    const calls: string[] = [];
    const backend = {
      putPref: vi.fn(async (key: string, value: string) => {
        calls.push(`put ${key}=${value}`);
      }),
      deletePref: vi.fn(async (key: string) => {
        calls.push(`delete ${key}`);
      }),
    };
    const storage = new HostStorage({ "raiopdf.uiPreferences.v1": "{}" }, backend);
    storage.setItem("raiopdf.uiPreferences.v1", "{\"a\":1}");
    storage.setItem("raiopdf.uiPreferences.v1", "{\"a\":2}");
    // A read right after a write sees the new value without waiting.
    expect(storage.getItem("raiopdf.uiPreferences.v1")).toBe("{\"a\":2}");
    storage.removeItem("raiopdf.uiPreferences.v1");
    storage.removeItem("never-set");
    await storage.flush();
    expect(calls).toEqual([
      "put raiopdf.uiPreferences.v1={\"a\":1}",
      "put raiopdf.uiPreferences.v1={\"a\":2}",
      "delete raiopdf.uiPreferences.v1",
    ]);
  });

  it("reports a failed write without throwing to the caller", async () => {
    const onError = vi.fn();
    const storage = new HostStorage({}, {
      putPref: async () => {
        throw new Error("offline");
      },
      deletePref: async () => undefined,
    }, onError);
    expect(() => storage.setItem("k", "v")).not.toThrow();
    await storage.flush();
    expect(onError).toHaveBeenCalledWith("k", expect.any(Error));
    expect(storage.getItem("k")).toBe("v");
  });

  it("serves the app's storage once installed, and the browser's otherwise", () => {
    expect(appLocalStorage()).toBe(window.localStorage);
    const local = new HostStorage({ "raiopdf.uiPreferences.v1": "{\"zoomMode\":\"fit\"}" });
    const session = new HostStorage({});
    installHostStorage(local, session);
    expect(appLocalStorage()).toBe(local);
    expect(appSessionStorage()).toBe(session);
    // The globals point at the shim too, for any code that reads them directly.
    expect(window.localStorage).toBe(local);
  });

  it("is what RaioPDF's preference modules read and write in the module build", async () => {
    const writes: string[] = [];
    const local = new HostStorage({}, {
      putPref: async (key) => {
        writes.push(key);
      },
      deletePref: async () => undefined,
    });
    installHostStorage(local, new HostStorage({}));
    const before = readUiPreferences();
    writeUiPreferences(before);
    await local.flush();
    expect(writes).toEqual(["raiopdf.uiPreferences.v1"]);
    expect(RAIOPDF_STORAGE_KEYS).toContain("raiopdf.uiPreferences.v1");
  });
});

describe("withMemoryLock", () => {
  it("runs holders of one lock one at a time, even after a failure", async () => {
    const order: string[] = [];
    let release!: () => void;
    const first = withMemoryLock("x", () => new Promise<void>((resolve) => {
      order.push("first start");
      release = () => {
        order.push("first end");
        resolve();
      };
    }));
    const second = withMemoryLock("x", () => {
      order.push("second");
      throw new Error("boom");
    });
    const third = withMemoryLock("x", () => {
      order.push("third");
      return 3;
    });
    await Promise.resolve();
    release();
    await first;
    await expect(second).rejects.toThrow("boom");
    await expect(third).resolves.toBe(3);
    expect(order).toEqual(["first start", "first end", "second", "third"]);
  });
});

describe("capability gating", () => {
  it("keeps the desktop rules: every desktop feature follows the Tauri runtime", () => {
    expect(getHost().kind).toBe("browser");
    expect(isPathOpsRuntime()).toBe(false);
    expect(hasHostFiles()).toBe(false);
    expect(Object.values({ ...hostCapabilities() }).every((value) => value === false)).toBe(true);
    (window as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__ = {};
    expect(getHost().kind).toBe("tauri");
    expect(isPathOpsRuntime()).toBe(true);
    expect(isUpdaterRuntime()).toBe(true);
    expect(hostCapabilities().word).toBe(true);
  });

  it("turns on the module's features and off the desktop-only ones", () => {
    const { host } = togavsuHostForTests();
    setHost(host);
    expect(isPathOpsRuntime()).toBe(true);
    expect(hasHostFiles()).toBe(true);
    expect(isUpdaterRuntime()).toBe(false);
    expect(TOGAVSU_CAPABILITIES).toMatchObject({
      pathOps: true,
      legalBuilders: true,
      print: true,
      folderScan: true,
      word: false,
      windows: false,
      nativeMenus: false,
      updater: false,
      crashReports: false,
      mcpToggle: false,
      revealInFolder: false,
    });
  });

  it("routes path ops through the module, and unsupported ones fail as unavailable", async () => {
    const { host, requests } = togavsuHostForTests();
    setHost(host);
    await expect(pathOpPageCount("doc-1" as never)).resolves.toBe(3);
    expect(requests[0]!.url).toBe("/m/pdf/api/host/path_op_page_count");
    const { revealGrantInFolder } = await import("../pathOps");
    await expect(revealGrantInFolder("doc-1" as never)).rejects.toBeInstanceOf(PathOpsUnavailableError);
  });

  it("derives the API base from the app base", () => {
    expect(apiBaseFromAppBase("/m/pdf/app/")).toBe("/m/pdf/api");
    expect(apiBaseFromAppBase("/")).toBe("/api");
  });
});
