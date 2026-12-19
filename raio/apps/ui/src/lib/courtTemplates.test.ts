// Togavsu: tests for formbook court template wiring in the UI.
import { afterEach, describe, expect, it, vi } from "vitest";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import {
  COURT_TEMPLATE_SHAPES,
  captionToTemplateFields,
  createHttpCourtTemplateTransport,
  doctypeLabel,
  hostOffersCourtTemplates,
  listCourtTemplates,
  offeredInCaptionForm,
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

  const form = {
    courtName: "IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY",
    county: "MISSOURI",
    parties: [
      { role: "Plaintiff", names: ["AVERY SAMPLE"] },
      { role: "Defendant", names: ["RILEY PLACEHOLDER"], etAl: true },
    ],
    caseNumber: "2026-0001",
    division: "WESTERN DIVISION",
    judge: "Hon. Jordan Testwell",
    documentTitle: "Motion to Compel",
    signatureBlockLines: ["/s/ Jordan Testwell", "Example Law LLC", ""],
  };

  it("fills a Supreme Court of Missouri motion brief the way its template reads it", () => {
    expect(captionToTemplateFields(form, { court: MO_SUPREME, doctype: "motion-brief" })).toEqual({
      court_line: "IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY, MISSOURI",
      caption: [
        { names: ["AVERY SAMPLE"], designation: "Plaintiff," },
        { names: ["RILEY PLACEHOLDER", "et al.,"], designation: "Defendant." },
      ],
      title: "Motion to Compel",
      case_number: "2026-0001",
      signature: [["/s/ Jordan Testwell", "Example Law LLC"]],
    });
  });

  it("fills a W.D. Mo. motion brief with caption.parties, caption.between and signature.signer", () => {
    expect(captionToTemplateFields(form, { court: "eighth-circuit/missouri/federal/western-district", doctype: "motion-brief" })).toEqual({
      caption: {
        between: "v.",
        parties: [
          { names: ["AVERY SAMPLE"], designation: "Plaintiff," },
          { names: ["RILEY PLACEHOLDER", "et al.,"], designation: "Defendant." },
        ],
      },
      title: "Motion to Compel",
      case_number: "2026-0001",
      division: "WESTERN DIVISION",
      signature: { signer: "/s/ Jordan Testwell", lines: ["Example Law LLC"] },
    });
  });

  it("fills the other layouts formbook's Missouri templates use", () => {
    expect(captionToTemplateFields(form, { court: "eighth-circuit/missouri/federal/eastern-district", doctype: "motion-brief" })).toMatchObject({
      caption: {
        parties: [
          { names: "AVERY SAMPLE,", designation: "Plaintiff," },
          { names: "RILEY PLACEHOLDER, et al.,", designation: "Defendant." },
        ],
      },
      signature: [{ signer: "/s/ Jordan Testwell", lines: ["Example Law LLC"] }],
    });

    const bankruptcy = {
      ...form,
      parties: [
        { role: "Debtor", names: ["AVERY SAMPLE"] },
        { role: "Plaintiff", names: ["EXAMPLE LAW LLC"] },
        { role: "Defendant", names: ["RILEY PLACEHOLDER"] },
      ],
    };
    expect(captionToTemplateFields(bankruptcy, { court: "eighth-circuit/missouri/federal/bankruptcy-eastern-district", doctype: "motion-brief" })).toMatchObject({
      caption: {
        debtor: ["In re:", "AVERY SAMPLE,", "Debtor."],
        parties: [
          { names: ["EXAMPLE LAW LLC"], designation: "Plaintiff," },
          { names: ["RILEY PLACEHOLDER"], designation: "Defendant." },
        ],
      },
      signature: { by: "/s/ Jordan Testwell", lines: ["Example Law LLC"] },
    });
    expect(captionToTemplateFields(bankruptcy, { court: "eighth-circuit/missouri/federal/bankruptcy-western-district", doctype: "motion-brief" })).toMatchObject({
      court: ["IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY", "MISSOURI"],
      debtor: "AVERY SAMPLE",
      plaintiffs: ["EXAMPLE LAW LLC"],
      defendants: ["RILEY PLACEHOLDER"],
    });

    const wd = "eighth-circuit/missouri/state/court-of-appeals-western-district";
    expect(captionToTemplateFields(form, { court: wd, doctype: "reply-brief" })).toEqual({
      court_lines: ["IN THE CIRCUIT COURT OF TESTCOUNTY COUNTY", "MISSOURI"],
      caption: ["AVERY SAMPLE, PLAINTIFF", "RILEY PLACEHOLDER, et al., DEFENDANT"],
      brief_title: "Motion to Compel",
      numbers: ["2026-0001"],
      signature: { signers: [{ name: "Jordan Testwell", lines: ["/s/ Jordan Testwell", "Example Law LLC"] }] },
    });
    expect(captionToTemplateFields(form, { court: wd, doctype: "opening-brief" })).toMatchObject({
      parties: ["AVERY SAMPLE, PLAINTIFF", "v.", "RILEY PLACEHOLDER, et al., DEFENDANT"],
      case_numbers: ["2026-0001"],
    });
    expect(captionToTemplateFields(form, { court: wd, doctype: "petition-for-writ" })).toMatchObject({
      caption: ["AVERY SAMPLE", "Plaintiff,", "", "v.", "RILEY PLACEHOLDER", "et al.,", "Defendant."],
      case_number_line: "No. 2026-0001",
      signature: { lines: ["/s/ Jordan Testwell", "Example Law LLC"] },
    });
  });

  it("uses the common layout, limited to the court's fields, for a template it doesn't know", () => {
    const fields = captionToTemplateFields(form, { court: "eighth-circuit/missouri/state/new-court", doctype: "new-brief" }, ["title", "caption", "signature"]);
    expect(fields).toEqual({
      caption: [
        { names: ["AVERY SAMPLE"], designation: "Plaintiff," },
        { names: ["RILEY PLACEHOLDER", "et al.,"], designation: "Defendant." },
      ],
      title: "Motion to Compel",
      signature: { signer: "/s/ Jordan Testwell", lines: ["Example Law LLC"] },
    });
  });

  it("offers only templates whose first page the caption form can fill", async () => {
    const wd = "eighth-circuit/missouri/state/court-of-appeals-western-district";
    const sd = "eighth-circuit/missouri/state/court-of-appeals-southern-district";
    const courts = [
      { court: wd, name: "Missouri Court of Appeals, Western District", doctypes: ["opening-brief", "petition-for-writ", "reply-brief"], fields: [] },
      { court: sd, name: "Missouri Court of Appeals, Southern District", doctypes: ["answering-brief", "opening-brief", "reply-brief"], fields: [] },
      { court: "eighth-circuit/missouri/state/new-court", name: "New court", doctypes: ["new-brief"], fields: [] },
    ];
    expect(offeredInCaptionForm(courts)).toEqual([
      { ...courts[0], doctypes: ["petition-for-writ"] },
      courts[2],
    ]);

    setCourtTemplateTransport({ listTemplates: async () => courts, renderTemplate: async () => { throw new Error("unused"); } });
    await expect(listCourtTemplates()).resolves.toEqual([
      { ...courts[0], doctypes: ["petition-for-writ"] },
      courts[2],
    ]);
  });

  it("names, for every bundled template, what its first page needs that the caption form doesn't collect", () => {
    const courtsRoot = fileURLToPath(new URL("../../../../../formbook/courts/", import.meta.url));
    let checked = 0;
    for (const [path, shape] of Object.entries(COURT_TEMPLATE_SHAPES)) {
      const layout = join(courtsRoot, path, "typst", "layout.yaml");
      if (!existsSync(layout)) {
        // A template written directly in Typst has no layout to read; it stays offered.
        expect(shape.needs, path).toBeUndefined();
        continue;
      }
      checked += 1;
      const court = path.slice(0, path.lastIndexOf("/"));
      const doctype = path.slice(path.lastIndexOf("/") + 1);
      const supplied = new Set(Object.keys(captionToTemplateFields(form, { court, doctype })));
      const missing = coverRequirements(readFileSync(layout, "utf8")).filter((key) => !supplied.has(key));
      expect({ path, needs: missing }).toEqual({ path, needs: [...(shape.needs ?? [])].sort() });
    }
    expect(checked).toBeGreaterThan(15);
  });

  it("knows the layout of every bundled formbook template, as its sample header lays it out", () => {
    const courtsRoot = fileURLToPath(new URL("../../../../../formbook/courts/", import.meta.url));
    const offered: string[] = [];
    const walk = (dir: string) => {
      for (const entry of readdirSync(dir, { withFileTypes: true })) {
        if (!entry.isDirectory()) continue;
        const child = join(dir, entry.name);
        if (existsSync(join(child, "typst", "main.typ")) && existsSync(join(dir, "court.json"))) {
          offered.push(relative(courtsRoot, child).split(sep).join("/"));
        }
        walk(child);
      }
    };
    walk(courtsRoot);

    expect(offered.length).toBeGreaterThan(30);
    expect(offered.sort()).toEqual(Object.keys(COURT_TEMPLATE_SHAPES).sort());

    for (const path of offered) {
      const usage = join(courtsRoot, path, "usage");
      const sample = readdirSync(usage).filter((name) => name.startsWith("INPUT-") && name.endsWith(".md")).sort()[0]!;
      const header = readFileSync(join(usage, sample), "utf8").replace(/\r\n/gu, "\n").split("\n---", 1)[0]!;
      const shape = COURT_TEMPLATE_SHAPES[path]!;
      expect({ path, ...headerShape(header) }).toEqual({
        path,
        caption: shape.caption,
        signature: shape.signature,
        court: shape.court,
        title: shape.title,
        caseNumber: shape.caseNumber,
        extras: [...(shape.extras ?? [])],
      });
    }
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

/**
 * Reads a sample's YAML header just far enough to name its layout: the
 * top-level keys, and the first lines of the caption and signature blocks.
 */
function headerShape(header: string) {
  const lines = header.split("\n").slice(1);
  const keys = new Set<string>();
  const blocks: Record<string, string[]> = {};
  let current: string | null = null;
  for (const line of lines) {
    const top = /^([A-Za-z_][\w]*):(.*)$/u.exec(line);
    if (top) {
      current = top[1]!;
      keys.add(current);
      blocks[current] = top[2]!.trim() ? [top[2]!.trim()] : [];
    } else if (current && line.trim() && !line.trimStart().startsWith("#")) {
      blocks[current]!.push(line);
    }
  }
  const block = (key: string) => (blocks[key] ?? []).join("\n");
  const caption = block("caption");
  const signature = block("signature");

  let captionShape: string;
  if (!keys.has("caption")) {
    captionShape = keys.has("plaintiffs") ? "bankruptcy" : "top-parties";
  } else if (/^\s{0,2}-\s+names:/u.test(caption)) {
    captionShape = "list";
  } else if (/^\s+debtor:/mu.test(caption)) {
    captionShape = "debtor-parties";
  } else if (/^\s+between:/mu.test(caption)) {
    captionShape = "parties-between";
  } else if (/^\s+parties:/mu.test(caption)) {
    captionShape = /names:\s*["']/u.test(caption) ? "parties-name" : "parties";
  } else {
    captionShape = /(^|[\s[,])["']v\.["']/mu.test(caption) ? "lines-v" : "lines";
  }

  let signatureShape: string;
  if (/^(\[\[|\s{0,2}-\s+(-\s|\[))/u.test(signature)) signatureShape = "blocks-list";
  else if (/^\s{0,2}-\s+(firm|signer):/u.test(signature)) signatureShape = "list-signer-lines";
  else if (/^\s+blocks:/mu.test(signature)) signatureShape = "signer-blocks";
  else if (/^\s+by:/mu.test(signature)) signatureShape = "by-lines";
  else if (/^\s+signers:/mu.test(signature)) signatureShape = "signers";
  else if (/^\s+signer:/mu.test(signature)) signatureShape = "signer-lines";
  else signatureShape = "lines";

  const first = (candidates: readonly string[]) => candidates.find((key) => keys.has(key));
  return {
    caption: captionShape,
    signature: signatureShape,
    court: first(["court_lines", "court_line", "court"]),
    title: first(["brief_title", "title"]),
    caseNumber: first(["case_number", "case_numbers", "numbers", "case_number_line"]),
    extras: ["division", "judge"].filter((key) => keys.has(key)),
  };
}

/**
 * The header keys a formbook layout's cover reads without a default: each
 * `{key}` and `each: key` outside an `each` block, unless its block is
 * `optional: true` or the placeholder has a `|default`. Keys inside an `each`
 * block belong to the list's items.
 */
function coverRequirements(layout: string): string[] {
  const lines = layout.replace(/\r\n/gu, "\n").split("\n");
  const start = lines.findIndex((line) => /^cover:/u.test(line));
  if (start === -1) return [];
  const required = new Set<string>();
  const scopes: number[] = [];
  for (const line of lines.slice(start + 1)) {
    if (/^[A-Za-z_]/u.test(line)) break;
    if (!line.trim() || line.trimStart().startsWith("#")) continue;
    const indent = line.length - line.trimStart().length;
    while (scopes.length > 0 && indent <= scopes[scopes.length - 1]!) scopes.pop();
    const optional = /optional:\s*true/u.test(line);
    const each = /each:\s*([A-Za-z_][\w.]*)/u.exec(line);
    const before = each ? line.slice(0, each.index) : line;
    if (scopes.length === 0 && !optional) {
      for (const text of before.matchAll(/"([^"]*)"/gu)) {
        for (const match of text[1]!.matchAll(/\{([^{}]+)\}/gu)) {
          const key = match[1]!.trim();
          if (key !== "." && !key.includes("|") && !key.startsWith("xd.")) required.add(key.split(".")[0]!);
        }
      }
      if (each) required.add(each[1]!.split(".")[0]!);
    }
    if (each) scopes.push(indent);
  }
  return [...required].sort();
}
