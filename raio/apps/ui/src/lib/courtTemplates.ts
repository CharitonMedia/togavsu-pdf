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

  return offeredInCaptionForm(parseCourtTemplates(await transport.listTemplates()));
}

/**
 * The courts and document types the Case Caption form can fill: a document
 * type whose header needs more than the form collects (TemplateFieldShape
 * needs) is left out, and a court with none left is dropped.
 */
export function offeredInCaptionForm(courts: readonly CourtTemplateCourt[]): CourtTemplateCourt[] {
  return courts.flatMap((court) => {
    const doctypes = court.doctypes.filter((doctype) => !(templateFieldShape(court.court, doctype)?.needs?.length));
    return doctypes.length > 0 ? [{ ...court, doctypes }] : [];
  });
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

/** How a formbook template's YAML header lays out the parties (from its usage/INPUT-*.md). */
export type TemplateCaptionShape =
  /** caption: [{names: [..], designation}] */
  | "list"
  /** caption: {parties: [{names: [..], designation}]} */
  | "parties"
  /** caption: {parties: [{names: "..", designation}]} */
  | "parties-name"
  /** caption: {between: "v.", parties: [{names: [..], designation}]} */
  | "parties-between"
  /** caption: {debtor: ["In re:", .., "Debtor."], parties: [{names: [..], designation}]} */
  | "debtor-parties"
  /** caption: ["name,", "Designation,", "", "v.", "name,", "Designation."] */
  | "lines-v"
  /** caption: ["NAME, DESIGNATION", ..] */
  | "lines"
  /** parties: ["NAME, DESIGNATION", "v.", ..] (no caption key) */
  | "top-parties"
  /** debtor: "..", plaintiffs: [..], defendants: [..] (no caption key) */
  | "bankruptcy";

/** How a formbook template's YAML header lays out the signature block. */
export type TemplateSignatureShape =
  /** signature: {signer, lines: [..]} */
  | "signer-lines"
  /** signature: [{signer, lines: [..]}] */
  | "list-signer-lines"
  /** signature: [[..]] */
  | "blocks-list"
  /** signature: {signer, blocks: [[..]]} */
  | "signer-blocks"
  /** signature: {by, lines: [..]} */
  | "by-lines"
  /** signature: {signers: [{name, lines: [..]}]} */
  | "signers"
  /** signature: {lines: [..]} */
  | "lines";

/** The header layout of one court template (court path plus document type). */
export type TemplateFieldShape = {
  caption: TemplateCaptionShape;
  signature: TemplateSignatureShape;
  /** court_line: "..", court_lines: [..], or court: [..]; absent when the template sets the court itself. */
  court?: "court_line" | "court_lines" | "court";
  title: "title" | "brief_title";
  /** case_number: "..", case_numbers: [..], numbers: [..], or case_number_line: "No. .."; absent when the template has none. */
  caseNumber?: "case_number" | "case_numbers" | "numbers" | "case_number_line";
  extras?: readonly ("division" | "judge")[];
  /**
   * Caption form fields the template can't render without (its layout reads
   * the header field they fill with no default). The Case Caption tool asks
   * for them before it renders the template.
   */
  requires?: readonly ("caseNumber" | "signatureBlockLines")[];
  /** court_line or the title read as a list of lines rather than one line. */
  lists?: readonly ("court_line" | "title" | "brief_title")[];
  /**
   * Header keys the template requires that the Case Caption form doesn't
   * collect (formbook's xdoc and the Typst templates' need() stop on a missing
   * one). The Case Caption
   * tool doesn't offer these templates; agents can still render them with the
   * fields they give.
   */
  needs?: readonly string[];
};

/**
 * Header layouts of the formbook templates bundled with the module, read from
 * each template's usage/INPUT-*.md. formbook's templates don't share one
 * schema: the parties and the signature are laid out differently from court
 * to court and from one document type to another.
 */
export const COURT_TEMPLATE_SHAPES: Readonly<Record<string, TemplateFieldShape>> = {
  "eighth-circuit/bankruptcy-appellate-panel/answering-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "email", "interested_parties", "phone", "proceeding", "related_cases", "typeface", "word_processor"] },
  "eighth-circuit/bankruptcy-appellate-panel/opening-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "email", "interested_parties", "phone", "proceeding", "related_cases", "typeface", "word_processor"] },
  "eighth-circuit/bankruptcy-appellate-panel/reply-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "email", "interested_parties", "phone", "proceeding", "related_cases", "typeface", "word_processor"] },
  "eighth-circuit/court-of-appeals/answering-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "date", "phone", "proceeding", "summary", "virus_check"] },
  "eighth-circuit/court-of-appeals/opening-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "phone", "proceeding", "typeface", "word_processor"] },
  "eighth-circuit/court-of-appeals/reply-brief": { caption: "list", signature: "signer-lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/federal/bankruptcy-eastern-district/adversary-complaint": { caption: "debtor-parties", signature: "by-lines", title: "title", caseNumber: "case_number", extras: ["judge"], needs: ["signature.attorneys", "signature.date", "signature.firm"] },
  "eighth-circuit/missouri/federal/bankruptcy-eastern-district/motion-brief": { caption: "debtor-parties", signature: "by-lines", title: "title", caseNumber: "case_number", extras: ["judge"], needs: ["certificate", "certificate.date", "certificate.paragraphs", "certificate.signature", "signature.attorneys", "signature.date", "signature.firm"] },
  "eighth-circuit/missouri/federal/bankruptcy-western-district/adversary-complaint": { caption: "bankruptcy", signature: "signer-lines", court: "court", title: "title", caseNumber: "case_number", extras: ["judge"], needs: ["certificate", "chapter", "consent"] },
  "eighth-circuit/missouri/federal/bankruptcy-western-district/motion-brief": { caption: "bankruptcy", signature: "signer-lines", court: "court", title: "title", caseNumber: "case_number", extras: ["division", "judge"], needs: ["certificate", "chapter"] },
  "eighth-circuit/missouri/federal/eastern-district/complaint": { caption: "parties-name", signature: "list-signer-lines", title: "title", caseNumber: "case_number", extras: ["division"], needs: ["signature.firm"] },
  "eighth-circuit/missouri/federal/eastern-district/motion-brief": { caption: "parties-name", signature: "list-signer-lines", title: "title", caseNumber: "case_number", extras: ["division"], needs: ["legends", "signature.firm"] },
  "eighth-circuit/missouri/federal/western-district/complaint": { caption: "parties", signature: "signer-blocks", title: "title", caseNumber: "case_number", needs: ["signature.date"] },
  "eighth-circuit/missouri/federal/western-district/motion-brief": { caption: "parties-between", signature: "signer-lines", title: "title", caseNumber: "case_number", extras: ["division"], requires: ["caseNumber", "signatureBlockLines"] },
  "eighth-circuit/missouri/state/court-of-appeals-eastern-district/amicus-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals-eastern-district/answering-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals-eastern-district/opening-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals-eastern-district/reply-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals-southern-district/answering-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/court-of-appeals-southern-district/opening-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/court-of-appeals-southern-district/reply-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/court-of-appeals-western-district/amicus-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "counsel_role", "proceeding", "signature.intro"] },
  "eighth-circuit/missouri/state/court-of-appeals-western-district/answering-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", needs: ["proceeding", "signature.intro"] },
  "eighth-circuit/missouri/state/court-of-appeals-western-district/opening-brief": { caption: "top-parties", signature: "signers", court: "court_lines", title: "brief_title", caseNumber: "case_numbers", lists: ["brief_title"], needs: ["appeal_from", "counsel", "signature.intro"] },
  "eighth-circuit/missouri/state/court-of-appeals-western-district/petition-for-writ": { caption: "lines-v", signature: "lines", court: "court_line", title: "brief_title", caseNumber: "case_number_line", needs: ["district_line", "signature.firm"] },
  "eighth-circuit/missouri/state/court-of-appeals-western-district/reply-brief": { caption: "lines", signature: "signers", court: "court_lines", title: "brief_title", caseNumber: "numbers", needs: ["appeal_from", "brief_title_lines", "counsel", "signature.intro", "submitted"] },
  "eighth-circuit/missouri/state/court-of-appeals/amicus-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals/answering-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals/opening-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding"] },
  "eighth-circuit/missouri/state/court-of-appeals/petition-for-writ": { caption: "list", signature: "blocks-list", court: "court_line", title: "title", lists: ["court_line"], requires: ["signatureBlockLines"] },
  "eighth-circuit/missouri/state/court-of-appeals/reply-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/supreme-court/amicus-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding", "submitted_by"] },
  "eighth-circuit/missouri/state/supreme-court/answering-brief": { caption: "list", signature: "signer-lines", court: "court_lines", title: "brief_title", caseNumber: "case_number", needs: ["counsel", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/supreme-court/brief-on-the-merits": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel_left", "counsel_right", "court_name", "proceeding", "signature.firm"] },
  "eighth-circuit/missouri/state/supreme-court/motion-brief": { caption: "list", signature: "blocks-list", court: "court_line", title: "title", caseNumber: "case_number", requires: ["caseNumber", "signatureBlockLines"] },
  "eighth-circuit/missouri/state/supreme-court/petition-for-writ": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", needs: ["counsel"] },
  "eighth-circuit/missouri/state/supreme-court/reply-brief": { caption: "list", signature: "signer-lines", court: "court_line", title: "brief_title", caseNumber: "case_number", extras: ["judge"], needs: ["counsel", "proceeding", "signature.firm"] },
};

