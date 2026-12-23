// Togavsu: one-shot mode runs every MCP tool (plus the shell's build_binder and
// apply_edits) so the Togavsu PDF module can call them without an MCP client.
import { promises as fs } from "node:fs";
import os from "node:os";
import path from "node:path";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { getPack } from "@raiopdf/rules";
import { PDFDocument, StandardFonts } from "pdf-lib";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { EngineHandle } from "../src/engine.js";
import {
  ONE_SHOT_MCP_TOOLS,
  isOneShotTool,
  registerTools,
  runOneShotTool,
} from "../src/index.js";

// The local (pdf-lib) tools ignore the engine handle.
const engine = {} as EngineHandle;

let dir: string;
let previousConfigHome: string | undefined;

beforeEach(async () => {
  // Scratch folders carry AGENTS.md's claude-pdf- prefix.
  dir = await fs.realpath(await fs.mkdtemp(path.join(os.tmpdir(), "claude-pdf-mcp-oneshot-")));
  // An empty config home means the MCP enable flag is absent (gate closed).
  previousConfigHome = process.env.XDG_CONFIG_HOME;
  process.env.XDG_CONFIG_HOME = path.join(dir, "config");
});

afterEach(async () => {
  if (previousConfigHome === undefined) {
    delete process.env.XDG_CONFIG_HOME;
  } else {
    process.env.XDG_CONFIG_HOME = previousConfigHome;
  }
  await fs.rm(dir, { recursive: true, force: true });
});

it("names its scratch folder with the claude-pdf- prefix", () => {
  expect(path.basename(dir)).toMatch(/^claude-pdf-mcp-oneshot-/u);
});

async function makePdf(name: string, pages: number): Promise<string> {
  const pdf = await PDFDocument.create();
  const font = await pdf.embedFont(StandardFonts.Helvetica);
  for (let index = 0; index < pages; index += 1) {
    const page = pdf.addPage([300, 300]);
    page.drawText(`Sample v. Placeholder page ${index + 1}`, { x: 20, y: 150, size: 10, font });
  }
  const filePath = path.join(dir, name);
  await fs.writeFile(filePath, await pdf.save());
  return filePath;
}

function registeredToolNames(): string[] {
  const server = new McpServer({ name: "one-shot-test", version: "0.0.0" });
  const names: string[] = [];
  const originalRegister = server.registerTool.bind(server);
  server.registerTool = ((name: string, ...rest: unknown[]) => {
    names.push(name);
    return (originalRegister as (...args: unknown[]) => unknown)(name, ...rest);
  }) as McpServer["registerTool"];
  registerTools(server, { engineHandle: engine, isEnabled: async () => false });
  return names;
}

describe("one-shot tool table", () => {
  it("allows every registered MCP tool", () => {
    const names = registeredToolNames();
    expect(names).toHaveLength(28);
    expect(Object.keys(ONE_SHOT_MCP_TOOLS).sort()).toEqual([...names].sort());
    for (const name of names) {
      expect(isOneShotTool(name)).toBe(true);
    }
  });

  it("keeps the shell's one-shot-only tools", () => {
    expect(isOneShotTool("build_binder")).toBe(true);
    expect(isOneShotTool("apply_edits")).toBe(true);
    expect(isOneShotTool("pdfa_convert")).toBe(true);
    expect(isOneShotTool("replace_text")).toBe(true);
    expect(isOneShotTool("table_of_authorities")).toBe(true);
  });

  it("refuses unknown and missing tool names", async () => {
    expect(isOneShotTool("rm_rf")).toBe(false);
    expect(isOneShotTool(undefined)).toBe(false);
    await expect(runOneShotTool("rm_rf", {}, engine)).rejects.toThrow(
      "Unsupported one-shot tool: rm_rf",
    );
    await expect(runOneShotTool(undefined, {}, engine)).rejects.toThrow(
      "Unsupported one-shot tool: (missing)",
    );
  });
});

