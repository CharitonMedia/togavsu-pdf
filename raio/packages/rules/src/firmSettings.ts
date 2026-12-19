// Togavsu: firm settings over jurisdiction packs, added for the Togavsu PDF module.
//
// Every value a pack holds can be changed by a firm admin. A change is stored as
// one override: { pointer (RFC 6901 JSON Pointer), value, changedBy, changedAt }.
// These pure functions merge overrides over a pack that already passed its
// integrity check, validate the result with the pack loader's own validation,
// and mark each firm value so preflight and Prepare for Filing cite it next to
// the original authority. preflight() and resolvePrepPlan() take the merged
// pack as is: it is a JurisdictionPack with one extra field, firmSettings.

import manifestJson from "../data/packs.manifest.json" with { type: "json" };
import { verifyBundledPackIntegrity, type PackManifest } from "./packIntegrity.js";
import { validateJurisdictionPack } from "./packLoader.js";
import { getPack, listPacks, UNKNOWN_PACK_ID } from "./registry.js";
import type { ConstraintEntry, JurisdictionPack, JurisdictionPackId } from "./types.js";

/** One firm value, as the module stores it (pack_overrides). */
export type FirmOverride = {
  /** RFC 6901 JSON Pointer into the pack, for example "/maxFileBytes" or "/ocr/stance". */
  pointer: string;
  value: unknown;
  /** Display name of the person who changed it. */
  changedBy: string;
  /** When it was changed: YYYY-MM-DD or an ISO 8601 date-time. */
  changedAt: string;
};

/** How a firm value is marked in the effective pack. */
export type FirmSettingMark = {
  pointer: string;
  value: unknown;
  /** The bundled (or base) value at the pointer; absent when the base had none. */
  bundledValue?: unknown;
  changedBy: string;
  changedAt: string;
  /** "Firm setting (changed by <name> on <date>)" */
  citation: string;
  /** Preflight check and constraint ids, and Prepare for Filing step ids, that depend on this value. */
  checkIds: readonly string[];
};

/** A pack with firm values merged in. Authorities touched by a firm value carry its citation. */
export type EffectivePack = JurisdictionPack & {
  firmSettings: readonly FirmSettingMark[];
};

export type FirmOverrideError = {
  /** Index of the override in the list given, when one override caused the error. */
  index?: number;
  pointer?: string;
  reason: string;
};

export type FirmOverridesResult =
  | { ok: true; pack: EffectivePack }
  | { ok: false; errors: readonly FirmOverrideError[] };

export type FirmResetResult =
  | { ok: true; pack: EffectivePack; overrides: readonly FirmOverride[]; removed: boolean }
  | { ok: false; errors: readonly FirmOverrideError[] };

export type FirmPackResult =
  | { ok: true; pack: JurisdictionPack }
  | { ok: false; errors: readonly FirmOverrideError[] };

/** Pointers a firm may not change: they name the pack itself. */
export const PROTECTED_POINTERS: readonly string[] = ["/id", "/schemaVersion"];

export const FIRM_PACK_ID_PATTERN = /^[a-z0-9][a-z0-9-]{1,62}$/u;

/** Prepare for Filing step each pack field feeds, so a step can cite a firm value too. */
const PREP_STEPS: Record<string, readonly string[]> = {
  pdfa: ["convert-pdfa"],
  activeContent: ["sanitize-content"],
  encryption: ["remove-encryption"],
  embeddedFiles: ["sanitize-content"],
  metadataScrub: ["scrub-metadata"],
  ocr: ["make-searchable"],
  flattenForms: ["flatten-forms"],
  pageSize: ["normalize-pages"],
  orientation: ["normalize-pages"],
  maxFileBytes: ["split-by-size"],
  recommendedMaxFileBytes: ["split-by-size"],
  splitNaming: ["split-by-size"],
};

const POLICY_KEYS = {
  pdfa: "pdfa",
  activeContent: "active-content",
  encryption: "encryption",
  embeddedFiles: "embedded-files",
  metadataScrub: "metadata-scrub",
  ocr: "searchable-text",
  flattenForms: "flatten-forms",
} as const satisfies Record<string, string>;

type PolicyKey = keyof typeof POLICY_KEYS;

const TOP_LEVEL_CHECKS: Record<string, readonly string[]> = {
  pageSize: ["page-size-orientation"],
  orientation: ["page-size-orientation"],
  clerkStampSpace: ["clerk-stamp-space"],
  maxFileBytes: ["file-size"],
  recommendedMaxFileBytes: ["file-size"],
  maxEnvelopeBytes: ["envelope-size"],
  filenameMaxChars: ["filename", "selection-filenames"],
  filenameCharset: ["filename", "selection-filenames"],
};

