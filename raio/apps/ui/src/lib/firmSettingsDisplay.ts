// Togavsu: plain-language lines for firm settings on a pack (Togavsu PDF module).
import { firmSettingsOf, listPacks, parseJsonPointer, type FirmSettingMark, type JurisdictionPack } from "@raiopdf/rules";

const FIELD_LABELS: Record<string, string> = {
  name: "Pack name",
  scopeNote: "Scope note",
  guidanceNote: "Guidance note",
  pageSize: "Page size",
  orientation: "Orientation",
  clerkStampSpace: "Clerk stamp space",
  maxFileBytes: "File size cap",
  recommendedMaxFileBytes: "Split size",
  maxEnvelopeBytes: "Submission size cap",
  filenameMaxChars: "Filename length",
  filenameCharset: "Filename characters",
  userConfigurable: "Court profile settings",
  pdfa: "PDF/A",
  activeContent: "Active content",
  encryption: "Encryption",
  embeddedFiles: "Embedded files",
  metadataScrub: "Metadata scrub",
  ocr: "Searchable text",
  flattenForms: "Form fields",
  splitNaming: "Split part names",
};

const SUBFIELD_LABELS: Record<string, string> = {
  stance: "stance",
  prepDefault: "prep default",
  condition: "condition",
  authority: "authority",
  lastVerified: "last verified",
  note: "note",
  flavor: "flavor",
  label: "label",
  applicability: "applicability",
  check: "check",
};

export type FirmSettingLine = {
  pointer: string;
  label: string;
  value: string;
  bundledValue: string | null;
  citation: string;
};

/**
 * A firm pack: a copy of a pack that a firm admin made under its own id and
 * name, for a court no bundled pack covers. Its jurisdiction and portal are the
 * source pack's, so only its name tells it apart.
 */
export function isFirmPack(pack: JurisdictionPack): boolean {
  return !listPacks().some((bundled) => bundled.id === pack.id);
}

/** How the pack picker names a pack: RaioPDF's label, or a firm pack's own name. */
export function packOptionLabel(pack: JurisdictionPack): string {
  return isFirmPack(pack) ? `${pack.name} (firm pack)` : `${pack.jurisdiction} - ${pack.portal}`;
}

/** One display line per firm value on the pack, in the order the firm set them. */
export function firmSettingLines(pack: JurisdictionPack): FirmSettingLine[] {
  return firmSettingsOf(pack).map((mark) => ({
    pointer: mark.pointer,
    label: labelFor(pack, mark),
    value: formatValue(mark.pointer, mark.value),
    bundledValue: "bundledValue" in mark ? formatValue(mark.pointer, mark.bundledValue) : null,
    citation: mark.citation,
  }));
}

function labelFor(pack: JurisdictionPack, mark: FirmSettingMark): string {
  let tokens: string[];
  try {
    tokens = parseJsonPointer(mark.pointer);
  } catch {
    return mark.pointer;
  }

  const [head, second, third] = tokens;

  if (head === "constraints") {
    const constraint = second === undefined
      ? undefined
      : /^\d+$/u.test(second)
        ? pack.constraints[Number(second)]
        : pack.constraints.find((entry) => entry.id === second);
    const name = second === "-" ? "Added rule" : constraint?.label ?? `Rule ${second ?? ""}`.trim();
    return third ? `${name}: ${SUBFIELD_LABELS[third] ?? third}` : name;
  }

  const base = FIELD_LABELS[head ?? ""] ?? mark.pointer;
  return second ? `${base}: ${SUBFIELD_LABELS[second] ?? second}` : base;
}

function formatValue(pointer: string, value: unknown): string {
  if (typeof value === "number" && /Bytes$/u.test(pointer)) {
    return `${(value / 1_000_000).toLocaleString("en-US", { maximumFractionDigits: 2 })} MB`;
  }

  if (typeof value === "string") {
    return value;
  }

  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }

  if (value === null) {
    return "none";
  }

  return JSON.stringify(value);
}