const FALLBACK_SHAPE: TemplateFieldShape = {
  caption: "list",
  signature: "signer-lines",
  court: "court_line",
  title: "title",
  caseNumber: "case_number",
  extras: ["division", "judge"],
};

/** The header layout for a court and document type, if the module knows it. */
export function templateFieldShape(court: string, doctype: string): TemplateFieldShape | undefined {
  return COURT_TEMPLATE_SHAPES[`${court}/${doctype}`];
}

type CaptionParty = PdfCaptionData["parties"][number];

const DEBTOR_ROLE = /^\s*debtors?\b/iu;
const PLAINTIFF_ROLE = /plaintiff|movant|petitioner|appellant|relator/iu;

function partyNames(party: CaptionParty): string[] {
  return party.etAl ? [...party.names, "et al.,"] : [...party.names];
}

function partyLine(party: CaptionParty): string {
  const names = party.names.join(", ");
  return `${party.etAl ? `${names}, et al.` : names}, ${party.role.toUpperCase()}`;
}

function designation(party: CaptionParty, index: number, count: number): string {
  return `${party.role}${index === count - 1 ? "." : ","}`;
}

function captionFields(shape: TemplateCaptionShape, all: readonly CaptionParty[]): Record<string, unknown> {
  const parties = all.filter((party) => party.names.length > 0);
  const nested = (list: readonly CaptionParty[]) => list.map((party, index) => ({
    names: partyNames(party),
    designation: designation(party, index, list.length),
  }));

  switch (shape) {
    case "list":
      return { caption: nested(parties) };
    case "parties":
      return { caption: { parties: nested(parties) } };
    case "parties-name":
      return {
        caption: {
          parties: parties.map((party, index) => ({
            names: `${party.names.join(", ")}${party.etAl ? ", et al.," : ","}`,
            designation: designation(party, index, parties.length),
          })),
        },
      };
    case "parties-between":
      return { caption: { between: "v.", parties: nested(parties) } };
    case "debtor-parties": {
      // A bankruptcy caption names the debtor above the parties: the party whose
      // role is Debtor on the caption form.
      const debtor = parties.find((party) => DEBTOR_ROLE.test(party.role));
      const rest = parties.filter((party) => party !== debtor);
      return {
        caption: {
          ...(debtor ? { debtor: ["In re:", ...debtor.names.map((name) => `${name},`), `${debtor.role}.`] } : {}),
          parties: nested(rest),
        },
      };
    }
    case "lines-v":
      return {
        caption: parties.flatMap((party, index) => [
          ...(index > 0 ? ["", "v."] : []),
          ...partyNames(party),
          designation(party, index, parties.length),
        ]),
      };
    case "lines":
      return { caption: parties.map(partyLine) };
    case "top-parties":
      return { parties: parties.flatMap((party, index) => [...(index > 0 ? ["v."] : []), partyLine(party)]) };
    case "bankruptcy": {
      const debtor = parties.find((party) => DEBTOR_ROLE.test(party.role));
      const rest = parties.filter((party) => party !== debtor);
      return {
        ...(debtor ? { debtor: debtor.names.join(", ") } : {}),
        plaintiffs: rest.filter((party) => PLAINTIFF_ROLE.test(party.role)).flatMap(partyNames),
        defendants: rest.filter((party) => !PLAINTIFF_ROLE.test(party.role)).flatMap(partyNames),
      };
    }
  }
}