const DATE_OR_DATETIME = /^(\d{4}-\d{2}-\d{2})(?:T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:\d{2})?)?$/u;

/** Parse an RFC 6901 JSON Pointer into its reference tokens. Throws on a malformed pointer. */
export function parseJsonPointer(pointer: string): string[] {
  if (typeof pointer !== "string") {
    throw new Error("pointer must be a string");
  }

  if (pointer === "") {
    throw new Error("pointer must name a value inside the pack, not the whole pack");
  }

  if (!pointer.startsWith("/")) {
    throw new Error(`pointer "${pointer}" must start with "/"`);
  }

  return pointer.slice(1).split("/").map((token) => {
    if (/~(?![01])/u.test(token)) {
      throw new Error(`pointer "${pointer}" has an invalid "~" escape`);
    }

    return token.replace(/~1/gu, "/").replace(/~0/gu, "~");
  });
}

/** Build a JSON Pointer from reference tokens. */
export function formatJsonPointer(tokens: readonly string[]): string {
  return tokens.map((token) => `/${token.replace(/~/gu, "~0").replace(/\//gu, "~1")}`).join("");
}

/** "Firm setting (changed by <name> on <date>)" */
export function formatFirmSettingCitation(change: Pick<FirmOverride, "changedBy" | "changedAt">): string {
  const match = DATE_OR_DATETIME.exec(change.changedAt);
  const date = match?.[1] ?? change.changedAt;

  return `Firm setting (changed by ${change.changedBy.trim()} on ${date})`;
}

/** Check a list of overrides against a pack without merging. An empty list means every override is accepted. */
export function checkFirmOverrides(
  base: JurisdictionPack,
  overrides: readonly FirmOverride[],
): readonly FirmOverrideError[] {
  const result = applyFirmOverrides(base, overrides);

  return result.ok ? [] : result.errors;
}

/**
 * Merge firm overrides over a pack. The pack must already have passed its
 * integrity check (use loadEffectiveBundledPack for bundled packs). All or
 * nothing: when any override is refused, or the merged pack fails the loader's
 * validation, nothing is applied and the errors say why.
 */
export function applyFirmOverrides(
  base: JurisdictionPack,
  overrides: readonly FirmOverride[],
): FirmOverridesResult {
  const merged = mergeOverrides(base, overrides);

  if (!merged.ok) {
    return merged;
  }

  return { ok: true, pack: citeFirmSettings(merged.pack, merged.marks) };
}

/**
 * Reset one firm value to the bundled one: drops every override at that
 * pointer or inside it, sets the bundled value inside any override of an
 * object that holds it, and merges the rest again. Refused (nothing changes) when the
 * remaining overrides no longer validate against the base pack.
 */
export function resetFirmValue(
  base: JurisdictionPack,
  overrides: readonly FirmOverride[],
  pointer: string,
): FirmResetResult {
  try {
    parseJsonPointer(pointer);
  } catch (error) {
    return { ok: false, errors: [{ pointer, reason: errorMessage(error) }] };
  }

  // Togavsu: a constraint may be named by its index or its id; both name the same
  // firm value, so reset matches the constraint, not the spelling.
  const all = mergeOverrides(base, overrides);
  const reference = (all.ok ? all.pack : base) as unknown as Record<string, unknown>;
  const target = safeTokens(pointer);
  const targetKey = formatJsonPointer(canonicalTokens(reference, target));
  const targetTokens = canonicalTokens(reference, target);
  const remaining = overrides.filter((override) => {
    if (override.pointer === pointer || formatJsonPointer(canonicalTokens(reference, safeTokens(override.pointer))) === targetKey) {
      return false;
    }
    // Togavsu: a firm value inside the object being reset (/ocr/stance under /ocr)
    // goes with it, so the whole object is the bundled one again.
    const tokens = canonicalTokens(reference, safeTokens(override.pointer));
    if (targetTokens.length > 0 && tokens.length > targetTokens.length && targetTokens.every((token, at) => tokens[at] === token)) {
      return false;
    }

    // A mark at /constraints/<id> for a constraint the firm added stands for the
    // "/constraints/-" value that added it; reset removes that addition only.
    const appendedId = appendedConstraintId(safeTokens(override.pointer), override.value);
    return !(appendedId !== null && target.length === 2 && target[0] === "constraints" && target[1] === appendedId);
  });
  // Togavsu: an override of an object that holds the field (/ocr over /ocr/stance)
  // also supplies the field; it keeps its other values and takes the bundled value
  // for this one, so the reset restores what the bundled pack says.
  const canonicalTarget = targetTokens;
  let rewritten = false;
  const restored = remaining.map((override) => {
    const tokens = canonicalTokens(reference, safeTokens(override.pointer));
    const encloses = tokens.length < canonicalTarget.length && tokens.every((token, at) => canonicalTarget[at] === token);
    if (!encloses) {
      return override;
    }
    const value = valueWithBundledField(base, tokens, override.value, canonicalTarget);
    if (value === undefined) {
      return override;
    }
    rewritten = true;
    return { ...override, value };
  });
  const result = applyFirmOverrides(base, restored);

  if (!result.ok) {
    return result;
  }

  return { ok: true, pack: result.pack, overrides: restored, removed: rewritten || restored.length !== overrides.length };
}

