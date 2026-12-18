// Togavsu: tests for formbook court template wiring in the UI.
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  captionToTemplateFields,
  createHttpCourtTemplateTransport,
  doctypeLabel,
  hostOffersCourtTemplates,
  listCourtTemplates,
  parseCourtTemplates,
  renderCourtTemplate,
  setCourtTemplateTransport,
} from "./courtTemplates";

const MO_SUPREME = "eighth-circuit/missouri/state/supreme-court";

describe("court templates", () => {
  afterEach(() => setCourtTemplateTransport(null));

  it("offers nothing without a host transport (desktop build)", async () => {
    expect(hostOffersCourtTemplates()).toBe(false);
    await expect(listCourtTemplates()).resolves.toEqual([]);
    await expect(renderCourtTemplate({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: {} }))
      .rejects.toThrow(/not available/u);
  });

  it("parses the host's court list, skipping entries that don't fit", () => {
    expect(parseCourtTemplates([
      { court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief", "reply-brief"], fields: ["case_number", { name: "title" }] },
      { court: "../etc", name: "Bad", doctypes: ["x"] },
      { court: "eighth-circuit/court-of-appeals", doctypes: [] },
      "nonsense",
    ])).toEqual([
      { court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief", "reply-brief"], fields: ["case_number", "title"] },
    ]);
    expect(parseCourtTemplates({ templates: [] })).toEqual([]);
    expect(parseCourtTemplates(null)).toEqual([]);
  });

  it("labels document types", () => {
    expect(doctypeLabel("opening-brief")).toBe("Opening brief");
    expect(doctypeLabel("petition-for-writ")).toBe("Petition for writ");
  });

  it("fills formbook caption fields from the caption form", () => {
    const fields = captionToTemplateFields({
      courtName: "IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY",
      county: "MISSOURI",
      parties: [
        { role: "Plaintiff", names: ["AVERY SAMPLE"] },
        { role: "Defendant", names: ["RILEY PLACEHOLDER"], etAl: true },
      ],
      caseNumber: "2026-0001",
      documentTitle: "Motion to Compel",
      signatureBlockLines: ["/s/ Jordan Testwell", "Example Law LLC"],
    });

    expect(fields).toEqual({
      court_line: "IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY, MISSOURI",
      caption: [
        { names: ["AVERY SAMPLE"], designation: "Plaintiff," },
        { names: ["RILEY PLACEHOLDER", "et al.,"], designation: "Defendant." },
      ],
      title: "Motion to Compel",
      case_number: "2026-0001",
      county: "MISSOURI",
      signature: [["/s/ Jordan Testwell", "Example Law LLC"]],
    });

    expect(Object.keys(captionToTemplateFields({
      courtName: "Court",
      parties: [{ role: "Plaintiff", names: ["AVERY SAMPLE"] }],
      documentTitle: "Title",
    }, ["title", "case_number"]))).toEqual(["title"]);
  });

  it("renders through the module API and returns the rendered bytes", async () => {
    const calls: Array<{ path: string; init?: { method?: string; body?: string } }> = [];
    const request = vi.fn(async (path: string, init?: { method?: string; body?: string }) => {
      calls.push({ path, ...(init ? { init } : {}) });
      if (path === "templates") {
        return Response.json([{ court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief"], fields: [] }]);
      }
      if (path === "templates/render") {
        return Response.json({ id: "0193f0a0-0000-7000-8000-000000000001", name: "2026-0001 Caption.pdf" });
      }
      if (path === "documents/0193f0a0-0000-7000-8000-000000000001/content") {
        return new Response(new Uint8Array([37, 80, 68, 70]));
      }
      return new Response("", { status: 404 });
    });

    setCourtTemplateTransport(createHttpCourtTemplateTransport(request));
    expect(hostOffersCourtTemplates()).toBe(true);
    await expect(listCourtTemplates()).resolves.toHaveLength(1);

    const result = await renderCourtTemplate({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: { title: "Motion" } });
    expect(result).toEqual({
      documentId: "0193f0a0-0000-7000-8000-000000000001",
      name: "2026-0001 Caption.pdf",
      bytes: new Uint8Array([37, 80, 68, 70]),
    });
    expect(calls[1]).toEqual({
      path: "templates/render",
      init: expect.objectContaining({ method: "POST", body: JSON.stringify({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: { title: "Motion" } }) }),
    });
  });

  it("passes Typst's error message through in plain words", async () => {
    setCourtTemplateTransport(createHttpCourtTemplateTransport(async () =>
      Response.json({ error: { code: "OP_FAILED", message: "error: unknown variable: case_number" } }, { status: 422 })));

    await expect(renderCourtTemplate({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: {} }))
      .rejects.toThrow("error: unknown variable: case_number");
  });
});
