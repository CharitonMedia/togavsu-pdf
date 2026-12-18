// Togavsu: formbook court templates for the Case Caption tool (Togavsu PDF module).
//
// Court templates come from formbook (David Awad, https://github.com/davidawad/formbook,
// GPL-3.0) and are rendered by the module's server with Typst. The desktop build
// has no template host, so the Court template choice stays hidden there. A host
// offers templates by installing a transport at startup; createHttpCourtTemplateTransport
// builds one over the module API (GET templates, POST templates/render, then the
// rendered document's content) from the host's own request function.

import type { PdfCaptionData } from "@raiopdf/engine-api";

export const FORMBOOK_URL = "https://github.com/davidawad/formbook";
export const FORMBOOK_CREDIT = "Court templates from formbook by David Awad, GPL-3.0.";
export const FORMBOOK_NOT_REVIEWED_NOTICE =
  "formbook marks every court as machine-checked, not reviewed by a lawyer. Check the output against the court's current rules before you file.";

export type CourtTemplatePart = "caption" | "cover";

export type CourtTemplateCourt = {
  /** Path under formbook/courts, for example "eighth-circuit/missouri/state/supreme-court". */
  court: string;
  name: string;
  doctypes: readonly string[];
  /** Template field names the court's templates read from their YAML header. */
  fields: readonly string[];
};

export type CourtTemplateRenderRequest = {
  court: string;
  doctype: string;
  part: CourtTemplatePart;
  fields: Record<string, unknown>;
  matter_id?: string;
};

export type CourtTemplateRenderResult = {
  /** The module's unsaved document id for the rendered PDF, when the host made one. */
  documentId?: string;
  name: string;
  bytes: Uint8Array;
};

export type CourtTemplateTransport = {
  listTemplates: () => Promise<unknown>;
  renderTemplate: (request: CourtTemplateRenderRequest) => Promise<CourtTemplateRenderResult>;
};

export class CourtTemplateError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "CourtTemplateError";
  }
}

let transport: CourtTemplateTransport | null = null;

/** A host calls this at startup to offer court templates. Pass null to remove them. */
export function setCourtTemplateTransport(next: CourtTemplateTransport | null): void {
  transport = next;
}

/** True when the host offers court templates (never on the desktop build). */
export function hostOffersCourtTemplates(): boolean {
  return transport !== null;
}

/** The courts and document types the host offers, validated. Empty when none. */
export async function listCourtTemplates(): Promise<CourtTemplateCourt[]> {
  if (!transport) {
    return [];
  }

  return parseCourtTemplates(await transport.listTemplates());
}

/** Render a caption or cover page through the host. Errors carry Typst's message in plain words. */
export async function renderCourtTemplate(request: CourtTemplateRenderRequest): Promise<CourtTemplateRenderResult> {
  if (!transport) {
    throw new CourtTemplateError("Court templates are not available here.");
  }

  return transport.renderTemplate(request);
}

/** Parse the host's GET templates answer. Entries that don't fit are skipped. */
export function parseCourtTemplates(raw: unknown): CourtTemplateCourt[] {
  const list = Array.isArray(raw) ? raw : (raw as { templates?: unknown } | null)?.templates;

  if (!Array.isArray(list)) {
    return [];
  }

  return list.flatMap((entry): CourtTemplateCourt[] => {
    if (typeof entry !== "object" || entry === null) {
      return [];
    }

    const record = entry as Record<string, unknown>;
    const court = typeof record.court === "string" ? record.court.trim() : "";
    const name = typeof record.name === "string" && record.name.trim() ? record.name.trim() : court;
    const doctypes = Array.isArray(record.doctypes)
      ? record.doctypes.filter((doctype): doctype is string => typeof doctype === "string" && doctype.trim().length > 0)
      : [];
    const fields = Array.isArray(record.fields)
      ? record.fields
        .map((field) => typeof field === "string" ? field : (field as { name?: unknown } | null)?.name)
        .filter((field): field is string => typeof field === "string" && field.length > 0)
      : [];

    if (!court || doctypes.length === 0 || court.includes("..")) {
      return [];
    }

    return [{ court, name, doctypes, fields }];
  }).sort((a, b) => a.name.localeCompare(b.name));
}