/**
 * Togavsu: the value an override at `outer` holds, with the field at `inner` (a
 * pointer inside it) set back to the bundled pack's value, or taken out where the
 * bundled pack has none. Undefined when the field can't be reached.
 */
function valueWithBundledField(
  base: JurisdictionPack,
  outer: readonly string[],
  value: unknown,
  inner: readonly string[],
): unknown {
  const root = cloneJson(base) as unknown as Record<string, unknown>;
  delete root.firmSettings;
  try {
    writeAt(root, outer, cloneJson(value));
    const bundled = readAt(base, inner);
    if (bundled.found) {
      writeAt(root, inner, cloneJson(bundled.value));
    } else {
      const parent = readAt(root, inner.slice(0, -1));
      const key = inner[inner.length - 1]!;
      if (!parent.found) return undefined;
      if (Array.isArray(parent.value)) {
        const position = arrayIndex(parent.value, key, inner.length === 2 && inner[0] === "constraints");
        if (position === null) return undefined;
        parent.value.splice(position, 1);
      } else if (typeof parent.value === "object" && parent.value !== null) {
        delete (parent.value as Record<string, unknown>)[key];
      } else {
        return undefined;
      }
    }
  } catch {
    return undefined;
  }
  return readAt(root, outer).value;
}

/**
 * Copy a pack (with any firm values merged) into a new firm pack with its own
 * id and name, for a court no bundled pack covers. The copy holds plain
 * values: no firm marks and no citations, since the firm pack is itself firm data.
 */
export function copyPackAsFirmPack(
  base: JurisdictionPack,
  overrides: readonly FirmOverride[],
  target: { id: string; name: string; takenIds?: readonly string[] },
): FirmPackResult {
  const errors: FirmOverrideError[] = [];
  const takenIds = new Set<string>([
    ...(target.takenIds ?? []),
    ...listPacks().map((pack) => pack.id),
    UNKNOWN_PACK_ID,
  ]);

  if (typeof target.id !== "string" || !FIRM_PACK_ID_PATTERN.test(target.id)) {
    errors.push({ reason: "The new pack id must be 2 to 63 lowercase letters, digits or hyphens, starting with a letter or digit." });
  } else if (takenIds.has(target.id)) {
    errors.push({ reason: `A pack with the id "${target.id}" already exists.` });
  }

  if (typeof target.name !== "string" || target.name.trim().length === 0) {
    errors.push({ reason: "The new pack needs a name." });
  }

  if (errors.length > 0) {
    return { ok: false, errors };
  }

  // Togavsu: an effective pack's authorities carry its firm-setting citations; the
  // copy keeps its values but none of those citations, which it has no marks for.
  const merged = mergeOverrides(withoutFirmCitations(base), overrides);

  if (!merged.ok) {
    return merged;
  }

  const raw = { ...cloneJson(merged.pack), id: target.id, name: target.name.trim() };

  try {
    return { ok: true, pack: validateJurisdictionPack(raw, `${target.id} firm pack`) };
  } catch (error) {
    return { ok: false, errors: [{ reason: errorMessage(error) }] };
  }
}

/**
 * Load a bundled pack, verify it against the bundled manifest, and merge firm
 * overrides over it. Refused when the pack is unknown or fails integrity.
 */
export function loadEffectiveBundledPack(
  packId: JurisdictionPackId,
  overrides: readonly FirmOverride[],
): FirmOverridesResult {
  let base: JurisdictionPack;

  try {
    base = getPack(packId);
  } catch (error) {
    return { ok: false, errors: [{ reason: errorMessage(error) }] };
  }

  if (base.id === UNKNOWN_PACK_ID || base.id !== packId) {
    return { ok: false, errors: [{ reason: `${packId} jurisdiction pack failed integrity verification.` }] };
  }

  return applyFirmOverrides(base, overrides);
}

