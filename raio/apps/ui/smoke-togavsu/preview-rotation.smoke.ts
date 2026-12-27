// Togavsu: new file. C04 regression: a rotation commits new document bytes,
// and the module build shares ONE pdf.js worker across every document. The
// preview reload after a rotation used to lose the race against the old
// document's teardown ("PDFWorker.create - the worker is being destroyed"),
// leaving zero canvases and a failed preview. These tests pin the fixed
// behavior end to end: rotation, undo and redo, restored tabs, a page render
// failure, the unmodified original file and the clean save boundary (C05).
//
// Each test resets the stand-in server so it is independent and never carries
// a lingering recovery claim or un-flushed autosave from an earlier test.
import { fileURLToPath } from "node:url";
import { expect, test, type Frame, type Page } from "@playwright/test";
import { PDFDocument, StandardFonts } from "pdf-lib";
// @ts-expect-error -- plain ESM test server without type declarations
import { startModuleServer, CONTEXT_TOKEN } from "./moduleServer.mjs";
import { createLocalPdfEngine, readRaioPdfMarkupAnnotations } from "@raiopdf/engine-local";

type ModuleServer = {
  origin: string;
  state: {
    saves: Uint8Array[];
    missingToken: string[];
    working: Uint8Array | null;
  };
  resetDocument: () => void;
  close: () => Promise<void>;
};

const distDir = fileURLToPath(new URL("../dist-togavsu", import.meta.url));

let server: ModuleServer;
let stampedFixture: Uint8Array;

// Synthetic data only: the core fixture firm's matter, with an exhibit stamp
// on page 1 applied the way the app stamps a document. The stamp lands as a
// re-importable annotation, which the display copy hides; the tests check it
// survives in the working-copy bytes, not on the canvas.
async function createStampedFixture(): Promise<Uint8Array> {
  const pdf = await PDFDocument.create();
  const font = await pdf.embedFont(StandardFonts.Helvetica);
  for (let index = 0; index < 2; index += 1) {
    const page = pdf.addPage([612, 792]);
    page.drawText(`Sample v. Placeholder -- page ${index + 1}`, { x: 72, y: 700, size: 14, font });
    page.drawText("Avery Sample v. Riley Placeholder, Case No. 2026-0001", { x: 72, y: 660, size: 11, font });
  }
  const base = await pdf.save();

  const engine = createLocalPdfEngine();
  const handle = await engine.open(base);
  const stamped = await engine.applyEdits(handle, [
    {
      type: "stamp",
      pageIndex: 0,
      rect: { x: 72, y: 560, w: 180, h: 60 },
      lines: ["Plaintiff's Exhibit", "1"],
      fontSizePt: 14,
      templateId: "sample-exhibit",
      sequence: {
        schemaVersion: 1,
        identifierStyle: "numbers",
        prefix: "",
        layout: "stacked",
        index: 0,
      },
    },
  ]);
  return engine.saveToBytes(stamped);
}

test.beforeAll(async () => {
  stampedFixture = await createStampedFixture();
  server = await startModuleServer({ distDir, fixturePdf: stampedFixture });
});

test.afterAll(async () => {
  await server?.close();
});

