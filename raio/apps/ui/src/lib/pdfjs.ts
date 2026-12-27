import {
  GlobalWorkerOptions,
  OPS,
  PasswordException,
  TextLayer,
  getDocument,
  type PDFDataRangeTransport,
  type PDFDocumentProxy,
  type PDFPageProxy,
} from "pdfjs-dist";
import pdfWorkerUrl from "pdfjs-dist/build/pdf.worker.mjs?url";
import { STREAMED_RANGE_CHUNK_SIZE } from "./pdfRangeTransport";

GlobalWorkerOptions.workerSrc = pdfWorkerUrl;

export type { PDFDocumentProxy, PDFPageProxy };
export { OPS, PasswordException, TextLayer };

// Togavsu: in the module build the asset base is absolute, because pdf.js may
// fetch cMaps, fonts and wasm from a blob-URL worker, where a path would
// resolve against the blob URL instead of /m/pdf/app/.
const pdfjsAssetBaseUrl = import.meta.env.MODE === "togavsu"
  ? new URL(`${import.meta.env.BASE_URL}pdfjs/`, document.baseURI).href
  : `${import.meta.env.BASE_URL}pdfjs/`;

// Togavsu: the module frame is an opaque origin, where a worker loaded from
// the server's URL is refused. Load the worker script with fetch and start it
// from a blob URL; if the browser refuses that too, run pdf.js on the main
// thread (the `disableWorker` mode). Called once at startup in the module build.
export async function installPdfjsWorkerForModule(
  fetchImpl: (url: string) => Promise<Response> = (url) => fetch(url),
): Promise<"blob-worker" | "main-thread"> {
  const absoluteWorkerUrl = new URL(pdfWorkerUrl, document.baseURI).href;
  GlobalWorkerOptions.workerSrc = absoluteWorkerUrl;
  try {
    const response = await fetchImpl(absoluteWorkerUrl);
    if (!response.ok) {
      throw new Error(`worker script answered ${response.status}`);
    }
    // Chromium refuses module workers from a blob URL in an opaque origin but
    // runs classic ones, so the module script becomes a classic one: its one
    // `export` statement goes, and `import.meta.url` becomes the script's URL.
    // A script that still isn't classic-safe fails to start and falls back.
    const classicSource = (await response.text())
      .replace(/import\.meta\.url/g, JSON.stringify(absoluteWorkerUrl))
      .replace(/^export\s*\{[^}]*\};?\s*$/gm, "");
    const blobUrl = URL.createObjectURL(
      new Blob([classicSource], { type: "text/javascript" }),
    );
    const worker = new Worker(blobUrl);
    // pdf.js's worker posts one message when it has loaded; an error event
    // means the browser refused to run it.
    await new Promise<void>((resolve, reject) => {
      worker.addEventListener("message", () => resolve(), { once: true });
      worker.addEventListener("error", (event) => {
        worker.terminate();
        reject(new Error(event.message || "worker refused"));
      }, { once: true });
    });
    GlobalWorkerOptions.workerPort = worker;
    return "blob-worker";
  } catch {
    const workerModule = (await import(/* @vite-ignore */ absoluteWorkerUrl)) as {
      WorkerMessageHandler: unknown;
    };
    (globalThis as { pdfjsWorker?: unknown }).pdfjsWorker = workerModule;
    return "main-thread";
  }
}

export async function loadPdfDocument(bytes: Uint8Array): Promise<PDFDocumentProxy> {
  const copy = new Uint8Array(bytes);
  return runOnTaskQueue(() =>
    getDocument({
      data: copy,
      cMapUrl: `${pdfjsAssetBaseUrl}cmaps/`,
      cMapPacked: true,
      standardFontDataUrl: `${pdfjsAssetBaseUrl}standard_fonts/`,
      wasmUrl: `${pdfjsAssetBaseUrl}wasm/`,
    }).promise,
  );
}

// Togavsu: C04 — duck-typed abort surface implemented by RaioPdfRangeTransport
// so canceled streamed loads can destroy their loadingTask and release the
// shared worker queue.
type AbortableRangeTransport = PDFDataRangeTransport & {
  readonly aborted?: boolean;
  onAbort?: (listener: () => void) => () => void;
};