/**
 * Verify a bundled pack's JSON against a manifest, then merge firm overrides.
 * For hosts that read the pack JSON themselves.
 */
export function effectivePackFromBundledJson(
  packJson: unknown,
  overrides: readonly FirmOverride[],
  manifest: PackManifest = manifestJson as PackManifest,
): FirmOverridesResult {
  let base: JurisdictionPack;

  try {
    base = validateJurisdictionPack(packJson, "bundled jurisdiction pack");
  } catch (error) {
    return { ok: false, errors: [{ reason: errorMessage(error) }] };
  }

  const issue = verifyBundledPackIntegrity(manifest, base.id, base);

  if (issue) {
    return { ok: false, errors: [{ reason: `${base.id} jurisdiction pack failed integrity verification: ${issue.reason}` }] };
  }

  return applyFirmOverrides(base, overrides);
}

const CITATION_IN_TEXT = /Firm setting \(changed by .+? on \d{4}-\d{2}-\d{2}\)/gu;

/** The firm-setting citations inside an authority string (as preflight and prep steps carry them). */
export function firmCitationsIn(authority: string | undefined): string[] {
  return authority ? [...new Set(authority.match(CITATION_IN_TEXT) ?? [])] : [];
}

/** True when the pack carries firm marks. */
export function isEffectivePack(pack: JurisdictionPack): pack is EffectivePack {
  return Array.isArray((pack as Partial<EffectivePack>).firmSettings);
}

/** Firm values a pack carries (none for a plain pack). */
export function firmSettingsOf(pack: JurisdictionPack): readonly FirmSettingMark[] {
  return isEffectivePack(pack) ? pack.firmSettings : [];
}

/** Firm values that a preflight check or constraint depends on. */
export function firmSettingsForCheck(pack: JurisdictionPack, checkId: string): readonly FirmSettingMark[] {
  return firmSettingsOf(pack).filter((mark) => mark.checkIds.includes(checkId));
}

/** Firm values on a pack field, such as "ocr" or "maxFileBytes", or on one constraint by id. */
export function firmSettingsForField(pack: JurisdictionPack, field: string): readonly FirmSettingMark[] {
  return firmSettingsOf(pack).filter((mark) => {
    const tokens = safeTokens(mark.pointer);

    return tokens[0] === field || (tokens[0] === "constraints" && mark.checkIds.includes(field));
  });
}

/**
 * Validate an effective pack received as JSON (for example from the module's
 * GET /packs/{id}). The pack part goes through the loader's own validation;
 * firmSettings must be a list of marks.
 */
export function validateEffectivePack(raw: unknown, sourceName: string): EffectivePack {
  const pack = validateJurisdictionPack(raw, sourceName);
  const marksRaw = typeof raw === "object" && raw !== null ? (raw as { firmSettings?: unknown }).firmSettings : undefined;

  if (marksRaw === undefined) {
    return { ...pack, firmSettings: [] };
  }

  if (!Array.isArray(marksRaw)) {
    throw new Error(`${sourceName}.firmSettings must be an array`);
  }

  const firmSettings = marksRaw.map((entry, index): FirmSettingMark => {
    const path = `${sourceName}.firmSettings[${index}]`;

    if (typeof entry !== "object" || entry === null || Array.isArray(entry)) {
      throw new Error(`${path} must be an object`);
    }

    const mark = entry as Record<string, unknown>;

    for (const key of ["pointer", "changedBy", "changedAt", "citation"] as const) {
      if (typeof mark[key] !== "string" || (mark[key] as string).trim().length === 0) {
        throw new Error(`${path}.${key} must be a non-empty string`);
      }
    }

    parseJsonPointer(mark.pointer as string);

    const checkIds = mark.checkIds;
    if (!Array.isArray(checkIds) || checkIds.some((id) => typeof id !== "string")) {
      throw new Error(`${path}.checkIds must be a string array`);
    }

    return {
      pointer: mark.pointer as string,
      value: mark.value,
      ...("bundledValue" in mark && mark.bundledValue !== undefined ? { bundledValue: mark.bundledValue } : {}),
      changedBy: mark.changedBy as string,
      changedAt: mark.changedAt as string,
      citation: mark.citation as string,
      checkIds: checkIds as string[],
    };
  });

  return { ...pack, firmSettings };
}

