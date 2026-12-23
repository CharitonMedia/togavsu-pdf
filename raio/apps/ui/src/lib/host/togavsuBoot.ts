// Togavsu: new file. Startup for the module build, run by main.tsx before the
// app renders: read the context token, install the Togavsu host, load the
// viewer's preferences into HostStorage, load the firm's effective court packs
// and default pack, offer formbook court templates, and start pdf.js for an
// opaque origin.

import {
  applyFirmOverrides,
  effectivePackFromBundledJson,
  validateJurisdictionPack,
  type FirmOverride,
} from "@raiopdf/rules";
import { loadHostCourtPacks, setCourtPackDefault } from "../courtPacks";
import { createHttpCourtTemplateTransport, setCourtTemplateTransport } from "../courtTemplates";
import { setLargeDocThresholdBytes } from "../largeDocThreshold";
import { installPdfjsWorkerForModule } from "../pdfjs";
import { setHost } from "./index";
import { HostStorage, installHostStorage } from "./hostStorage";
import type { PackFirmValue, PackResponse, TogavsuApi } from "./togavsuApi";
import { EMPTY_MODULE_CONFIG, parseModuleConfig, type ModuleConfig } from "./togavsuConfig";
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

/** A firm value as `@raiopdf/rules` merges it (contract, Packs and templates). */
export function firmOverrideFrom(value: PackFirmValue): FirmOverride {
  const name = typeof value.changed_by_name === "string" && value.changed_by_name.trim() ? value.changed_by_name : value.changed_by;
  return { pointer: value.pointer, value: value.value, changedBy: name, changedAt: value.changed_at };
}

/**
 * The effective pack for `GET /packs/{id}`: the server answers the pack as
 * shipped (or the firm pack) and the firm values, and the merge runs here in
 * `@raiopdf/rules` so the server never re-implements it.
 */
export function effectivePackFromResponse(response: PackResponse): unknown {
  if (!response || typeof response !== "object" || !Array.isArray(response.firm_values)) {
    throw new Error("The host's pack answer has no firm values list.");
  }
  const overrides = response.firm_values.map(firmOverrideFrom);
  const result = response.source === "firm"
    ? applyFirmOverrides(validateJurisdictionPack(response.pack, `firm pack ${response.id}`), overrides)
    : effectivePackFromBundledJson(response.pack, overrides);
  if (!result.ok) {
    throw new Error(`The ${response.id} court pack could not be merged with the firm's values: ${result.errors.map((entry) => entry.reason).join("; ")}`);
  }
  return result.pack;
}

/**
 * The request function `loadHostCourtPacks` reads packs through: `packs` is the
 * server's list as is, and `packs/{id}` answers the effective pack.
 */
export function effectivePacksRequest(api: TogavsuApi): (path: string) => Promise<unknown> {
  return async (path) => {
    const match = /^packs\/([^/]+)$/u.exec(path);
    if (match) {
      return effectivePackFromResponse(await api.getPack(decodeURIComponent(match[1]!)));
    }
    return api.json<unknown>(`/${path}`);
  };
}

/** The module settings the UI reads at startup (`GET /config`). */
export async function loadModuleConfig(api: TogavsuApi): Promise<ModuleConfig> {
  return parseModuleConfig(await api.loadConfig());
}

/**
 * Court data for the module: Case Caption's court templates go through the
 * module API, and the firm's effective packs (bundled values merged with firm
 * settings) replace the bundled packs, with the module's default pack. If the
 * packs can't be loaded, RaioPDF's bundled packs stay, still with the module's
 * default when a bundled pack has that id.
 */
export async function installModuleCourtData(
  api: TogavsuApi,
  onConfig: (config: ModuleConfig) => void = () => undefined,
): Promise<void> {
  setCourtTemplateTransport(
    createHttpCourtTemplateTransport((path, init) => api.rawRequest(`/${path}`, init)),
  );

  let config: ModuleConfig = EMPTY_MODULE_CONFIG;
  try {
    config = await loadModuleConfig(api);
  } catch (error) {
    warn("RaioPDF could not read the PDF module's settings from Togavsu", error);
  }
  onConfig(config);
  const defaultPackId = config.defaultPackId;

  try {
    await loadHostCourtPacks(effectivePacksRequest(api), { defaultPackId });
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
    // Togavsu: explicit "Open here" from the recent documents list.
    takeOverStartupRecovery: params.get("take_over") === "1",
    apiBase: apiBaseFromAppBase(import.meta.env.BASE_URL),
  });
  setHost(host);

  // Court packs load beside the preferences, before the app renders.
  const courtData = installModuleCourtData(host.api, (config) => {
    host.setConfig(config);
    if (config.largeDocThresholdBytes !== null) {
      setLargeDocThresholdBytes(config.largeDocThresholdBytes);
    }
  });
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
