// Togavsu: the Togavsu PDF module's agent API lists every MCP tool with its input
// schema (GET /m/pdf/api/tools). The Go server reads that list from
// togavsu-tool-listing.json beside this package, which is the tools/list answer this
// server gives. This test fails when the file and the server's own listing differ, so a
// tool added or changed here can't drift from what the module tells agents. To write
// the file again after a change: TOGAVSU_WRITE_TOOL_LISTING=1 pnpm vitest run
// test/togavsuToolListing.test.ts

import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { describe, expect, it } from "vitest";
import type { EngineHandle } from "../src/engine.js";
import { ONE_SHOT_MCP_TOOLS, registerTools } from "../src/index.js";

const listingFile = fileURLToPath(new URL("../togavsu-tool-listing.json", import.meta.url));

function inertEngineHandle(): EngineHandle {
  return {
    async getEngine() {
      throw new Error("listing tools must not start the sidecar");
    },
  } as unknown as EngineHandle;
}

async function listing(): Promise<unknown[]> {
  const server = new McpServer({ name: "raiopdf-togavsu-listing", version: "0.0.0" });
  registerTools(server, { engineHandle: inertEngineHandle(), isEnabled: async () => true });
  const [clientTransport, serverTransport] = InMemoryTransport.createLinkedPair();
  const client = new Client({ name: "togavsu-listing", version: "0.0.0" });
  await Promise.all([server.connect(serverTransport), client.connect(clientTransport)]);
  const { tools } = await client.listTools();
  await client.close();
  return tools.map((tool) => ({
    name: tool.name,
    title: tool.title,
    description: tool.description,
    inputSchema: tool.inputSchema,
    outputSchema: tool.outputSchema,
    annotations: tool.annotations,
  }));
}

describe("togavsu tool listing", () => {
  it("matches the server's own tools/list", async () => {
    const tools = await listing();
    const text = `${JSON.stringify({ tools }, null, 2)}\n`;
    if (process.env.TOGAVSU_WRITE_TOOL_LISTING === "1") {
      writeFileSync(listingFile, text);
    }
    expect(readFileSync(listingFile, "utf8")).toBe(text);
  });

  it("lists exactly the tools one-shot mode runs", async () => {
    const names = (await listing()).map((tool) => (tool as { name: string }).name).sort();
    expect(names).toEqual(Object.keys(ONE_SHOT_MCP_TOOLS).sort());
    expect(names).toHaveLength(28);
  });
});