function signatureField(shape: TemplateSignatureShape, lines: readonly string[]): unknown {
  const [first = "", ...rest] = lines;

  switch (shape) {
    case "signer-lines":
      return { signer: first, lines: rest };
    case "list-signer-lines":
      return [{ signer: first, lines: rest }];
    case "blocks-list":
      return [[...lines]];
    case "signer-blocks":
      return { signer: first, blocks: [rest] };
    case "by-lines":
      return { by: first, lines: rest };
    case "signers":
      return { signers: [{ name: first.replace(/^\/s\/\s*/u, ""), lines: [...lines] }] };
    case "lines":
      return { lines: [...lines] };
  }
}

const REQUIRED_FIELD_MESSAGES = {
  caseNumber: "This court template needs a case number.",
  signatureBlockLines: "This court template needs a signature block.",
} as const;

/**
 * What the caption form still needs before this court template can render
 * (TemplateFieldShape requires), or null when it has what the template reads.
 */
export function templateFormMessage(caption: PdfCaptionData, template: { court: string; doctype: string }): string | null {
  const required = templateFieldShape(template.court, template.doctype)?.requires ?? [];
  const missing = required.find((field) => field === "caseNumber"
    ? !caption.caseNumber?.trim()
    : !(caption.signatureBlockLines ?? []).some((line) => line.trim().length > 0));
  return missing ? REQUIRED_FIELD_MESSAGES[missing] : null;
}

