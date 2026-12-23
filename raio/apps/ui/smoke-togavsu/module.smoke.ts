// Togavsu: new file. MOD-PDF-15: the UI runs in a sandboxed opaque-origin
// frame and opens, renders, annotates and saves a document with no storage or
// same-origin errors. The server stands in for Togavsu and the module API.
import { fileURLToPath } from "node:url";
import { expect, test, type ConsoleMessage, type Frame, type Page } from "@playwright/test";
import { PDFArray, PDFDict, PDFDocument, PDFName, PDFRef, PDFString, PDFHexString, StandardFonts } from "pdf-lib";
// @ts-expect-error -- plain ESM test server without type declarations
import { startModuleServer } from "./moduleServer.mjs";

type ModuleServer = {
  origin: string;
  state: {
    missingToken: string[];
    apiRequests: string[];
    saves: Uint8Array[];
    prefs: Map<string, string>;
    prefWrites: string[];
    draft: string | null;
    draftWrites: number;
    working: Uint8Array | null;
    staged: Map<string, { id: string; name: string; bytes: Uint8Array; dirty: boolean; draft: string | null }>;
    // Togavsu: source-linked stream recovery fixture controls.
    largeDocumentThreshold: number;
    recoveryClaims: Map<string, string>;
    closed: string[];
  };
  resetDocument: () => void;
  stageRecoveryOutput: (bytes: Uint8Array) => string;
  close: () => Promise<void>;
};

const distDir = fileURLToPath(new URL("../dist-togavsu", import.meta.url));

/** Console text that means the app touched storage or same-origin APIs it can't use here. */
const STORAGE_OR_SECURITY = [
  /localStorage/i,
  /sessionStorage/i,
  /indexedDB/i,
  /SecurityError/i,
  /sandboxed/i,
  /allow-same-origin/i,
  /cross-origin/i,
  /blocked by CORS/i,
  /Access to (fetch|script|font|XMLHttpRequest)/i,
  /Failed to construct 'Worker'/i,
  /Locks API/i,
  /Content Security Policy/i,
];

let server: ModuleServer;

test.beforeAll(async () => {
  server = await startModuleServer({ distDir, fixturePdf: await createFixturePdf() });
});

test.afterAll(async () => {
  await server?.close();
});

