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

  it("offers only templates whose header the caption form can fill", async () => {
    const ca = "eighth-circuit/court-of-appeals";
    const coa = "eighth-circuit/missouri/state/court-of-appeals";
    const ed = "eighth-circuit/missouri/federal/eastern-district";
    const courts = [
      { court: ed, name: "Eastern District of Missouri", doctypes: ["complaint", "motion-brief"], fields: [] },
      { court: ca, name: "Eighth Circuit Court of Appeals", doctypes: ["answering-brief", "opening-brief", "reply-brief"], fields: [] },
      { court: coa, name: "Missouri Court of Appeals", doctypes: ["opening-brief", "petition-for-writ"], fields: [] },
      { court: "eighth-circuit/missouri/state/new-court", name: "New court", doctypes: ["new-brief"], fields: [] },
    ];
    const offered = [
      { ...courts[0], doctypes: ["complaint"] },
      { ...courts[2], doctypes: ["petition-for-writ"] },
      courts[3],
    ];
    expect(offeredInCaptionForm(courts)).toEqual(offered);

    setCourtTemplateTransport({ listTemplates: async () => courts, renderTemplate: async () => { throw new Error("unused"); } });
    await expect(listCourtTemplates()).resolves.toEqual(offered);
  });

  it("names, for every bundled template, the header fields it needs that the caption form doesn't collect", () => {
    const formbookRoot = fileURLToPath(new URL("../../../../../formbook/", import.meta.url));
    // A bankruptcy caption names the debtor: the party whose role on the form is Debtor.
    const withDebtor = { ...form, parties: [{ role: "Debtor", names: ["AVERY SAMPLE"] }, ...form.parties.slice(1)] };
    const found: Record<string, string[]> = {};
    const declared: Record<string, string[]> = {};
    for (const [path, shape] of Object.entries(COURT_TEMPLATE_SHAPES)) {
      const typst = join(formbookRoot, "courts", path, "typst");
      const court = path.slice(0, path.lastIndexOf("/"));
      const doctype = path.slice(path.lastIndexOf("/") + 1);
      const fields = captionToTemplateFields(withDebtor, { court, doctype });
      const missing = new Set(typstRequirements(typst, fields));
      if (existsSync(join(typst, "layout.yaml"))) {
        for (const key of layoutRequirements(formbookRoot, readFileSync(join(typst, "layout.yaml"), "utf8"), fields)) missing.add(key);
      }
      found[path] = [...missing].sort();
      declared[path] = [...(shape.needs ?? [])].sort();
    }
    expect(found).toEqual(declared);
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

/** The value at a dotted path in a header value, or undefined. */
function at(value: unknown, path: string): unknown {
  return path.split(".").reduce<unknown>((current, key) => (
    current !== null && typeof current === "object" && !Array.isArray(current)
      ? (current as Record<string, unknown>)[key]
      : undefined
  ), value);
}

/**
 * The header fields a formbook layout reads, without a default, that `fields`
 * doesn't hold: every `{path}` in the cover, front matter, closing and the
 * part after the body (from the layout, or its `base` where it sets none),
 * outside blocks marked `optional: true` and `{path|default}`. Inside an
 * `each: list` block a path is read from the list's first item over the outer
 * header, as xdoc reads it; a missing list stops the render, an empty one sets
 * nothing. Inside a `when: path` block paths are read only when that path is
 * there.
 */
function layoutRequirements(formbookRoot: string, layout: string, fields: Record<string, unknown>): string[] {
  const sectionsOf = (text: string) => {
    const lines = text.replace(/\r\n/gu, "\n").split("\n");
    const sections = new Map<string, string[]>();
    let current: string | null = null;
    for (const line of lines) {
      const top = /^([A-Za-z_]+):/u.exec(line);
      if (top) {
        current = ["cover", "front", "closing", "after_tail"].includes(top[1]!) ? top[1]! : null;
        if (current) sections.set(current, [line.slice(top[0].length)]);
        continue;
      }
      if (current) sections.get(current)!.push(line);
    }
    return sections;
  };
  const own = sectionsOf(layout);
  const base = /^base:\s*(\S+)/mu.exec(layout);
  const inherited = base ? sectionsOf(readFileSync(join(formbookRoot, base[1]!.replace(/^\//u, "")), "utf8")) : new Map<string, string[]>();
  const missing = new Set<string>();
  // A context is the values a path is read from, the innermost first; null: the blocks aren't set.
  type Context = unknown[] | null;
  const read = (context: unknown[], path: string) => {
    for (const value of context) {
      const found = at(value, path);
      if (found !== undefined) return found;
    }
    return undefined;
  };

  for (const name of ["cover", "front", "closing", "after_tail"]) {
    const lines = own.get(name) ?? inherited.get(name) ?? [];
    const scopes: Array<{ indent: number; context: Context; label: string }> = [];
    for (const line of lines) {
      if (!line.trim() || line.trimStart().startsWith("#")) continue;
      const indent = line.length - line.trimStart().length;
      while (scopes.length > 0 && indent <= scopes[scopes.length - 1]!.indent) scopes.pop();
      const scope = scopes.length > 0 ? scopes[scopes.length - 1]! : { indent: -1, context: [fields] as Context, label: "" };
      const opener = /(each|when):\s*([A-Za-z_][\w.]*)/u.exec(line);
      const check = (text: string, context: Context, label: string) => {
        if (context === null || /optional:\s*true/u.test(text)) return;
        for (const quoted of text.matchAll(/"([^"]*)"/gu)) {
          for (const match of quoted[1]!.matchAll(/\{([^{}]+)\}/gu)) {
            const key = match[1]!.trim();
            if (key === "." || key === "#" || key.includes("|") || key.startsWith("xd.")) continue;
            if (read(context, key) === undefined) missing.add(label ? `${label}.${key}` : key);
          }
        }
      };
      if (!opener) {
        check(line, scope.context, scope.label);
        continue;
      }
      check(line.slice(0, opener.index), scope.context, scope.label);
      const [, kind, path] = opener;
      const value = scope.context === null ? undefined : read(scope.context, path!);
      let context: Context = null;
      let label = scope.label;
      if (kind === "each") {
        if (scope.context !== null && value === undefined) missing.add(label ? `${label}.${path}` : path!);
        context = Array.isArray(value) && value.length > 0 && scope.context !== null ? [value[0], ...scope.context] : null;
        label = label ? `${label}.${path}` : path!;
      } else if (value !== undefined && value !== false && value !== "" && !(Array.isArray(value) && value.length === 0)) {
        context = scope.context;
      }
      check(line.slice(opener.index + opener[0].length), context, label);
      scopes.push({ indent, context, label });
    }
  }
  return [...missing].sort();
}

/** The header keys a template written in Typst requires (`need(meta, "key")`) that `fields` doesn't hold. */
function typstRequirements(typstDir: string, fields: Record<string, unknown>): string[] {
  const missing = new Set<string>();
  for (const name of readdirSync(typstDir).filter((file) => file.endsWith(".typ"))) {
    for (const match of readFileSync(join(typstDir, name), "utf8").matchAll(/need\(meta,\s*"([A-Za-z_]+)"\)/gu)) {
      if (!(match[1]! in fields)) missing.add(match[1]!);
    }
  }
  return [...missing].sort();
}
