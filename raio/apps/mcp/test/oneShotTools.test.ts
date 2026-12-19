// Togavsu: one-shot mode runs every MCP tool (plus the shell's build_binder and
// apply_edits) so the Togavsu PDF module can call them without an MCP client.
import { promises as fs } from "node:fs";
import os from "node:os";
import path from "node:path";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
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
});