/** "opening-brief" -> "Opening brief" */
export function doctypeLabel(doctype: string): string {
  const words = doctype.replace(/[-_]+/gu, " ").trim();
  return words ? `${words[0]!.toUpperCase()}${words.slice(1)}` : doctype;
}

/**
 * Fill formbook's caption fields from the Case Caption form. formbook templates
 * read these from their YAML header (see a template's usage/INPUT-*.md):
 * case_number, court_line, caption (names and designation per party), title,
 * closing, signature. The court's own field list, when the host gives one,
 * limits what is sent.
 */
export function captionToTemplateFields(
  caption: PdfCaptionData,
  allowedFields: readonly string[] = [],
): Record<string, unknown> {
  const parties = caption.parties.filter((party) => party.names.length > 0);
  const courtLine = [caption.courtName, caption.county].filter(Boolean).join(", ");
  const fields: Record<string, unknown> = {
    court_line: courtLine,
    caption: parties.map((party, index) => ({
      names: party.etAl ? [...party.names, "et al.,"] : [...party.names],
      designation: `${party.role}${index === parties.length - 1 ? "." : ","}`,
    })),
    title: caption.documentTitle,
    ...(caption.caseNumber ? { case_number: caption.caseNumber } : {}),
    ...(caption.division ? { division: caption.division } : {}),
    ...(caption.judge ? { judge: caption.judge } : {}),
    ...(caption.county ? { county: caption.county } : {}),
    ...(caption.signatureBlockLines && caption.signatureBlockLines.length > 0
      ? { signature: [[...caption.signatureBlockLines]] }
      : {}),
  };

  if (allowedFields.length === 0) {
    return fields;
  }

  const allowed = new Set(allowedFields);
  return Object.fromEntries(Object.entries(fields).filter(([key]) => allowed.has(key)));
}

/**
 * A transport over the module API. request(path, init) is the host's own
 * fetch for paths under /m/pdf/api/ (it adds the context token).
 */
export function createHttpCourtTemplateTransport(
  request: (path: string, init?: { method?: string; body?: string; headers?: Record<string, string> }) => Promise<Response>,
): CourtTemplateTransport {
  return {
    async listTemplates() {
      const response = await request("templates");
      if (!response.ok) {
        throw new CourtTemplateError(await errorMessage(response, "Court templates could not be listed."));
      }
      return response.json();
    },
    async renderTemplate(input) {
      const response = await request("templates/render", {
        method: "POST",
        body: JSON.stringify(input),
        headers: { "Content-Type": "application/json" },
      });
      if (!response.ok) {
        throw new CourtTemplateError(await errorMessage(response, "The court template could not be rendered."));
      }

      const document = await response.json() as { id?: unknown; name?: unknown };
      if (typeof document.id !== "string" || document.id.length === 0) {
        throw new CourtTemplateError("The court template could not be rendered.");
      }

      const content = await request(`documents/${encodeURIComponent(document.id)}/content`);
      if (!content.ok) {
        throw new CourtTemplateError(await errorMessage(content, "The rendered page could not be read."));
      }

      return {
        documentId: document.id,
        name: typeof document.name === "string" && document.name ? document.name : "Court template.pdf",
        bytes: new Uint8Array(await content.arrayBuffer()),
      };
    },
  };
}

async function errorMessage(response: Response, fallback: string): Promise<string> {
  try {
    const body = await response.json() as { error?: { message?: unknown } };
    const message = body.error?.message;
    return typeof message === "string" && message.trim() ? message.trim() : fallback;
  } catch {
    return fallback;
  }
}
