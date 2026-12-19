// Togavsu: new file. Startup for the module build, run by main.tsx before the
// app renders: read the context token, install the Togavsu host, load the
// viewer's preferences into HostStorage, load the firm's effective court packs
// and default pack, offer formbook court templates, and start pdf.js for an
// opaque origin.

import { loadHostCourtPacks, setCourtPackDefault } from "../courtPacks";
import { createHttpCourtTemplateTransport, setCourtTemplateTransport } from "../courtTemplates";
import { installPdfjsWorkerForModule } from "../pdfjs";
import { setHost } from "./index";
import { HostStorage, installHostStorage } from "./hostStorage";
import type { TogavsuApi } from "./togavsuApi";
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

function warn(what: string, error: unknown): void {
  // Messages come from the module's error bodies; the token is never in them.
  console.warn(`${what}: ${error instanceof Error ? error.message : String(error)}`);
}

/** The module settings the UI reads at startup (`GET /config`). */
async function loadDefaultPackId(api: TogavsuApi): Promise<string | undefined> {
  const config = await api.json<{ default_pack?: unknown } | null>("/config");
  const id = config?.default_pack;
  return typeof id === "string" && id.length > 0 ? id : undefined;
}

/**
 * Court data for the module: Case Caption's court templates go through the
 * module API, and the firm's effective packs (bundled values merged with firm
 * settings) replace the bundled packs, with the module's default pack. If the
 * packs can't be loaded, RaioPDF's bundled packs stay, still with the module's
 * default when a bundled pack has that id.
 */
export async function installModuleCourtData(api: TogavsuApi): Promise<void> {
  setCourtTemplateTransport(
    createHttpCourtTemplateTransport((path, init) => api.rawRequest(`/${path}`, init)),
  );

  let defaultPackId: string | undefined;
  try {
    defaultPackId = await loadDefaultPackId(api);
  } catch (error) {
    warn("RaioPDF could not read the PDF module's settings from Togavsu", error);
  }

  try {
    await loadHostCourtPacks((path) => api.json<unknown>(`/${path}`), { defaultPackId });
  } catch (error) {
    warn("RaioPDF could not load the firm's court packs from Togavsu; using the bundled packs", error);
    if (defaultPackId) {
      try {
        setCourtPackDefault(defaultPackId);
      } catch (defaultError) {
        warn("RaioPDF could not use the module's default court pack", defaultError);
      }
    }
  }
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

  // Court packs load beside the preferences, before the app renders.
  const courtData = installModuleCourtData(host.api);
  let prefs: Record<string, string> = {};
  try {
    prefs = await host.api.loadPrefs();
  } catch (error) {
    warn("RaioPDF could not load your preferences from Togavsu", error);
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

  await courtData;

  const pdfjsMode = await installPdfjsWorkerForModule((url) => fetch(url, { credentials: "omit" }));
  // Shows which pdf.js mode started (blob worker or main thread), for support and tests.
  document.documentElement.dataset.togavsuPdfjs = pdfjsMode;

  return { host, pickers };
}
