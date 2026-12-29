// Togavsu: new file. C05 regression: a Save writes the edited copy as one new
// version of the matter file and leaves the version the document opened from
// untouched, a failed write keeps the edits and a retry adds exactly one
// version, and a small file's size reads in kilobytes, never "0.0 MB". The
// server stands in for Togavsu and the module API; synthetic data only.
import { fileURLToPath } from "node:url";
import { expect, test, type Frame, type Page } from "@playwright/test";
import { PDFArray, PDFDict, PDFDocument, PDFName, PDFRef, PDFString, PDFHexString, StandardFonts } from "pdf-lib";
// @ts-expect-error -- plain ESM test server without type declarations
import { startModuleServer, CONTEXT_TOKEN } from "./moduleServer.mjs";

type ModuleServer = {
  origin: string;
  state: {
    missingToken: string[];
    saves: Uint8Array[];
    versions: { id: string; bytes: Uint8Array }[];
    failNextSave: boolean;
    newerVersion: { version_id: string; number: number; saved_at: string; saved_by_name: string } | null;
    draft: string | null;
    working: Uint8Array | null;
  };
  resetDocument: () => void;
  close: () => Promise<void>;
};

const distDir = fileURLToPath(new URL("../dist-togavsu", import.meta.url));

let server: ModuleServer;
let fixture: Uint8Array;

// Synthetic data only: the core's fixture firm and matter. Two pages of
// different sizes, so the saved page order is readable from the page sizes.
async function createRoundTripFixture(): Promise<Uint8Array> {
  const pdf = await PDFDocument.create();
  const font = await pdf.embedFont(StandardFonts.Helvetica);
  const lines = [
    "IN THE CIRCUIT COURT OF TESTCOUNTY",
    "Sample v. Placeholder, Case No. 2026-0001",
    "Avery Sample, Plaintiff, v. Riley Placeholder, Defendant.",
    "Filed by Jordan Testwell, Example Law LLC.",
  ];
  // Page 1: letter portrait. Page 2: letter landscape. Different sizes.
  const pageOne = pdf.addPage([612, 792]);
  const pageTwo = pdf.addPage([792, 612]);
  for (const [page, label] of [[pageOne, "page 1"], [pageTwo, "page 2"]] as const) {
    lines.forEach((line, index) => {
      page.drawText(line, { x: 60, y: 560 - index * 24, size: 13, font });
    });
    page.drawText(`-- ${label} --`, { x: 60, y: 420, size: 13, font });
  }
  return pdf.save();
}

test.beforeAll(async () => {
  fixture = await createRoundTripFixture();
  server = await startModuleServer({ distDir, fixturePdf: fixture });
});

test.afterAll(async () => {
  await server?.close();
});

