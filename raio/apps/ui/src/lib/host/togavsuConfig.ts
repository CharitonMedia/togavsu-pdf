// Togavsu: new file. The module settings the app reads at startup
// (`GET /config`, docs/contracts/host-api.md, App settings), read by the
// server's own names.

import type { ModuleConfigResponse } from "./togavsuApi";

export interface ModuleConfig {
  /** `default_pack`: the firm's default court pack. */
  defaultPackId: string | undefined;
  /** `ocr_languages`: the OCR languages the module offers. */
  ocrLanguages: readonly string[];
  /** `large_doc_threshold_bytes`: above this a document opens as a stream. */
  largeDocThresholdBytes: number | null;
  /** `node_lane_max_bytes`: the largest input the one-shot lane takes. */
  nodeLaneMaxBytes: number | null;
  /** `max_input_bytes`: the largest file the module takes. */
  maxInputBytes: number | null;
}

export const EMPTY_MODULE_CONFIG: ModuleConfig = Object.freeze({
  defaultPackId: undefined,
  ocrLanguages: Object.freeze([]) as readonly string[],
  largeDocThresholdBytes: null,
  nodeLaneMaxBytes: null,
  maxInputBytes: null,
});

function positiveBytes(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? Math.floor(value) : null;
}

export function parseModuleConfig(raw: ModuleConfigResponse | null | undefined): ModuleConfig {
  if (!raw || typeof raw !== "object") {
    return EMPTY_MODULE_CONFIG;
  }
  const defaultPack = raw.default_pack;
  const languages = Array.isArray(raw.ocr_languages)
    ? raw.ocr_languages.filter((entry): entry is string => typeof entry === "string" && entry.length > 0)
    : [];
  return {
    defaultPackId: typeof defaultPack === "string" && defaultPack.length > 0 ? defaultPack : undefined,
    ocrLanguages: languages,
    largeDocThresholdBytes: positiveBytes(raw.large_doc_threshold_bytes),
    nodeLaneMaxBytes: positiveBytes(raw.node_lane_max_bytes),
    maxInputBytes: positiveBytes(raw.max_input_bytes),
  };
}
