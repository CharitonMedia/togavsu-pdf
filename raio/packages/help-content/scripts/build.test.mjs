import { describe, expect, it } from "vitest";
import { readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  moduleFields,
  parseFrontmatter,
  renderMarkdownToSanitizedHtml,
} from "./build.mjs";

const packageRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

describe("help content build script", () => {
  it("parses frontmatter and preserves the markdown body", () => {
    const parsed = parseFrontmatter(`---
id: redact
title: Redact
group: legal
summary: Remove confidential text.
order: 40
---

# Redact

Body text.
`);

    expect(parsed.frontmatter).toEqual({
      id: "redact",
      title: "Redact",
      group: "legal",
      summary: "Remove confidential text.",
      order: 40,
    });
    expect(parsed.body).toContain("# Redact");
  });

  it("strips raw HTML, event attributes, and unsafe hrefs", () => {
    const html = renderMarkdownToSanitizedHtml(`
# Title

Hello <script>alert(1)</script><span onclick="evil()">bad</span>

[good](tool:redact) [external](https://example.com) [js](javascript:alert(1)) [file](file:///tmp/a)
`);

    expect(html).toContain("<h1>Title</h1>");
    expect(html).toContain('<a href="tool:redact">good</a>');
    expect(html).toContain('<a href="https://example.com">external</a>');
    expect(html).toContain("js");
    expect(html).toContain("file");
    expect(html).not.toContain("<script");
    expect(html).not.toContain("onclick");
    expect(html).not.toContain("javascript:");
    expect(html).not.toContain("file:");
    expect(html).not.toContain("<span");
  });

  it("keeps the local ChatGPT/Codex setup and schema-dialect guidance in the article", async () => {
    const markdown = await readFile(
      path.join(packageRoot, "articles", "data-stays-local.md"),
      "utf8",
    );
    const { body } = parseFrontmatter(markdown, "data-stays-local.md");

    expect(body).toContain("ChatGPT desktop app, Codex CLI, and Codex IDE extension");
    expect(body).toContain("STDIO");
    expect(body).toContain("~/.codex/config.toml");
    expect(body).toContain("%USERPROFILE%\\.codex\\config.toml");
    expect(body).toContain("[mcp_servers.raiopdf]");
    expect(body).toContain("JSON Schema **2020-12**");
    expect(body).toContain("draft-07");

    const html = renderMarkdownToSanitizedHtml(body);
    expect(html).toContain("codex mcp add raiopdf");
    expect(html).toContain("mcp_servers.raiopdf");
    expect(html).toContain("JSON Schema <strong>2020-12</strong>");
  });
});

// Togavsu: the module-build fields.
describe("Togavsu module fields", () => {
  it("passes a module note through and marks desktop-only articles", () => {
    const parsed = parseFrontmatter(`---
id: import-word
title: Import Word
group: organize
summary: Word.
order: 1
moduleNote: "Not in the module."
desktopOnly: true
---

Body.
`);
    expect(moduleFields(parsed.frontmatter)).toEqual({
      moduleNote: "Not in the module.",
      desktopOnly: true,
    });
  });

  it("adds nothing for an ordinary article and rejects bad values", () => {
    expect(moduleFields({ id: "x" })).toEqual({});
    expect(() => moduleFields({ moduleNote: " " }, "a.md")).toThrow(/empty moduleNote/);
    expect(() => moduleFields({ desktopOnly: "yes" }, "a.md")).toThrow(/invalid desktopOnly/);
  });

  it("hides the Word articles in the module build and notes desktop wording", async () => {
    const importWord = await readFile(path.join(packageRoot, "articles", "import-word.md"), "utf8");
    const gettingStarted = await readFile(path.join(packageRoot, "articles", "getting-started.md"), "utf8");
    expect(moduleFields(parseFrontmatter(importWord).frontmatter).desktopOnly).toBe(true);
    expect(moduleFields(parseFrontmatter(gettingStarted).frontmatter).moduleNote).toMatch(/Togavsu/);
  });
});
