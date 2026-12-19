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
  return getDocument({
    data: copy,
    cMapUrl: `${pdfjsAssetBaseUrl}cmaps/`,
    cMapPacked: true,
    standardFontDataUrl: `${pdfjsAssetBaseUrl}standard_fonts/`,
    wasmUrl: `${pdfjsAssetBaseUrl}wasm/`,
  }).promise;
}

/**
 * Streamed open over a range transport [R1-4]. BOTH `disableAutoFetch` and
 * `disableStream` are required together — per pdf.js docs, autoFetch only
 * behaves with streaming off; with either flag missing, pdf.js pulls the
 * whole file in the background and defeats the point of the transport.
 */
export async function loadStreamedPdfDocument(
  transport: PDFDataRangeTransport,
): Promise<PDFDocumentProxy> {
  return getDocument({
    range: transport,
    rangeChunkSize: STREAMED_RANGE_CHUNK_SIZE,
    disableAutoFetch: true,
    disableStream: true,
    cMapUrl: `${pdfjsAssetBaseUrl}cmaps/`,
    cMapPacked: true,
    standardFontDataUrl: `${pdfjsAssetBaseUrl}standard_fonts/`,
    wasmUrl: `${pdfjsAssetBaseUrl}wasm/`,
  }).promise;
}

export function getPdfLoadErrorMessage(error: unknown): string {
  if (error instanceof PasswordException) {
    return "This PDF is encrypted. Preview is available after removing encryption with the open password.";
  }

  return "This PDF opened, but the preview could not be rendered.";
}