type MergeResult =
  | { ok: true; pack: JurisdictionPack; marks: FirmSettingMark[] }
  | { ok: false; errors: FirmOverrideError[] };

function mergeOverrides(base: JurisdictionPack, overrides: readonly FirmOverride[]): MergeResult {
  if (!Array.isArray(overrides)) {
    return { ok: false, errors: [{ reason: "overrides must be a list" }] };
  }

  // The base is a plain pack (bundled, or a firm pack). Drop marks if an effective pack was passed.
  const baseJson = cloneJson(base) as unknown as Record<string, unknown>;
  delete baseJson.firmSettings;
  const working = cloneJson(baseJson);
  const errors: FirmOverrideError[] = [];
  const marksByPointer = new Map<string, FirmSettingMark>();

  overrides.forEach((override, index) => {
    const refusal = checkOverrideShape(override);

    if (refusal) {
      errors.push({ index, ...(typeof override?.pointer === "string" ? { pointer: override.pointer } : {}), reason: refusal });
      return;
    }

    let tokens: string[];
    try {
      tokens = parseJsonPointer(override.pointer);
    } catch (error) {
      errors.push({ index, pointer: override.pointer, reason: errorMessage(error) });
      return;
    }

    const canonical = formatJsonPointer(tokens);
    if (PROTECTED_POINTERS.includes(canonical)) {
      errors.push({ index, pointer: override.pointer, reason: `${canonical} names the pack itself and can't be changed; copy the pack into a firm pack instead.` });
      return;
    }

    const bundled = readAt(baseJson, tokens);
    const appendedId = appendedConstraintId(tokens, override.value);

    if (appendedId !== null && readAt(working, ["constraints", appendedId]).found) {
      errors.push({
        index,
        pointer: override.pointer,
        reason: `A constraint with the id "${appendedId}" is already in this pack; change it at /constraints/${appendedId} instead.`,
      });
      return;
    }

    try {
      writeAt(working, tokens, cloneJson(override.value));
    } catch (error) {
      errors.push({ index, pointer: override.pointer, reason: errorMessage(error) });
      return;
    }

    // Each added constraint is its own firm value, marked at its own pointer
    // (/constraints/<id>), so two additions are both disclosed and cited and can
    // be reset one at a time.
    const markPointer = appendedId === null ? override.pointer : formatJsonPointer(["constraints", appendedId]);
    // Togavsu: marks are keyed by the field they change, a constraint by its id
    // however the pointer names it, so a later value replaces the mark of an
    // earlier one at the same field, and a value written over a whole object
    // replaces the marks of the earlier firm values inside it (they would show and
    // cite values no longer in effect).
    const markTokens = canonicalTokens(working, safeTokens(markPointer));
    for (const earlier of [...marksByPointer.keys()]) {
      const earlierTokens = safeTokens(earlier);
      if (earlierTokens.length >= markTokens.length && markTokens.every((token, at) => earlierTokens[at] === token)) {
        marksByPointer.delete(earlier);
      }
    }
    marksByPointer.set(formatJsonPointer(markTokens), {
      pointer: markPointer,
      value: cloneJson(override.value),
      ...(bundled.found ? { bundledValue: cloneJson(bundled.value) } : {}),
      changedBy: override.changedBy.trim(),
      changedAt: override.changedAt,
      citation: formatFirmSettingCitation(override),
      checkIds: [],
    });
  });

  if (errors.length > 0) {
    return { ok: false, errors };
  }

  syncPolicyAuthorities(working, overrides);

  let pack: JurisdictionPack;
  try {
    pack = validateJurisdictionPack(working, `${base.id} jurisdiction pack with firm settings`);
  } catch (error) {
    return { ok: false, errors: [{ reason: errorMessage(error) }] };
  }

  if (pack.id !== base.id || pack.schemaVersion !== base.schemaVersion) {
    return { ok: false, errors: [{ reason: "Firm settings can't change the pack id or schema version." }] };
  }

  if (pack.filenameCharset !== undefined) {
    try {
      new RegExp(pack.filenameCharset, "u");
    } catch (error) {
      return { ok: false, errors: [{ pointer: "/filenameCharset", reason: `filenameCharset is not a valid pattern: ${errorMessage(error)}` }] };
    }
  }

  const missing: FirmOverrideError[] = [];
  overrides.forEach((override, index) => {
    const tokens = safeTokens(override.pointer);
    if (tokens[tokens.length - 1] !== "-" && !readAt(pack, tokens).found) {
      missing.push({ index, pointer: override.pointer, reason: `${override.pointer} is not a field of a jurisdiction pack` });
    }
  });

  if (missing.length > 0) {
    return { ok: false, errors: missing };
  }

  const marks = [...marksByPointer.values()].map((mark) => ({
    ...mark,
    checkIds: checkIdsForPointer(pack, base, safeTokens(mark.pointer)),
  }));

  return { ok: true, pack, marks };
}

