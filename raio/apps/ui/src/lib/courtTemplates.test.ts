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
  templateFormMessage,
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
    const wd = "eighth-circuit/missouri/federal/western-district";
    const courts = [
      { court: ca, name: "Eighth Circuit Court of Appeals", doctypes: ["answering-brief", "opening-brief", "reply-brief"], fields: [] },
      { court: coa, name: "Missouri Court of Appeals", doctypes: ["opening-brief", "petition-for-writ"], fields: [] },
      { court: "eighth-circuit/missouri/state/new-court", name: "New court", doctypes: ["new-brief"], fields: [] },
      { court: wd, name: "Western District of Missouri", doctypes: ["complaint", "motion-brief"], fields: [] },
    ];
    const offered = [
      { ...courts[1], doctypes: ["petition-for-writ"] },
      courts[2],
      { ...courts[3], doctypes: ["motion-brief"] },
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

  it("names the caption form fields each offered template can't render without, and asks for them", () => {
    const formbookRoot = fileURLToPath(new URL("../../../../../formbook/", import.meta.url));
    const bare = { ...form, caseNumber: undefined, division: undefined, judge: undefined, signatureBlockLines: undefined };
    const found: Record<string, string[]> = {};
    const declared: Record<string, string[]> = {};
    for (const [path, shape] of Object.entries(COURT_TEMPLATE_SHAPES)) {
      if (shape.needs?.length) continue;
      const typst = join(formbookRoot, "courts", path, "typst");
      const court = path.slice(0, path.lastIndexOf("/"));
      const doctype = path.slice(path.lastIndexOf("/") + 1);
      const fields = captionToTemplateFields(bare, { court, doctype });
      const missing = new Set(typstRequirements(typst, fields));
      if (existsSync(join(typst, "layout.yaml"))) {
        for (const key of layoutRequirements(formbookRoot, readFileSync(join(typst, "layout.yaml"), "utf8"), fields)) missing.add(key);
      }
      const formFields = new Set<string>();
      for (const key of missing) {
        const top = key.split(".")[0]!;
        formFields.add(top === shape.caseNumber ? "caseNumber" : top === "signature" ? "signatureBlockLines" : `unknown: ${key}`);
      }
      found[path] = [...formFields].sort();
      declared[path] = [...(shape.requires ?? [])].sort();
      // The tool asks for each one, and renders once the form has them.
      for (const field of shape.requires ?? []) {
        expect(templateFormMessage({ ...form, [field]: undefined }, { court, doctype })).toMatch(/^This court template needs a /u);
      }
      expect(templateFormMessage(form, { court, doctype })).toBeNull();
    }
    expect(found).toEqual(declared);
  });

  it("gives every header field the kind of value (text, list or map) its template's sample has", () => {
    const courtsRoot = fileURLToPath(new URL("../../../../../formbook/courts/", import.meta.url));
    const kindOf = (value: unknown) => Array.isArray(value) ? "list" : typeof value === "object" && value !== null ? "map" : "text";
    const found: Record<string, Record<string, string>> = {};
    const wanted: Record<string, Record<string, string>> = {};
    for (const path of Object.keys(COURT_TEMPLATE_SHAPES)) {
      const usage = join(courtsRoot, path, "usage");
      const sample = readdirSync(usage).filter((name) => name.startsWith("INPUT-") && name.endsWith(".md")).sort()[0]!;
      const kinds = headerKinds(readFileSync(join(usage, sample), "utf8").replace(/\r\n/gu, "\n").split("\n---", 1)[0]!);
      const court = path.slice(0, path.lastIndexOf("/"));
      const fields = captionToTemplateFields(form, { court, doctype: path.slice(path.lastIndexOf("/") + 1) });
      found[path] = Object.fromEntries(Object.entries(fields).map(([key, value]) => [key, kindOf(value)]));
      wanted[path] = Object.fromEntries(Object.keys(fields).map((key) => [key, kinds[key] ?? "absent"]));
    }
    expect(found).toEqual(wanted);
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

/** The kind of each top-level value in a sample's YAML header: text, list or map. */
function headerKinds(header: string): Record<string, string> {
  const lines = header.split("\n").slice(1).filter((line) => line.trim() && !line.trimStart().startsWith("#"));
  const kinds: Record<string, string> = {};
  lines.forEach((line, index) => {
    const top = /^([A-Za-z_][\w]*):\s*(.*)$/u.exec(line);
    if (!top) return;
    const value = top[2]!;
    const next = lines[index + 1] ?? "";
    if (value.startsWith("[")) kinds[top[1]!] = "list";
    else if (value.startsWith("{")) kinds[top[1]!] = "map";
    else if (value && !value.startsWith("#")) kinds[top[1]!] = "text";
    else kinds[top[1]!] = /^\s*-(\s|$)/u.test(next) ? "list" : "map";
  });
  return kinds;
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

/**
 * The header fields a template's Typst code reads that `fields` doesn't hold:
 * `need(meta, "key")`, `meta.at("key")` with no default, an `assert` that a key
 * is there, and direct reads (`meta.a.b`, and through `let x = meta.a` or
 * `for x in meta.a`), unless the code checks for that key (`"key" in x`,
 * `x.at("key", default: ...)`). Through a list the first item is read.
 */
function typstRequirements(typstDir: string, fields: Record<string, unknown>): string[] {
  const METHODS = new Set(["at", "enumerate", "len", "map", "filter", "keys", "values", "pairs", "join", "slice", "contains", "starts-with", "ends-with", "find", "position", "trim", "split", "first", "last", "rev", "sorted", "insert", "remove", "push", "any", "all", "flatten", "replace", "matches", "match", "sum", "fold", "zip"]);
  const missing = new Set<string>();
  const resolve = (path: string[]) => {
    let value: unknown = fields;
    for (const key of path) {
      if (Array.isArray(value)) {
        if (value.length === 0) return true;
        value = value[0];
      }
      value = at(value, key);
      if (value === undefined) return false;
    }
    return true;
  };
  for (const name of readdirSync(typstDir).filter((file) => file.endsWith(".typ"))) {
    const code = readFileSync(join(typstDir, name), "utf8").replace(/(^|\s)\/\/.*$/gmu, "$1");
    // Names that stand for a part of the header: meta itself, and lets and loop items over it.
    const aliases = new Map<string, string[]>([["meta", []]]);
    for (const match of code.matchAll(/\blet\s+([a-z_][\w-]*)\s*=\s*meta((?:\.[a-z_][\w]*)+)\s*(?:$|\n)/gmu)) {
      aliases.set(match[1]!, match[2]!.slice(1).split("."));
    }
    for (const match of code.matchAll(/\bfor\s+(?:\(\s*\w+\s*,\s*)?([a-z_][\w-]*)\)?\s+in\s+meta((?:\.[a-z_][\w]*)+?)(?:\.enumerate\(\))?\s*\{/gu)) {
      aliases.set(match[1]!, match[2]!.slice(1).split("."));
    }
    const guarded = new Set<string>();
    // Reads the code makes whatever it checks first (need, at with no default, assert), and reads a check can skip.
    const always: string[][] = [];
    const required: string[][] = [];
    const withoutAsserts = code.replace(/assert\(\s*"([\w]+)"\s+in\s+meta/gu, (_all, key: string) => {
      always.push([key]);
      return "";
    });
    for (const [alias, base] of aliases) {
      const name = alias;
      for (const match of withoutAsserts.matchAll(new RegExp(`"([\\w]+)"\\s+in\\s+${name}\\b`, "gu"))) guarded.add([...base, match[1]].join("."));
      for (const match of withoutAsserts.matchAll(new RegExp(`\\b${name}\\.at\\(\\s*"([\\w]+)"\\s*,\\s*default`, "gu"))) guarded.add([...base, match[1]].join("."));
      for (const match of withoutAsserts.matchAll(new RegExp(`\\b${name}\\.at\\(\\s*"([\\w]+)"\\s*\\)`, "gu"))) always.push([...base, match[1]!]);
      for (const match of withoutAsserts.matchAll(new RegExp(`(?<![\\w.-])${name}((?:\\.[a-z_][\\w-]*)+)(\\()?`, "gu"))) {
        const parts = match[1]!.slice(1).split(".");
        if (match[2]) parts.pop();
        const path: string[] = [];
        for (const part of parts) {
          if (METHODS.has(part)) break;
          path.push(part);
        }
        if (path.length > 0) required.push([...base, ...path]);
      }
    }
    for (const match of withoutAsserts.matchAll(/need\(meta,\s*"([A-Za-z_]+)"\)/gu)) always.push([match[1]!]);
    for (const path of always) {
      if (!resolve(path)) missing.add(path.join("."));
    }
    for (const path of required) {
      const isGuarded = path.some((_, index) => guarded.has(path.slice(0, index + 1).join(".")));
      if (!isGuarded && !resolve(path)) missing.add(path.join("."));
    }
  }
  return [...missing].sort();
}