// A copy is annotated, reordered and rotated, saved, and the saved version
// carries all three while the version the document opened from is untouched.
test("saving an annotated, reordered and rotated copy keeps the edits and the original", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      console.log(`[roundtrip console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => consoleLines.push(`pageerror: ${error.message}`));

  server.resetDocument();
  await page.goto(`${server.origin}/`);
  const frame = await moduleFrame(page);
  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');
  await expect(canvases).toHaveCount(2);
  await expect.poll(() => canvasHasInk(frame)).toBe(true);

  // The page mutations run first, on the clean document, so the comment
  // added last is the only pending edit when the save applies it.
  await test.step("rotate page 1", async () => {
    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();
  });

  await test.step("reorder: move page 2 to the front", async () => {
    await app.getByRole("button", { name: "Page 2", exact: true }).click();
    await app.getByRole("button", { name: "Move selected pages up" }).click();
  });

  await test.step("annotate the new first page", async () => {
    // Back to the top so the first page is on screen, then comment on it.
    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    const toolbar = app.getByRole("toolbar", { name: "Markup tools" });
    await toolbar.getByRole("button", { name: "Comment", exact: true }).click();
    await clickAt(page, canvases.first(), 0.4, 0.4);
    await app.getByLabel("Comment text").fill("Check exhibit reference");
    await app.getByRole("button", { name: "Save Note" }).click();
    await expect(app.locator(".edit-layer__comment-pin")).toHaveCount(1);
  });

  await test.step("save writes one new version", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(() => server.state.saves.length).toBe(1);
  });

  await test.step("the saved version carries the reorder, the rotation and the comment", async () => {
    const saved = server.state.versions.at(-1)!.bytes;
    const pdf = await PDFDocument.load(saved);
    const pages = pdf.getPages();
    expect(pages).toHaveLength(2);
    // Reorder: the saved first page is the fixture's second page (792 x 612).
    const first = pages[0]!.getSize();
    expect([first.width, first.height]).toEqual([792, 612]);
    // The fixture's first page (612 x 792) is now second, rotated 90 degrees.
    const second = pages[1]!;
    const secondSize = second.getSize();
    expect([secondSize.width, secondSize.height]).toEqual([612, 792]);
    expect(second.getRotation().angle).toBe(90);
    // The comment is on the new first page (the fixture's second page).
    expect(pageHasComment(pdf, pages[0]!, "Check exhibit reference")).toBe(true);
    expect(pageHasComment(pdf, second, "Check exhibit reference")).toBe(false);
  });

  await test.step("the version the document opened from is untouched", async () => {
    expect(server.state.versions).toHaveLength(2);
    expect(Buffer.compare(Buffer.from(server.state.versions[0]!.bytes), Buffer.from(fixture))).toBe(0);
  });

  await test.step("reopening shows the saved copy and a usable size label", async () => {
    await page.reload();
    await moduleFrame(page);
    await expect(canvases).toHaveCount(2);
    // A small file reads in kilobytes, never "0.0 MB" (the status bar's label).
    const statusBar = app.locator(".status-bar");
    await expect(statusBar).toContainText(/\d+ KB/);
    await expect(statusBar).not.toContainText("MB");
    // What the frame reopens is the saved version's bytes.
    const response = await page.request.get(
      `${server.origin}/m/pdf/api/documents/doc-1/content`,
      { headers: { "x-togavsu-context-token": CONTEXT_TOKEN } },
    );
    expect(response.ok()).toBe(true);
    const reopened = new Uint8Array(await response.body());
    const pdf = await PDFDocument.load(reopened);
    expect(pdf.getPages()).toHaveLength(2);
    expect(pdf.getPages()[0]!.getSize().width).toBe(792);
  });

  expect(server.state.missingToken).toEqual([]);
  const offending = consoleLines.filter((line) => line.startsWith("pageerror"));
  expect(offending, consoleLines.join("\n")).toEqual([]);
  test.info().annotations.push({ type: "console", description: consoleLines.join("\n") || "(none)" });
});

// A Save whose write fails keeps the edits and adds no version; the retry adds
// exactly one version holding them, and the draft is cleared.
test("a failed save keeps the edits and a retry writes exactly one version", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      console.log(`[retry console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => consoleLines.push(`pageerror: ${error.message}`));

  server.resetDocument();
  await page.goto(`${server.origin}/`);
  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');
  await expect(canvases).toHaveCount(2);

  await test.step("annotate the document", async () => {
    const toolbar = app.getByRole("toolbar", { name: "Markup tools" });
    await toolbar.getByRole("button", { name: "Comment", exact: true }).click();
    await clickAt(page, canvases.first(), 0.4, 0.4);
    await app.getByLabel("Comment text").fill("Retry for Avery Sample");
    await app.getByRole("button", { name: "Save Note" }).click();
    await expect(app.locator(".edit-layer__comment-pin")).toHaveCount(1);
  });

  // The comment autosaves as a draft before the save.
  await expect.poll(() => server.state.draft ?? "").toContain("Retry for Avery Sample");
  const versionsBefore = server.state.versions.length;

  await test.step("a failed save changes nothing and says so", async () => {
    server.state.failNextSave = true;
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect(app.getByRole("alert").filter({ hasText: "could not be saved" })).toBeVisible();
    // The document is still unsaved and no version was written.
    await expect(app.getByLabel("Unsaved changes")).toBeVisible();
    expect(server.state.versions).toHaveLength(versionsBefore);
  });

  await test.step("the retry writes exactly one version holding the edits", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect.poll(() => server.state.versions.length).toBe(versionsBefore + 1);
    expect(server.state.versions).toHaveLength(versionsBefore + 1);
    const saved = server.state.versions.at(-1)!.bytes;
    await expectPdfComment(saved, "Retry for Avery Sample");
    // The successful save cleared the draft and the unsaved mark.
    await expect.poll(() => server.state.draft).toBeNull();
    await expect(app.getByLabel("Unsaved changes")).toBeHidden();
  });

  expect(server.state.missingToken).toEqual([]);
  const offending = consoleLines.filter((line) => line.startsWith("pageerror"));
  expect(offending, consoleLines.join("\n")).toEqual([]);
  test.info().annotations.push({ type: "console", description: consoleLines.join("\n") || "(none)" });
});