function checkOverrideShape(override: FirmOverride): string | null {
  if (typeof override !== "object" || override === null) {
    return "each override must be an object";
  }

  if (typeof override.pointer !== "string") {
    return "pointer must be a string";
  }

  if (!("value" in override) || override.value === undefined) {
    return "value is missing";
  }

  if (!isJsonValue(override.value)) {
    return "value must be plain JSON (strings, finite numbers, booleans, null, arrays and objects)";
  }

  if (typeof override.changedBy !== "string" || override.changedBy.trim().length === 0) {
    return "changedBy must name the person who changed the value";
  }

  if (typeof override.changedAt !== "string" || !DATE_OR_DATETIME.test(override.changedAt) || Number.isNaN(Date.parse(override.changedAt))) {
    return "changedAt must be a date (YYYY-MM-DD) or an ISO 8601 date-time";
  }

  return null;
}

function checkIdsForPointer(
  merged: JurisdictionPack,
  base: JurisdictionPack,
  tokens: readonly string[],
): string[] {
  const [head, second] = tokens;
  const ids = new Set<string>();

  if (head === undefined) {
    return [];
  }

  if (head === "constraints") {
    if (second === undefined) {
      for (const constraint of merged.constraints) ids.add(constraint.id);
    } else if (second === "-") {
      const added = merged.constraints[merged.constraints.length - 1];
      if (added) ids.add(added.id);
    } else {
      const constraint = resolveConstraint(merged.constraints, second) ?? resolveConstraint(base.constraints, second);
      if (constraint) ids.add(constraint.id);
      const mergedAtIndex = /^\d+$/u.test(second) ? merged.constraints[Number(second)] : undefined;
      if (mergedAtIndex) ids.add(mergedAtIndex.id);
      // The authority of a constraint that backs a policy is the policy's too
      // (syncPolicyAuthorities), so it feeds the policy's prep step as well.
      if (touchesConstraintAuthority(tokens)) {
        for (const field of policyFieldsFor(ids)) {
          for (const id of PREP_STEPS[field] ?? []) ids.add(id);
        }
      }
    }
  } else if (head in POLICY_KEYS) {
    ids.add(POLICY_KEYS[head as PolicyKey]);
  } else if (head === "userConfigurable") {
    if (second === undefined || second === "maxFileBytes") {
      ids.add("file-size");
      ids.add("split-by-size");
    }
    if (second === undefined || second === "maxEnvelopeBytes") ids.add("envelope-size");
  } else {
    for (const id of TOP_LEVEL_CHECKS[head] ?? []) ids.add(id);
  }

  for (const id of PREP_STEPS[head] ?? []) ids.add(id);

  return [...ids];
}

function citeFirmSettings(pack: JurisdictionPack, marks: readonly FirmSettingMark[]): EffectivePack {
  const cited = cloneJson(pack) as unknown as {
    constraints: ConstraintEntry[];
  } & Record<string, unknown>;

  for (const mark of marks) {
    const tokens = safeTokens(mark.pointer);
    const policyKeys: PolicyKey[] = tokens[0] !== undefined && tokens[0] in POLICY_KEYS
      ? [tokens[0] as PolicyKey]
      : touchesConstraintAuthority(tokens)
        ? policyFieldsFor(mark.checkIds)
        : [];

    for (const checkId of mark.checkIds) {
      const constraint = cited.constraints.find((entry) => entry.id === checkId);
      if (constraint) {
        (constraint as { authority: string }).authority = appendCitation(constraint.authority, mark.citation);
      }
    }

    for (const policyKey of policyKeys) {
      // The prep plan and some preflight checks read the policy's own authority.
      // When the policy has none, they fall back to the constraint's, so cite that.
      const policy = cited[policyKey] as { authority?: string };
      const current = policy.authority ?? pack.constraints.find((entry) => entry.id === POLICY_KEYS[policyKey])?.authority;
      policy.authority = current === undefined ? mark.citation : appendCitation(current, mark.citation);
    }
  }

  return { ...(cited as unknown as JurisdictionPack), firmSettings: marks.map((mark) => ({ ...mark })) };
}