/**
 * Fill a formbook template's YAML header from the Case Caption form, laid out
 * the way that court and document type read it (COURT_TEMPLATE_SHAPES). The
 * signature block's first line is the signer and the rest are the lines under
 * it. For a template the module doesn't know, the common layout is used and
 * the court's field list, when the host gives one, limits what is sent.
 */
export function captionToTemplateFields(
  caption: PdfCaptionData,
  template: { court: string; doctype: string },
  allowedFields: readonly string[] = [],
): Record<string, unknown> {
  const known = templateFieldShape(template.court, template.doctype);
  const shape = known ?? FALLBACK_SHAPE;
  const courtLines = [caption.courtName, caption.county].filter((line): line is string => Boolean(line));
  const signatureLines = (caption.signatureBlockLines ?? []).filter((line) => line.trim().length > 0);
  const extras = new Set(shape.extras ?? []);
  const lists = new Set<string>(shape.lists ?? []);
  const fields: Record<string, unknown> = {
    ...(shape.court === "court_line" ? { court_line: lists.has("court_line") ? courtLines : courtLines.join(", ") } : {}),
    ...(shape.court === "court_lines" || shape.court === "court" ? { [shape.court]: courtLines } : {}),
    ...captionFields(shape.caption, caption.parties),
    [shape.title]: lists.has(shape.title) ? [caption.documentTitle] : caption.documentTitle,
    ...(caption.caseNumber && shape.caseNumber === "case_number" ? { case_number: caption.caseNumber } : {}),
    ...(caption.caseNumber && (shape.caseNumber === "case_numbers" || shape.caseNumber === "numbers")
      ? { [shape.caseNumber]: [caption.caseNumber] }
      : {}),
    ...(caption.caseNumber && shape.caseNumber === "case_number_line" ? { case_number_line: `No. ${caption.caseNumber}` } : {}),
    ...(caption.division && extras.has("division") ? { division: caption.division } : {}),
    ...(caption.judge && extras.has("judge") ? { judge: caption.judge } : {}),
    ...(signatureLines.length > 0 ? { signature: signatureField(shape.signature, signatureLines) } : {}),
  };

  if (known || allowedFields.length === 0) {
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