// Someone saved a newer version while the document was open here: Save says who,
// writes nothing until the person decides, and keeps the edits when they cancel.
test("a save over someone else's newer version asks first", async ({ page }) => {
  server.resetDocument();
  await page.goto(`${server.origin}/`);
  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');
  await expect(canvases).toHaveCount(2);
  await app.getByRole("toolbar", { name: "Markup tools" }).getByRole("button", { name: "Comment", exact: true }).click();
  await clickAt(page, canvases.first(), 0.4, 0.4);
  await app.getByLabel("Comment text").fill("Mine for Avery Sample");
  await app.getByRole("button", { name: "Save Note" }).click();
  await expect(app.locator(".edit-layer__comment-pin")).toHaveCount(1);
  await expect.poll(() => server.state.draft ?? "").toContain("Mine for Avery Sample");

  server.state.newerVersion = {
    version_id: "version-theirs", number: 2, saved_at: "2026-12-29T16:14:00Z", saved_by_name: "Riley Placeholder",
  };
  const dialog = app.getByTestId("togavsu-newer-version");

  await test.step("cancel keeps the edits, still unsaved", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await expect(dialog).toContainText("Riley Placeholder saved a newer version of Complaint.pdf");
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(dialog).toBeHidden();
    await expect(app.getByLabel("Unsaved changes")).toBeVisible();
    await expect(app.getByRole("alert")).toHaveCount(0);
    expect(server.state.versions).toHaveLength(1);
    expect(server.state.draft).toContain("Mine for Avery Sample");
  });

  await test.step("save on top writes one version holding the edits", async () => {
    await app.getByRole("button", { name: "Save", exact: true }).click();
    await dialog.getByRole("button", { name: "Save on top" }).click();
    await expect.poll(() => server.state.versions.length).toBe(2);
    await expectPdfComment(server.state.versions.at(-1)!.bytes, "Mine for Avery Sample");
    await expect(app.getByLabel("Unsaved changes")).toBeHidden();
  });
  expect(server.state.missingToken).toEqual([]);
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
    if (!(canvas instanceof HTMLCanvasElement) || canvas.width === 0) {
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

// True when the page carries a /Text annotation with exactly this contents.
function pageHasComment(
  pdf: PDFDocument,
  page: ReturnType<PDFDocument["getPage"]>,
  contents: string,
): boolean {
  const annotations = page.node.lookupMaybe(PDFName.of("Annots"), PDFArray);
  if (!annotations) {
    return false;
  }
  return annotations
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
}

async function expectPdfComment(bytes: Uint8Array, contents: string): Promise<void> {
  const pdf = await PDFDocument.load(bytes);
  const found = pdf.getPages().some((page) => {
    const annotations = page.node.lookupMaybe(PDFName.of("Annots"), PDFArray);
    if (!annotations) {
      return false;
    }
    return annotations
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
  });
  expect(found, `expected a /Text annotation with "${contents}"`).toBe(true);
}