/**
 * Togavsu: an effective pack with the firm-setting citations citeFirmSettings
 * added to its constraint and policy authorities taken out again (a policy
 * authority that was only a citation goes), and no marks. A plain pack comes
 * back unchanged.
 */
function withoutFirmCitations(pack: JurisdictionPack): JurisdictionPack {
  const marks = (pack as { firmSettings?: readonly { citation?: unknown }[] }).firmSettings ?? [];
  const citations = [...new Set(marks.map((mark) => mark.citation).filter((citation): citation is string => typeof citation === "string"))];
  if (citations.length === 0) {
    return pack;
  }
  const plain = cloneJson(pack) as unknown as Record<string, unknown>;
  delete plain.firmSettings;
  const strip = (authority: string) => citations.reduce((text, citation) => text.split(`; ${citation}`).join(""), authority);
  for (const constraint of (plain.constraints as { authority: string }[] | undefined) ?? []) {
    constraint.authority = strip(constraint.authority);
  }
  for (const policyKey of Object.keys(POLICY_KEYS)) {
    const policy = plain[policyKey] as { authority?: string } | undefined;
    if (policy && typeof policy.authority === "string") {
      if (citations.includes(policy.authority)) {
        delete policy.authority;
      } else {
        policy.authority = strip(policy.authority);
      }
    }
  }
  return plain as unknown as JurisdictionPack;
}

/** The id of the constraint a "/constraints/-" value adds, or null for any other value. */
function appendedConstraintId(tokens: readonly string[], value: unknown): string | null {
  if (tokens.length !== 2 || tokens[0] !== "constraints" || tokens[1] !== "-") {
    return null;
  }

  const id = typeof value === "object" && value !== null ? (value as { id?: unknown }).id : undefined;
  return typeof id === "string" && id.length > 0 ? id : null;
}

/** True for a pointer that sets a constraint's authority: the list, one constraint, or its authority. */
function touchesConstraintAuthority(tokens: readonly string[]): boolean {
  return tokens[0] === "constraints"
    && tokens[1] !== "-"
    && (tokens.length <= 2 || (tokens.length === 3 && tokens[2] === "authority"));
}

/** Policy fields (pdfa, activeContent, ...) whose constraint id is among ids. */
function policyFieldsFor(ids: Iterable<string>): PolicyKey[] {
  const wanted = new Set(ids);
  return (Object.keys(POLICY_KEYS) as PolicyKey[]).filter((field) => wanted.has(POLICY_KEYS[field]));
}

/**
 * A policy (activeContent, encryption, ...) and the constraint that backs it
 * (active-content, encryption, ...) each carry the rule's authority; preflight
 * and the prep plan read the policy's. When a firm value sets one of the two
 * and not the other, the other follows, so the firm's authority is the one
 * every check and step reports. When both are set, each keeps its own.
 */
function syncPolicyAuthorities(working: Record<string, unknown>, overrides: readonly FirmOverride[]): void {
  const constraints = Array.isArray(working.constraints) ? working.constraints as Record<string, unknown>[] : [];
  const constraintSet = new Set<string>();
  const policySet = new Set<PolicyKey>();

  for (const override of overrides) {
    const tokens = safeTokens(override.pointer);
    const head = tokens[0];

    if (head !== undefined && head in POLICY_KEYS && (tokens.length === 1 || (tokens.length === 2 && tokens[1] === "authority"))) {
      policySet.add(head as PolicyKey);
    } else if (touchesConstraintAuthority(tokens)) {
      if (tokens.length === 1) {
        for (const entry of constraints) {
          if (typeof entry?.id === "string") constraintSet.add(entry.id);
        }
      } else {
        const position = arrayIndex(constraints, tokens[1]!, true);
        const id = position === null ? undefined : constraints[position]?.id;
        if (typeof id === "string") constraintSet.add(id);
      }
    }
  }

  for (const field of Object.keys(POLICY_KEYS) as PolicyKey[]) {
    const constraintId = POLICY_KEYS[field];
    const policy = working[field];
    const constraint = constraints.find((entry) => entry?.id === constraintId);

    if (typeof policy !== "object" || policy === null || Array.isArray(policy) || !constraint) {
      continue;
    }

    const policyAuthority = (policy as { authority?: unknown }).authority;

    if (constraintSet.has(constraintId) && !policySet.has(field) && typeof constraint.authority === "string") {
      (policy as { authority?: unknown }).authority = constraint.authority;
    } else if (policySet.has(field) && !constraintSet.has(constraintId) && typeof policyAuthority === "string") {
      constraint.authority = policyAuthority;
    }
  }
}

