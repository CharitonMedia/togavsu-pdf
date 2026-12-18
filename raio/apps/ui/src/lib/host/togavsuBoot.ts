// Togavsu: new file. Startup for the module build, run by main.tsx before the
// app renders: read the context token, install the Togavsu host, load the
// viewer's preferences into HostStorage, and start pdf.js for an opaque origin.

import { installPdfjsWorkerForModule } from "../pdfjs";
import { setHost } from "./index";
import { HostStorage, installHostStorage } from "./hostStorage";
import { createTogavsuHost, type TogavsuHost } from "./togavsuHost";
import { createPickerService } from "./togavsuPickers";

/** Keys that RaioPDF keeps in sessionStorage; everything else is localStorage. */
const SESSION_KEYS: ReadonlySet<string> = new Set(["raiopdf.errorBoundary.reloadAttempts"]);

export type PickerService = ReturnType<typeof createPickerService>;

export interface TogavsuBoot {
  host: TogavsuHost;
  pickers: PickerService;
}

/** `/m/pdf/app/` serves the app; the API is its sibling `/m/pdf/api`. */
export function apiBaseFromAppBase(appBase: string): string {
  const trimmed = appBase.replace(/\/+$/, "");
  return trimmed.endsWith("/app") ? `${trimmed.slice(0, -"/app".length)}/api` : `${trimmed}/api`;
}

export async function bootTogavsu(): Promise<TogavsuBoot> {
  // The token is read once and kept in memory only.
  const params = new URLSearchParams(window.location.search);
  const contextToken = params.get("context");
  const startupDocumentId = params.get("doc");

  const pickers = createPickerService();
  const host = createTogavsuHost({
    contextToken,
    pickers,
    startupDocumentId,
    apiBase: apiBaseFromAppBase(import.meta.env.BASE_URL),
  });
  setHost(host);

  let prefs: Record<string, string> = {};
  try {
    prefs = await host.api.loadPrefs();
  } catch (error) {
    console.warn(
      `RaioPDF could not load your preferences from Togavsu: ${
        error instanceof Error ? error.message : String(error)
      }`,
    );
  }
  const localValues: Record<string, string> = {};
  const sessionValues: Record<string, string> = {};
  for (const [key, value] of Object.entries(prefs ?? {})) {
    if (typeof value !== "string") {
      continue;
    }
    (SESSION_KEYS.has(key) ? sessionValues : localValues)[key] = value;
  }
  installHostStorage(
    new HostStorage(localValues, host.api),
    new HostStorage(sessionValues, host.api),
  );

  const pdfjsMode = await installPdfjsWorkerForModule((url) => fetch(url, { credentials: "omit" }));
  // Shows which pdf.js mode started (blob worker or main thread), for support and tests.
  document.documentElement.dataset.togavsuPdfjs = pdfjsMode;

  return { host, pickers };
}