describe("runOneShotTool", () => {
  it("runs an MCP tool with the gate closed", async () => {
    const input = await makePdf("source.pdf", 3);
    const output = path.join(dir, "extract.pdf");

    const outcome = await runOneShotTool(
      "extract_pages",
      { input, output, pages: [0, 2] },
      engine,
    );

    expect(outcome.thrown).toBe(false);
    expect(outcome.result.structuredContent.ok).toBe(true);
    const written = await PDFDocument.load(await fs.readFile(output));
    expect(written.getPageCount()).toBe(2);
  });

  it("checks input against the tool's MCP schema and writes nothing on failure", async () => {
    const input = await makePdf("source.pdf", 1);

    const outcome = await runOneShotTool("extract_pages", { input, pages: [0] }, engine);

    expect(outcome.thrown).toBe(false);
    expect(outcome.result.structuredContent.ok).toBe(false);
    expect(outcome.result.structuredContent.error).toMatchObject({ code: "INVALID_ARGUMENT" });
    expect(await fs.readdir(dir)).toEqual(["source.pdf"]);
  });

  it("keeps the tool's own path policy", async () => {
    await makePdf("source.pdf", 1);

    const outcome = await runOneShotTool(
      "extract_pages",
      { input: "source.pdf", output: path.join(dir, "out.pdf"), pages: [0] },
      engine,
    );

    expect(outcome.result.structuredContent.ok).toBe(false);
    expect(outcome.result.structuredContent.error).toMatchObject({ code: "PATH_POLICY" });
    await expect(fs.stat(path.join(dir, "out.pdf"))).rejects.toThrow();
  });

  it("never overwrites an existing output", async () => {
    const input = await makePdf("source.pdf", 2);
    const output = await makePdf("taken.pdf", 1);

    const outcome = await runOneShotTool(
      "extract_pages",
      { input, output, pages: [0] },
      engine,
    );

    expect(outcome.result.structuredContent.ok).toBe(false);
    const kept = await PDFDocument.load(await fs.readFile(output));
    expect(kept.getPageCount()).toBe(1);
  });

  it("runs a read-only tool and returns its structured result", async () => {
    const input = await makePdf("source.pdf", 2);

    const outcome = await runOneShotTool(
      "locate_text",
      { input, query: "Placeholder page 2" },
      engine,
    );

    expect(outcome.thrown).toBe(false);
    expect(outcome.result.structuredContent.ok).toBe(true);
    expect(outcome.result.structuredContent.matchCount).toBe(1);
  });

  it("builds a Table of Authorities from detected citations and supports prepend", async () => {
    const pdf = await PDFDocument.create();
    const font = await pdf.embedFont(StandardFonts.Helvetica);
    const page = pdf.addPage([612, 792]);
    page.drawText("See Marbury v. Madison, 5 U.S. 137 (1803) and 28 U.S.C. s. 1331.", {
      x: 50,
      y: 700,
      size: 12,
      font,
    });
    const brief = path.join(dir, "brief.pdf");
    await fs.writeFile(brief, await pdf.save());

    const standalone = path.join(dir, "toa.pdf");
    const out1 = await runOneShotTool(
      "table_of_authorities",
      { inputPath: brief, outputPath: standalone, maxInputBytes: 10 * 1024 * 1024 },
      engine,
    );
    expect(out1.thrown).toBe(false);
    expect(out1.result.structuredContent.ok).toBe(true);
    expect(out1.result.structuredContent.prepended).toBe(false);
    expect(Number(out1.result.structuredContent.authorityCount)).toBeGreaterThanOrEqual(1);
    const located = await runOneShotTool(
      "locate_text",
      { input: standalone, query: "5 U.S. 137" },
      engine,
    );
    expect(located.result.structuredContent.matchCount).toBeGreaterThanOrEqual(1);

    const combined = path.join(dir, "brief-with-toa.pdf");
    const out2 = await runOneShotTool(
      "table_of_authorities",
      {
        inputPath: brief,
        outputPath: combined,
        prepend: true,
        entries: [{ kind: "case", citation: "Marbury v. Madison, 5 U.S. 137 (1803)", pages: [1] }],
        maxInputBytes: 10 * 1024 * 1024,
      },
      engine,
    );
    expect(out2.thrown).toBe(false);
    expect(out2.result.structuredContent.ok).toBe(true);
    expect(out2.result.structuredContent.prepended).toBe(true);
    const combinedDoc = await PDFDocument.load(await fs.readFile(combined));
    expect(combinedDoc.getPageCount()).toBe(2);
  });

  it("refuses table_of_authorities when no citations are present", async () => {
    const input = await makePdf("plain.pdf", 1);
    const output = path.join(dir, "empty-toa.pdf");

    const outcome = await runOneShotTool(
      "table_of_authorities",
      { inputPath: input, outputPath: output, maxInputBytes: 10 * 1024 * 1024 },
      engine,
    );

    expect(outcome.thrown).toBe(false);
    expect(outcome.result.structuredContent.ok).toBe(false);
    expect(outcome.result.structuredContent.error).toMatchObject({ code: "NO_AUTHORITIES" });
    await expect(fs.stat(output)).rejects.toThrow();
  });

  it("validates pdfa_convert and replace_text arguments and calls the sidecar engine", async () => {
    const input = await makePdf("doc.pdf", 1);
    const pdfaOut = path.join(dir, "doc-pdfa.pdf");
    const replaceOut = path.join(dir, "doc-replaced.pdf");

    const badFlavor = await runOneShotTool(
      "pdfa_convert",
      { inputPath: input, outputPath: pdfaOut, flavor: "pdfa-9", maxInputBytes: 10 * 1024 * 1024 },
      engine,
    );
    expect(badFlavor.result.structuredContent.ok).toBe(false);
    expect(badFlavor.result.structuredContent.error).toMatchObject({ code: "INVALID_ARGUMENT" });

    const emptyOps = await runOneShotTool(
      "replace_text",
      { inputPath: input, outputPath: replaceOut, operations: [], maxInputBytes: 10 * 1024 * 1024 },
      engine,
    );
    expect(emptyOps.result.structuredContent.ok).toBe(false);
    expect(emptyOps.result.structuredContent.error).toMatchObject({ code: "INVALID_ARGUMENT" });

    const calls: string[] = [];
    const fakeSidecar = {
      async getEngine() {
        return {
          async open(bytes: Uint8Array) {
            return { id: "doc-1", bytes };
          },
          async convertToPdfA(doc: { id: string; bytes: Uint8Array }, opts: { flavor: string; strict?: boolean }) {
            calls.push(`pdfa:${opts.flavor}:${String(opts.strict)}`);
            return doc;
          },
          async replaceText(doc: { id: string; bytes: Uint8Array }, opts: { operations: unknown[]; wholeWord?: boolean }) {
            calls.push(`replace:${opts.operations.length}:${String(opts.wholeWord)}`);
            return { document: doc, replacedCounts: null, warnings: [{ code: "COUNTS_UNAVAILABLE", message: "applied" }] };
          },
          async saveToBytes(doc: { bytes: Uint8Array }) {
            return doc.bytes;
          },
          async close() {},
        };
      },
    } as unknown as EngineHandle;

    const pdfaRes = await runOneShotTool(
      "pdfa_convert",
      { inputPath: input, outputPath: pdfaOut, flavor: "pdfa-2b", strict: true, maxInputBytes: 10 * 1024 * 1024 },
      fakeSidecar,
    );
    expect(pdfaRes.result.structuredContent).toMatchObject({ ok: true, output: pdfaOut, flavor: "pdfa-2b", strict: true });

    const repRes = await runOneShotTool(
      "replace_text",
      {
        inputPath: input,
        outputPath: replaceOut,
        operations: [{ find: "Sample", replace: "Updated" }],
        wholeWord: true,
        maxInputBytes: 10 * 1024 * 1024,
      },
      fakeSidecar,
    );
    expect(repRes.result.structuredContent).toMatchObject({
      ok: true,
      output: replaceOut,
      warnings: [{ code: "COUNTS_UNAVAILABLE", message: "applied" }],
    });
    expect(calls).toEqual(["pdfa:pdfa-2b:true", "replace:1:true"]);
  });

  it("merges firmPack values for prepare_for_filing, cites firm settings, and restores the registry", async () => {
    const input = await makePdf("filing.pdf", 1);
    const bundled = getPack("missouri-efiling");

    const withOverride = await runOneShotTool(
      "prepare_for_filing",
      {
        input,
        pack: "missouri-efiling",
        firmPack: {
          id: "missouri-efiling",
          source: "bundled",
          pack: bundled,
          firm_values: [
            {
              pointer: "/recommendedMaxFileBytes",
              value: 100,
              changed_by: "user-1",
              changed_by_name: "Jordan Testwell",
              changed_at: "2026-12-19T12:00:00Z",
            },
            {
              pointer: "/maxFileBytes",
              value: 100,
              changed_by: "user-1",
              changed_by_name: "Jordan Testwell",
              changed_at: "2026-12-19T12:00:00Z",
            },
          ],
        },
      },
      engine,
    );
    expect(withOverride.thrown).toBe(false);
    expect(withOverride.result.structuredContent.ok).toBe(true);
    const checks = withOverride.result.structuredContent.checks as Array<{
      checkId: string;
      status: string;
      authority: string;
    }>;
    const sizeCheck = checks.find((check) => check.checkId === "file-size");
    expect(sizeCheck?.status).toBe("warn");
    expect(sizeCheck?.authority).toContain("Firm setting (changed by Jordan Testwell on 2026-12-19)");

    // Registry is restored after the run: the bundled limit passes again.
    const afterRestore = await runOneShotTool(
      "prepare_for_filing",
      { input, pack: "missouri-efiling" },
      engine,
    );
    const restoredChecks = afterRestore.result.structuredContent.checks as Array<{
      checkId: string;
      status: string;
      authority: string;
    }>;
    const restoredSize = restoredChecks.find((check) => check.checkId === "file-size");
    expect(restoredSize?.status).toBe("pass");
    expect(restoredSize?.authority).not.toContain("Firm setting (");

    // Firm packs (source: "firm") work too.
    const firmPackCopy = { ...bundled, id: "testcounty-municipal", name: "Testcounty Municipal" };
    const withFirmPack = await runOneShotTool(
      "prepare_for_filing",
      {
        input,
        pack: "testcounty-municipal",
        firmPack: {
          id: "testcounty-municipal",
          source: "firm",
          pack: firmPackCopy,
          firm_values: [
            {
              pointer: "/recommendedMaxFileBytes",
              value: 100,
              changed_by: "user-1",
              changed_by_name: "Jordan Testwell",
              changed_at: "2026-12-19T12:00:00Z",
            },
            {
              pointer: "/maxFileBytes",
              value: 100,
              changed_by: "user-1",
              changed_by_name: "Jordan Testwell",
              changed_at: "2026-12-19T12:00:00Z",
            },
          ],
        },
      },
      engine,
    );
    expect(withFirmPack.result.structuredContent.ok).toBe(true);
    expect(withFirmPack.result.structuredContent.pack).toMatchObject({
      id: "testcounty-municipal",
      name: "Testcounty Municipal",
    });

    // Invalid firmPack is rejected cleanly.
    const badFirmPack = await runOneShotTool(
      "prepare_for_filing",
      { input, pack: "missouri-efiling", firmPack: { id: "missouri-efiling", source: "bad" } },
      engine,
    );
    expect(badFirmPack.result.structuredContent.ok).toBe(false);
    expect(badFirmPack.result.structuredContent.error).toMatchObject({ code: "INVALID_ARGUMENT" });
  });
});
