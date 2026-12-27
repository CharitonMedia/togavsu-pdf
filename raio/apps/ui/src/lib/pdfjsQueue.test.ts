// Togavsu: C04 regression. The module build shares ONE pdf.js worker across
// every document (GlobalWorkerOptions.workerPort). pdf.js refuses a new
// getDocument while a destroy is in flight on that port ("PDFWorker.create -
// the worker is being destroyed"), so the preview reload after a page
// mutation (rotate, delete, reorder ...) must run strictly after the old
// document's destroy. These tests pin that contract in lib/pdfjs.ts; desktop
// builds, which never set workerPort, must stay pass-through.
import { afterEach, describe, expect, it, vi } from "vitest";
import { GlobalWorkerOptions, type PDFDocumentProxy } from "pdfjs-dist";
import { destroyPdfDocument, loadPdfDocument, loadStreamedPdfDocument } from "./pdfjs";
import { RaioPdfRangeTransport } from "./pdfRangeTransport";

const pdfjsMock = vi.hoisted(() => ({
  getDocument: vi.fn(),
}));

vi.mock("pdfjs-dist", () => ({
  GlobalWorkerOptions: { workerSrc: "", workerPort: null },
  OPS: {},
  PasswordException: class PasswordException extends Error {},
  TextLayer: class TextLayer {},
  getDocument: pdfjsMock.getDocument,
  // pdfRangeTransport.ts extends this at module scope.
  PDFDataRangeTransport: class PDFDataRangeTransport {
    length: number;

    constructor(length: number, _progressiveDoneCallback?: unknown) {
      this.length = length;
      void _progressiveDoneCallback;
    }

    abort() {}
  },
}));

const delay = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

type Events = string[];

function fakeDocument(events: Events, name: string, durationMs = 0): PDFDocumentProxy {
  return {
    loadingTask: {
      destroy: async () => {
        events.push(`${name}:start`);
        if (durationMs > 0) {
          await delay(durationMs);
        }
        events.push(`${name}:end`);
      },
    },
  } as unknown as PDFDocumentProxy;
}

function recordLoads(events: Events, label: string): void {
  pdfjsMock.getDocument.mockImplementation(() => {
    events.push(`${label}:start`);
    return { promise: Promise.resolve({ numPages: 2 }) };
  });
}

// The module's shared worker port, as installed by installPdfjsWorkerForModule.
const sharedPort = {} as unknown as Worker;

afterEach(() => {
  GlobalWorkerOptions.workerPort = null;
  pdfjsMock.getDocument.mockReset();
});