test("runs in the sandboxed module frame: opens, renders, annotates and saves", async ({ page }) => {
  const consoleLines: string[] = [];
  const recordConsole = (message: ConsoleMessage) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      // Printed as it happens, so a CI log shows it even while a step waits.
      console.log(`[module console] ${message.type()}: ${message.text()}`);
    }
  };
  page.on("console", recordConsole);
  page.on("pageerror", (error) => consoleLines.push(`pageerror: ${error.message}`));

  await page.goto(`${server.origin}/`);
  const frame = await moduleFrame(page);

  // The frame really is an opaque origin, like Togavsu's module frame.
  expect(await frame.evaluate(() => self.origin)).toBe("null");
  expect(await frame.evaluate(() => {
    try {
      // The shim replaced the global; the browser's own storage would throw here.
      window.localStorage.getItem("raiopdf.uiPreferences.v1");
      return "ok";
    } catch (error) {
      return String(error);
    }
  })).toBe("ok");

  // pdf.js runs its worker from a blob URL (the server's URL is refused here).
  await expect.poll(() => frame.evaluate(() => document.documentElement.dataset.togavsuPdfjs)).toBe("blob-worker");

  // Opens the startup document (?doc=) and renders page 1 with text.
  const app = page.frameLocator("iframe#module");
  const canvas = app.locator('[data-testid="pdf-page-canvas"]').first();
  await test.step("open and render", async () => {
    await expect(app.getByRole("button", { name: "Page 1", exact: true })).toBeVisible();
    await expect(canvas).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
  });

  // Adds a comment annotation.
  await test.step("comment", async () => {
    const toolbar = app.getByRole("toolbar", { name: "Markup tools" });
    await expect(toolbar).toBeVisible();
    await toolbar.getByRole("button", { name: "Comment", exact: true }).click();
    await clickAt(page, canvas, 0.6, 0.4);
    await app.getByLabel("Comment text").fill("Check exhibit reference");
    await app.getByRole("button", { name: "Save Note" }).click();
    await expect(app.locator(".edit-layer__comment-pin")).toHaveCount(1);
  });

  // Saves: a new version of the matter file, through the module API.
  await test.step("save", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(() => server.state.saves.length).toBe(1);
  });
  await test.step("saved and clean", async () => {
    await expect(app.getByLabel("Unsaved changes")).toBeHidden();
    await expectPdfComment(server.state.saves[0]!, "Check exhibit reference");
  });

  await test.step("settings", async () => {
    // A preference change writes through to the module (no browser storage).
    await app.getByRole("menuitem", { name: "File" }).click();
    await app.getByRole("menuitem", { name: "Settings..." }).click();
    const settings = app.getByRole("dialog", { name: "Settings" });
    await settings.getByRole("switch", { name: "Enable experimental features" }).click();
    await expect.poll(() => server.state.prefWrites).toContain("raiopdf.uiPreferences.v1");
    expect(server.state.prefs.get("raiopdf.uiPreferences.v1")).toContain("experimentalFeaturesEnabled");
    // The firm's effective packs and the module's default pack came from the host.
    const jurisdiction = settings.getByRole("combobox", { name: /Default jurisdiction/ });
    await expect(jurisdiction).toHaveValue("testcounty-circuit");
    await expect(jurisdiction.locator("option")).toHaveText([
      "Missouri - Missouri eFiling System",
      "Missouri - Testcounty Circuit Clerk",
    ]);
    // Desktop-only settings are hidden in the module.
    await expect(settings.getByText("Update checks")).toHaveCount(0);
    await expect(settings.getByText("Word integration")).toHaveCount(0);
    // Togavsu: check the visible About credit links (MOD-PDF-17).
    const about = settings.getByTestId("togavsu-credit");
    await expect(about).toBeVisible();
    await expect(about.getByRole("link", { name: "RaioPDF", exact: true }))
      .toHaveAttribute("href", "https://github.com/Macrify-LLC/raiopdf");
    await expect(about.getByRole("link", { name: "Chariton Media fork", exact: true }))
      .toHaveAttribute("href", "https://github.com/CharitonMedia/raiopdf");
    await expect(about.getByRole("link", { name: "formbook", exact: true }))
      .toHaveAttribute("href", "https://github.com/davidawad/formbook");
  });

  // Every API request carried the context token, and none put it in a URL.
  expect(server.state.missingToken).toEqual([]);
  expect(server.state.apiRequests).toEqual(expect.arrayContaining([
    "GET /prefs",
    "GET /config",
    "GET /packs",
    "GET /packs/missouri-efiling",
    "GET /packs/testcounty-circuit",
    "GET /documents/doc-1",
    "POST /documents/doc-1/save",
  ]));

  // No storage or same-origin errors anywhere in the console.
  const offending = consoleLines.filter((line) => STORAGE_OR_SECURITY.some((pattern) => pattern.test(line)));
  expect(offending, consoleLines.join("\n")).toEqual([]);
  expect(consoleLines.filter((line) => line.startsWith("pageerror")), consoleLines.join("\n")).toEqual([]);
  test.info().annotations.push({ type: "console", description: consoleLines.join("\n") || "(none)" });
});