function appendCitation(authority: string, citation: string): string {
  return authority.includes(citation) ? authority : `${authority}; ${citation}`;
}

/**
 * Togavsu: the pointer's tokens with a constraint named by its index in `pack`
 * named by its id instead, so both spellings of one firm value compare equal.
 */
function canonicalTokens(pack: unknown, tokens: readonly string[]): string[] {
  const out = [...tokens];
  if (out[0] === "constraints" && out.length >= 2 && /^(0|[1-9]\d*)$/u.test(out[1]!)) {
    const constraints = (pack as { constraints?: unknown } | null)?.constraints;
    const id = Array.isArray(constraints) ? (constraints[Number(out[1])] as { id?: unknown } | undefined)?.id : undefined;
    if (typeof id === "string") {
      out[1] = id;
    }
  }
  return out;
}

function resolveConstraint(constraints: readonly ConstraintEntry[], token: string): ConstraintEntry | undefined {
  if (/^(0|[1-9]\d*)$/u.test(token)) {
    return constraints[Number(token)];
  }

  return constraints.find((entry) => entry.id === token);
}

function readAt(root: unknown, tokens: readonly string[]): { found: boolean; value?: unknown } {
  let current: unknown = root;

  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]!;

    if (Array.isArray(current)) {
      const position = arrayIndex(current, token, index === 1 && tokens[0] === "constraints");
      if (position === null || position >= current.length) return { found: false };
      current = current[position];
    } else if (typeof current === "object" && current !== null) {
      if (!Object.prototype.hasOwnProperty.call(current, token)) return { found: false };
      current = (current as Record<string, unknown>)[token];
    } else {
      return { found: false };
    }
  }

  return { found: true, value: current };
}

function writeAt(root: Record<string, unknown>, tokens: readonly string[], value: unknown): void {
  let current: unknown = root;

  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index]!;
    const last = index === tokens.length - 1;
    const where = formatJsonPointer(tokens.slice(0, index + 1));

    if (Array.isArray(current)) {
      if (token === "-") {
        if (!last) throw new Error(`${where}: "-" can only end a pointer`);
        current.push(value);
        return;
      }

      const position = arrayIndex(current, token, index === 1 && tokens[0] === "constraints");
      if (position === null) {
        throw new Error(`${where}: "${token}" is not an index or constraint id in this list`);
      }

      if (position >= current.length) {
        throw new Error(`${where}: index ${position} is past the end of the list (use "-" to add an item)`);
      }

      if (last) {
        current[position] = value;
        return;
      }

      current = current[position];
    } else if (typeof current === "object" && current !== null) {
      if (isUnsafeKey(token)) {
        throw new Error(`${where}: "${token}" is not a pack field`);
      }

      if (last) {
        (current as Record<string, unknown>)[token] = value;
        return;
      }

      if (!Object.prototype.hasOwnProperty.call(current, token)) {
        throw new Error(`${where} does not exist in this pack`);
      }

      current = (current as Record<string, unknown>)[token];
    } else {
      throw new Error(`${where}: the value above it is not an object or list`);
    }
  }
}

function arrayIndex(list: readonly unknown[], token: string, allowConstraintId: boolean): number | null {
  if (/^(0|[1-9]\d*)$/u.test(token)) {
    return Number(token);
  }

  if (allowConstraintId) {
    const position = list.findIndex((entry) => (entry as { id?: unknown } | null)?.id === token);
    return position === -1 ? null : position;
  }

  return null;
}

function isUnsafeKey(key: string): boolean {
  return key === "__proto__" || key === "prototype" || key === "constructor";
}

function isJsonValue(value: unknown): boolean {
  if (value === null || typeof value === "string" || typeof value === "boolean") return true;
  if (typeof value === "number") return Number.isFinite(value);
  if (Array.isArray(value)) return value.every(isJsonValue);
  if (typeof value === "object") {
    const proto = Object.getPrototypeOf(value);
    if (proto !== Object.prototype && proto !== null) return false;
    return Object.entries(value as Record<string, unknown>).every(([key, entry]) => !isUnsafeKey(key) && isJsonValue(entry));
  }
  return false;
}

function cloneJson<T>(value: T): T {
  return value === undefined ? value : (JSON.parse(JSON.stringify(value)) as T);
}

function safeTokens(pointer: string): string[] {
  try {
    return parseJsonPointer(pointer);
  } catch {
    return [];
  }
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