describe("the shared worker task queue (C04)", () => {
  it("runs destroy before the next load on the shared worker port", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];
    recordLoads(events, "load");

    // The preview effect fires the new load in the same tick as the cleanup's
    // destroy -- the exact race that used to leave zero canvases.
    const destroying = destroyPdfDocument(fakeDocument(events, "destroy", 20));
    const loading = loadPdfDocument(new Uint8Array([0x25, 0x50, 0x44, 0x46]));

    await Promise.all([destroying, loading]);

    expect(events).toEqual(["destroy:start", "destroy:end", "load:start"]);
  });

  it("keeps queued operations in order", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];
    recordLoads(events, "load");

    const first = destroyPdfDocument(fakeDocument(events, "destroy-1", 10));
    const loading = loadPdfDocument(new Uint8Array([1]));
    const second = destroyPdfDocument(fakeDocument(events, "destroy-2"));

    await Promise.all([first, loading, second]);

    expect(events).toEqual([
      "destroy-1:start",
      "destroy-1:end",
      "load:start",
      "destroy-2:start",
      "destroy-2:end",
    ]);
  });

  it("keeps the queue usable after a failed destroy", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    recordLoads([], "load");

    await expect(
      destroyPdfDocument({
        loadingTask: {
          destroy: async () => {
            throw new Error("destroy failed");
          },
        },
      } as unknown as PDFDocumentProxy),
    ).rejects.toThrow("destroy failed");

    // The next load still runs: a failed teardown must not wedge the preview
    // for every later mutation.
    await expect(loadPdfDocument(new Uint8Array([1]))).resolves.toBeDefined();
    expect(pdfjsMock.getDocument).toHaveBeenCalledTimes(1);
  });

  it("schedules streamed loads through the same queue", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];
    recordLoads(events, "stream");

    const destroying = destroyPdfDocument(fakeDocument(events, "destroy", 10));
    const loading = loadStreamedPdfDocument({} as never);

    await Promise.all([destroying, loading]);

    expect(events.indexOf("destroy:end")).toBeLessThan(events.indexOf("stream:start"));
  });

  it("releases the shared queue when an in-flight streamed load is aborted", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];

    pdfjsMock.getDocument
      .mockImplementationOnce(() => {
        events.push("stream:start");
        return {
          // Simulates a stranded streamed load whose range transport dropped reads.
          promise: new Promise(() => undefined),
          destroy: async () => {
            events.push("stream-destroy:start");
            await delay(15);
            events.push("stream-destroy:end");
          },
        };
      })
      .mockImplementationOnce(() => {
        events.push("next-load:start");
        return { promise: Promise.resolve({ numPages: 1 }) };
      });

    const transport = new RaioPdfRangeTransport(1024, async () => new Uint8Array(0));
    const streamed = loadStreamedPdfDocument(transport);
    const nextLoad = loadPdfDocument(new Uint8Array([0x25, 0x50, 0x44, 0x46]));

    await delay(5);
    transport.abort();

    await expect(streamed).rejects.toThrow("Streamed PDF load aborted.");
    await expect(nextLoad).resolves.toEqual({ numPages: 1 });
    expect(events).toEqual([
      "stream:start",
      "stream-destroy:start",
      "stream-destroy:end",
      "next-load:start",
    ]);
  });

  it("awaits loadingTask.destroy() before starting the next load even if promise rejects early", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];

    pdfjsMock.getDocument
      .mockImplementationOnce(() => {
        events.push("stream:start");
        let rejectTask!: (error: Error) => void;
        const promise = new Promise((_resolve, reject) => {
          rejectTask = reject;
        });
        return {
          promise,
          destroy: async () => {
            events.push("stream-destroy:start");
            rejectTask(new Error("Worker was destroyed"));
            await delay(15);
            events.push("stream-destroy:end");
          },
        };
      })
      .mockImplementationOnce(() => {
        events.push("next-load:start");
        return { promise: Promise.resolve({ numPages: 2 }) };
      });

    const transport = new RaioPdfRangeTransport(1024, async () => new Uint8Array(0));
    const streamed = loadStreamedPdfDocument(transport);
    const nextLoad = loadPdfDocument(new Uint8Array([1]));

    await delay(5);
    transport.abort();

    await expect(streamed).rejects.toThrow("Worker was destroyed");
    await expect(nextLoad).resolves.toEqual({ numPages: 2 });
    expect(events).toEqual([
      "stream:start",
      "stream-destroy:start",
      "stream-destroy:end",
      "next-load:start",
    ]);
  });

  it("skips getDocument when a queued streamed load is aborted before its turn", async () => {
    GlobalWorkerOptions.workerPort = sharedPort;
    const events: Events = [];
    recordLoads(events, "next-load");

    const destroying = destroyPdfDocument(fakeDocument(events, "destroy", 15));
    const transport = new RaioPdfRangeTransport(1024, async () => new Uint8Array(0));
    const streamed = loadStreamedPdfDocument(transport);
    const nextLoad = loadPdfDocument(new Uint8Array([1]));

    // Abort while still waiting behind the prior destroy.
    transport.abort();

    await destroying;
    await expect(streamed).rejects.toThrow("Streamed PDF load aborted.");
    await expect(nextLoad).resolves.toEqual({ numPages: 2 });
    expect(pdfjsMock.getDocument).toHaveBeenCalledTimes(1);
    expect(events).toEqual(["destroy:start", "destroy:end", "next-load:start"]);
  });
});

describe("without a worker port (desktop and plain browser)", () => {
  it("leaves loads and destroys unscheduled", async () => {
    GlobalWorkerOptions.workerPort = null;
    const events: Events = [];
    recordLoads(events, "load");
    let destroyFinished = false;

    const destroying = destroyPdfDocument({
      loadingTask: {
        destroy: async () => {
          await delay(20);
          destroyFinished = true;
          events.push("destroy:end");
        },
      },
    } as unknown as PDFDocumentProxy);

    await loadPdfDocument(new Uint8Array([1]));

    // The load did not wait for the destroy: the pass-through path is unchanged.
    expect(destroyFinished).toBe(false);
    expect(events).toEqual(["load:start"]);

    await destroying;
    expect(destroyFinished).toBe(true);
  });
});