// The frame can't show a leave-page prompt (no allow-modals), so unsaved edits
// are autosaved to the module and come back when the document is opened again.
test("keeps unsaved edits when the frame goes away and restores them", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      // Printed as it happens, so a CI log shows it even while a step waits.
      console.log(`[module console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => console.log(`[module pageerror] ${error.message}`));
  const app = page.frameLocator("iframe#module");
  const canvas = app.locator('[data-testid="pdf-page-canvas"]').first();
  const pins = app.locator(".edit-layer__comment-pin");
  const before = 0;
  let saves = 0;

  await test.step("open the document", async () => {
    // The fixture as it started, with no comment from an earlier test.
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(canvas).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    await expect(pins).toHaveCount(0);
  });

  await test.step("add a comment", async () => {
    const toolbar = app.getByRole("toolbar", { name: "Markup tools" });
    await toolbar.getByRole("button", { name: "Comment", exact: true }).click();
    // High on the page, so the point is inside the viewport.
    await clickAt(page, canvas, 0.3, 0.3);
    await app.getByLabel("Comment text").fill("Ask Avery Sample about page 2");
    await app.getByRole("button", { name: "Save Note" }).click();
    await expect(pins).toHaveCount(before + 1);
  });

  await test.step("autosave sends the pending comment without saving a version", async () => {
    saves = server.state.saves.length;
    await expect.poll(() => server.state.draft ?? "").toContain("Ask Avery Sample about page 2");
    expect(server.state.saves.length).toBe(saves);
  });

  await test.step("the frame comes back and the comment is restored", async () => {
    await page.reload();
    await moduleFrame(page);
    await expect(app.getByRole("status").filter({ hasText: "Restored unsaved changes" })).toBeVisible();
    await expect(pins).toHaveCount(before + 1);
    await expect(app.getByLabel("Unsaved changes")).toBeVisible();
  });

  await test.step("saving writes it to the matter file and clears the draft", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(() => server.state.saves.length).toBe(saves + 1);
    await expectPdfComment(server.state.saves.at(-1)!, "Ask Avery Sample about page 2");
    await expect.poll(() => server.state.draft).toBeNull();
  });
  expect(server.state.missingToken).toEqual([]);
  const offending = consoleLines.filter((line) => STORAGE_OR_SECURITY.some((pattern) => pattern.test(line)));
  expect(offending, consoleLines.join("\n")).toEqual([]);
});

// A document made in the app (here, extracted pages) has no matter file to
// autosave to: it is staged as an unsaved workspace copy, opens again when the
// frame comes back, and goes from the server when it is discarded.
test("keeps a document made in the app when the frame goes away, until it is discarded", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      console.log(`[module console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => console.log(`[module pageerror] ${error.message}`));
  const app = page.frameLocator("iframe#module");
  const canvas = app.locator('[data-testid="pdf-page-canvas"]').first();
  const extractedTab = app.getByRole("tab", { name: /Extracted Pages\.pdf/ });
  // Earlier tests saved to the matter; this one saves nothing.
  const savesBefore = server.state.saves.length;

  await test.step("open the document", async () => {
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(canvas).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
  });

  await test.step("extract the page into a new document", async () => {
    await app.getByRole("button", { name: "Organize", exact: true }).click();
    await app.getByRole("button", { name: "Organize Pages", exact: true }).click();
    await app.getByRole("button", { name: "Organize page 1" }).click();
    await app.getByRole("button", { name: "Extract", exact: true }).click();
    await expect(extractedTab).toBeVisible();
    await expect(app.getByLabel("Unsaved changes")).toBeVisible();
  });

  await test.step("autosave stages it as an unsaved workspace copy", async () => {
    await expect.poll(() => [...server.state.staged.values()].filter((doc) => doc.dirty).map((doc) => doc.name)).toEqual(["Extracted Pages.pdf"]);
    const staged = [...server.state.staged.values()][0]!;
    expect((await PDFDocument.load(staged.bytes)).getPageCount()).toBe(1);
    // Nothing was saved to the matter.
    expect(server.state.saves).toHaveLength(savesBefore);
  });

  await test.step("the frame comes back and the extracted document opens again in a tab of its own", async () => {
    await page.reload();
    await moduleFrame(page);
    // The startup document, then the one autosave brought back: neither replaces the other.
    await expect(app.getByRole("tab", { name: /Complaint\.pdf/ })).toBeVisible();
    await expect(extractedTab).toBeVisible();
    await expect(app.getByRole("status").filter({ hasText: "Restored unsaved changes" })).toBeVisible();
  });

  await test.step("discard the extracted document", async () => {
    await extractedTab.click();
    await app.getByRole("button", { name: "Close Extracted Pages.pdf" }).click();
    await app.getByRole("button", { name: "Discard and close" }).click();
    await expect(extractedTab).toHaveCount(0);
  });

  await test.step("discarding removed it from the server", async () => {
    await expect.poll(() => server.state.staged.size).toBe(0);
    expect(server.state.closed).toHaveLength(1);
  });

  await test.step("it doesn't come back with the frame", async () => {
    await page.reload();
    await moduleFrame(page);
    await expect(canvas).toBeVisible();
    await expect(extractedTab).toHaveCount(0);
  });
  expect(server.state.missingToken).toEqual([]);
  const offending = consoleLines.filter((line) => STORAGE_OR_SECURITY.some((pattern) => pattern.test(line)));
  expect(offending, consoleLines.join("\n")).toEqual([]);
});