test("rotate right on a stamped PDF keeps the preview alive in a fresh session", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      // Printed as it happens, so a CI log shows it even while a step waits.
      console.log(`[rotation console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => console.log(`[rotation pageerror] ${error.message}`));

  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');

  await test.step("open the stamped document in a fresh session", async () => {
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(app.getByRole("button", { name: "Page 1", exact: true })).toBeVisible();
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    // Page 1 starts portrait.
    expect(await canvasIsLandscape(frame, 0)).toBe(false);
  });

  await test.step("rotate page 1 right through the thumbnail rail", async () => {
    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();

    const frame = await moduleFrame(page);
    // The preview reloads on the new bytes: it must come back, not fail.
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);

    // No failed preview and no empty state anywhere.
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
    await expect(
      app.locator('[role="alert"]').filter({ hasText: "preview could not be rendered" }),
    ).toHaveCount(0);

    // The active document, the page selection and the page text survive.
    await expect(app.getByRole("button", { name: "Page 1", exact: true }))
      .toHaveAttribute("aria-pressed", "true");
    await expect
      .poll(() => frame.evaluate(() => document.body.innerText))
      .toContain("Sample v. Placeholder");
  });

  await test.step("the autosave carries the rotation and the save boundary stays clean", async () => {
    // Rotation autosaves the working copy; it never saves a version (C05).
    await expect
      .poll(async () => {
        const working = server.state.working;
        if (!working) {
          return null;
        }
        const pdf = await PDFDocument.load(working);
        return pdf.getPage(0).getRotation().angle;
      })
      .toBe(90);

    const working = await PDFDocument.load(server.state.working!);
    expect(working.getPageCount()).toBe(2);
    expect(working.getPage(1).getRotation().angle).toBe(0);
    // The exhibit stamp survives the rotation in the working copy.
    expect(readRaioPdfMarkupAnnotations(working.getPage(0)).length).toBeGreaterThan(0);
    expect(readRaioPdfMarkupAnnotations(working.getPage(1))).toHaveLength(0);
    // Nothing was ever saved as a version, so the original file was never
    // written: only the working copy changed.
    expect(server.state.saves).toHaveLength(0);
    expect(server.state.missingToken).toEqual([]);
  });

  const offending = consoleLines.filter((line) => line.startsWith("pageerror"));
  expect(offending, consoleLines.join("\n")).toEqual([]);
  test.info().annotations.push({ type: "console", description: consoleLines.join("\n") || "(none)" });
});

test("rotate left undoes the rotation and rotate right redoes it", async ({ page }) => {
  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');

  await test.step("open and rotate page 1 right", async () => {
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
  });

  await test.step("undo: Organize > Rotate Pages > Rotate Left", async () => {
    await app.getByRole("button", { name: "Organize", exact: true }).click();
    await app.getByRole("button", { name: "Rotate Pages", exact: true }).click();
    await app.getByRole("button", { name: "Rotate Left" }).click();

    // A rotation that happened collapses the expansion (App.tsx).
    await expect(app.getByRole("button", { name: "Rotate Left" })).toBeHidden();

    const frame = await moduleFrame(page);
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(false);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
  });

  await test.step("redo: Rotate Right again", async () => {
    // The expansion collapsed after the undo; reopen it.
    await app.getByRole("button", { name: "Rotate Pages", exact: true }).click();
    await app.getByRole("button", { name: "Rotate Right" }).click();
    await expect(app.getByRole("button", { name: "Rotate Right" })).toBeHidden();

    const frame = await moduleFrame(page);
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
  });
});

test("the rotation survives the frame coming back", async ({ page }) => {
  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');

  await test.step("rotate page 1 and wait for autosave", async () => {
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasHasInk(frame)).toBe(true);

    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect
      .poll(async () => {
        const working = server.state.working;
        if (!working) {
          return null;
        }
        const pdf = await PDFDocument.load(working);
        return pdf.getPage(0).getRotation().angle;
      })
      .toBe(90);
  });

  await test.step("the frame reload (restored tab) keeps the rotation", async () => {
    await page.reload();
    const frame = await moduleFrame(page);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
  });

  await test.step("rotating page 2 keeps both pages alive", async () => {
    await app.getByRole("button", { name: "Page 2", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();

    const frame = await moduleFrame(page);
    await expect.poll(() => canvasIsLandscape(frame, 1)).toBe(true);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    // Page 1 kept its rotation and page 2 joined it.
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(true);
    await expect.poll(() => canvasesHaveInk(frame)).toBe(true);
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
  });
});

test("the preview stays usable after a page render failure", async ({ page }) => {
  const consoleLines: string[] = [];
  page.on("console", (message) => {
    if (message.type() === "error" || message.type() === "warning") {
      consoleLines.push(`${message.type()}: ${message.text()}`);
      console.log(`[rotation console] ${message.type()}: ${message.text()}`);
    }
  });
  page.on("pageerror", (error) => console.log(`[rotation pageerror] ${error.message}`));

  const app = page.frameLocator("iframe#module");
  const canvases = app.locator('[data-testid="pdf-page-canvas"]');

  await test.step("start from the untouched original file", async () => {
    server.resetDocument();
    await page.goto(`${server.origin}/`);
    const frame = await moduleFrame(page);
    await expect(canvases).toHaveCount(2);
    await expect(canvases.first()).toBeVisible();
    await expect.poll(() => canvasIsLandscape(frame, 0)).toBe(false);
    await expect.poll(() => canvasHasInk(frame)).toBe(true);

    // The original file is byte-for-byte the fixture: no earlier test saved
    // a version (only a save writes the file), so the file was never touched.
    const response = await page.request.get(
      `${server.origin}/m/pdf/api/documents/doc-1/content`,
      { headers: { "x-togavsu-context-token": CONTEXT_TOKEN } },
    );
    expect(response.ok()).toBe(true);
    const served = new Uint8Array(await response.body());
    expect(Buffer.compare(Buffer.from(served), Buffer.from(stampedFixture))).toBe(0);
  });

  await test.step("page 2 fails to render while the failure hook is armed", async () => {
    const frame = await moduleFrame(page);
    // Arm the test hook on page 2 (index 1), then rotate page 1 so the
    // preview reloads with the hook live. The hook rides the real render
    // failure path ("This page could not be displayed.").
    await frame.evaluate(() => {
      (window as unknown as { __RAIOPDF_TEST_FAIL_RENDER_PAGE__?: number })
        .__RAIOPDF_TEST_FAIL_RENDER_PAGE__ = 1;
    });
    await app.getByRole("button", { name: "Page 1", exact: true }).click();
    await app.getByRole("button", { name: "Rotate selected pages" }).click();

    // Page 1 renders; page 2 reports the failure; the preview is NOT dead.
    await expect(
      app.getByRole("alert").filter({ hasText: "could not be displayed" }),
    ).toBeVisible();
    await expect(canvases.first()).toBeVisible();
    await expect(canvases).toHaveCount(2);
    await expect.poll(() => canvasHasInk(frame)).toBe(true);
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
    // The selection survived the failure.
    await expect(app.getByRole("button", { name: "Page 1", exact: true }))
      .toHaveAttribute("aria-pressed", "true");
  });

  await test.step("disarming the hook and rotating again brings page 2 back", async () => {
    const frame = await moduleFrame(page);
    await frame.evaluate(() => {
      delete (window as unknown as { __RAIOPDF_TEST_FAIL_RENDER_PAGE__?: number })
        .__RAIOPDF_TEST_FAIL_RENDER_PAGE__;
    });
    await app.getByRole("button", { name: "Rotate selected pages" }).click();

    await expect(canvases.first()).toBeVisible();
    await expect(canvases).toHaveCount(2);
    // Both pages paint again.
    await expect.poll(() => canvasesHaveInk(frame)).toBe(true);
    await expect(app.getByText("Open a PDF to get started")).toHaveCount(0);
  });

  const offending = consoleLines.filter((line) => line.startsWith("pageerror"));
  expect(offending, consoleLines.join("\n")).toEqual([]);
  test.info().annotations.push({ type: "console", description: consoleLines.join("\n") || "(none)" });
});

async function moduleFrame(page: Page): Promise<Frame> {
  await expect.poll(() => page.frames().some((frame) => frame.url().includes("/m/pdf/app/"))).toBe(true);
  return page.frames().find((frame) => frame.url().includes("/m/pdf/app/"))!;
}

async function canvasIsLandscape(frame: Frame, index: number): Promise<boolean> {
  return frame.evaluate((canvasIndex) => {
    const canvas = document.querySelectorAll('[data-testid="pdf-page-canvas"]')[canvasIndex];
    if (!(canvas instanceof HTMLElement)) {
      return false;
    }
    return canvas.clientWidth > canvas.clientHeight;
  }, index);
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

async function canvasesHaveInk(frame: Frame): Promise<boolean> {
  return frame.evaluate(() => {
    const canvases = [...document.querySelectorAll('[data-testid="pdf-page-canvas"]')];
    if (canvases.length === 0) {
      return false;
    }
    return canvases.every((canvas) => {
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
  });
}