/**
 * Streamed open over a range transport [R1-4]. BOTH `disableAutoFetch` and
 * `disableStream` are required together — per pdf.js docs, autoFetch only
 * behaves with streaming off; with either flag missing, pdf.js pulls the
 * whole file in the background and defeats the point of the transport.
 */
export async function loadStreamedPdfDocument(
  transport: PDFDataRangeTransport,
): Promise<PDFDocumentProxy> {
  const abortable = transport as AbortableRangeTransport;
  return runOnTaskQueue(async () => {
    // Togavsu: C04 — skip starting getDocument if the transport was already
    // aborted while waiting in the shared queue.
    if (abortable.aborted) {
      throw new Error("Streamed PDF load aborted.");
    }

    const loadingTask = getDocument({
      range: transport,
      rangeChunkSize: STREAMED_RANGE_CHUNK_SIZE,
      disableAutoFetch: true,
      disableStream: true,
      cMapUrl: `${pdfjsAssetBaseUrl}cmaps/`,
      cMapPacked: true,
      standardFontDataUrl: `${pdfjsAssetBaseUrl}standard_fonts/`,
      wasmUrl: `${pdfjsAssetBaseUrl}wasm/`,
    });

    if (typeof abortable.onAbort !== "function") {
      return loadingTask.promise;
    }

    // Togavsu: C04 — if the transport aborts before the streamed open resolves
    // (closing or switching away from a large PDF), destroy the loadingTask
    // and await its teardown before releasing the shared worker queue.
    let destroyPromise: Promise<void> | null = null;
    let rejectCancelled: ((reason: Error) => void) | null = null;
    const cancelledPromise = new Promise<never>((_resolve, reject) => {
      rejectCancelled = reject;
    });

    const unsubscribe = abortable.onAbort(() => {
      if (destroyPromise) {
        return;
      }
      destroyPromise = Promise.resolve()
        .then(() =>
          typeof loadingTask.destroy === "function" ? loadingTask.destroy() : undefined,
        )
        .catch(() => undefined);
      void destroyPromise.finally(() => {
        rejectCancelled?.(new Error("Streamed PDF load aborted."));
      });
    });

    const taskPromise = loadingTask.promise;
    void taskPromise.catch(() => undefined);
    void cancelledPromise.catch(() => undefined);

    try {
      return await Promise.race([taskPromise, cancelledPromise]);
    } finally {
      unsubscribe();
      if (destroyPromise) {
        await destroyPromise;
      }
    }
  });
}

// Togavsu: C04. The module build shares ONE blob-URL worker across every
// document through GlobalWorkerOptions.workerPort (installPdfjsWorkerForModule
// above). pdf.js caches one PDFWorker per port and marks it "being destroyed"
// the moment a loading task's destroy() starts, refusing new getDocument calls
// on that port until the destroy finishes. Every page mutation (rotate,
// delete, reorder, OCR ...) commits new bytes, which tears the old preview
// down and loads a new one in the same frame — unserialized, the new load
// always loses that race and the preview dies with "PDFWorker.create - the
// worker is being destroyed", leaving zero canvases. So every destroy goes
// through destroyPdfDocument and every load through the two loaders above,
// and the two run in order — the await pattern pdf.js's own error message
// asks for. Desktop and plain-browser builds never set workerPort, so they
// take the pass-through path and are unchanged.
let taskQueue: Promise<void> = Promise.resolve();

function runOnTaskQueue<T>(operation: () => Promise<T>): Promise<T> {
  if (!GlobalWorkerOptions.workerPort) {
    return operation();
  }

  const running = taskQueue.then(operation);
  // The queue itself never rejects; each caller still sees its own result.
  taskQueue = running.then(() => undefined, () => undefined);
  return running;
}

/**
 * Togavsu: C04. Destroys a loaded pdf.js document through the shared task
 * queue, so a load that follows never races this destroy on the module's
 * shared worker port. Resolves when the document is fully destroyed.
 */
export function destroyPdfDocument(
  pdfDocument: Pick<PDFDocumentProxy, "loadingTask">,
): Promise<void> {
  return runOnTaskQueue(() => pdfDocument.loadingTask.destroy());
}

export function getPdfLoadErrorMessage(error: unknown): string {
  if (error instanceof PasswordException) {
    return "This PDF is encrypted. Preview is available after removing encryption with the open password.";
  }

  return "This PDF opened, but the preview could not be rendered.";
}