// Togavsu: seed a linked operation output and force the small synthetic PDF down
// the same range-read path as a large file.
test("reopens a streamed operation output from its source in only one browser tab", async ({ page, context }) => {
  server.resetDocument();
  server.state.largeDocumentThreshold = 1;
  const output = server.stageRecoveryOutput(await createFixturePdf());
  const app = page.frameLocator("iframe#module");
  const other = await context.newPage();
  try {
    const read = page.waitForRequest((request) =>
      request.url().endsWith(`/documents/${output}/content`) && request.headers().range !== undefined);
    await page.goto(server.origin);
    await read;
    await expect(app.getByRole("tab", { name: /Recovered Exhibit\.pdf/ })).toBeVisible();
    await expect(app.getByRole("status").filter({ hasText: "Restored unsaved changes" })).toBeVisible();
    const refused = other.waitForResponse((response) =>
      response.url().includes(`/documents/${output}/recovery-claim?`) && response.status() === 409);
    await other.goto(server.origin);
    await refused;
    await expect(other.frameLocator("iframe#module").getByRole("tab", { name: /Recovered Exhibit\.pdf/ })).toHaveCount(0);
  } finally {
    await other.close();
    server.resetDocument();
  }
});

async function moduleFrame(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().some((frame) => frame.url().includes("/m/pdf/app/"))).toBe(true);
  return page.frames().find((frame) => frame.url().includes("/m/pdf/app/"))!;
}

async function clickAt(
  page: Page,
  locator: ReturnType<ReturnType<Page["frameLocator"]>["locator"]>,
  xFraction: number,
  yFraction: number,
): Promise<void> {
  const box = await locator.boundingBox();
  if (!box) {
    throw new Error("Canvas bounding box unavailable.");
  }
  await page.mouse.click(box.x + box.width * xFraction, box.y + box.height * yFraction);
}

async function canvasHasInk(frame: Frame): Promise<boolean> {
  return frame.evaluate(() => {
    const canvas = document.querySelector('[data-testid="pdf-page-canvas"]');
    if (!(canvas instanceof HTMLCanvasElement) || canvas.width === 0 || canvas.height === 0) {
      return false;
    }
    const data = canvas.getContext("2d")?.getImageData(0, 0, canvas.width, canvas.height).data;
    if (!data) {
      return false;
    }
    for (let index = 0; index < data.length; index += 4) {
      if ((data[index + 3] ?? 0) !== 0 && ((data[index] ?? 255) < 245 || (data[index + 1] ?? 255) < 245)) {
        return true;
      }
    }
    return false;
  });
}

async function createFixturePdf(): Promise<Uint8Array> {
  // Synthetic data only: the core's fixture firm and matter.
  const pdf = await PDFDocument.create();
  const page = pdf.addPage([612, 792]);
  const font = await pdf.embedFont(StandardFonts.Helvetica);
  const lines = [
    "IN THE CIRCUIT COURT OF TESTCOUNTY",
    "Sample v. Placeholder, Case No. 2026-0001",
    "Avery Sample, Plaintiff, v. Riley Placeholder, Defendant.",
    "Filed by Jordan Testwell, Example Law LLC.",
  ];
  lines.forEach((line, index) => {
    page.drawText(line, { x: 72, y: 700 - index * 24, size: 14, font });
  });
  return pdf.save();
}

async function expectPdfComment(bytes: Uint8Array, contents: string): Promise<void> {
  const pdf = await PDFDocument.load(bytes);
  const annotations = pdf.getPage(0).node.lookupMaybe(PDFName.of("Annots"), PDFArray);
  expect(annotations, "expected the saved page to carry an /Annots array").toBeTruthy();
  const found = annotations!
    .asArray()
    .map((entry) => (entry instanceof PDFRef ? pdf.context.lookup(entry, PDFDict) : entry))
    .filter((entry): entry is PDFDict => entry instanceof PDFDict)
    .some((dict) => {
      if (dict.get(PDFName.of("Subtype")) !== PDFName.of("Text")) {
        return false;
      }
      const value = dict.get(PDFName.of("Contents"));
      const text = value instanceof PDFString || value instanceof PDFHexString ? value.decodeText() : "";
      return text === contents;
    });
  expect(found, `expected a /Text annotation with "${contents}"`).toBe(true);
}
