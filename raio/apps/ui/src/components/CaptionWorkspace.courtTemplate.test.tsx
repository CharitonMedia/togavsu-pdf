// @vitest-environment jsdom
// Togavsu: the Case Caption tool's Court template choice (formbook), shown only when the host offers it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DocumentFileInput, DocumentState } from "../hooks/useDocument";
import { setCourtTemplateTransport, type CourtTemplateRenderRequest } from "../lib/courtTemplates";

const mocks = vi.hoisted(() => ({
  generateCaptionPdf: vi.fn(async () => new Uint8Array([37, 80, 68, 70])),
  saveCaptionPdf: vi.fn(async () => ({ name: "caption.pdf", path: "caption-grant" })),
  saveCourtTemplatePdf: vi.fn(async (_bytes: Uint8Array, name: string) => ({ name, path: "template-grant" })),
}));

vi.mock("../lib/captionPreview", () => ({ generateCaptionPdf: mocks.generateCaptionPdf }));
vi.mock("../lib/captionActions", () => ({
  saveCaptionPdf: mocks.saveCaptionPdf,
  saveCourtTemplatePdf: mocks.saveCourtTemplatePdf,
}));
vi.mock("./PdfMiniThumb", () => ({
  PdfMiniThumb: ({ label, bytes }: { label: string; bytes: Uint8Array | null }) => (
    <div data-testid="pdf-mini-thumb" data-bytes={bytes ? bytes.length : 0}>{label}</div>
  ),
}));

import { CaptionWorkspace } from "./CaptionWorkspace";

vi.hoisted(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

const MO_SUPREME = "eighth-circuit/missouri/state/supreme-court";
const TEMPLATE_BYTES = new Uint8Array([37, 80, 68, 70, 45, 49]);

describe("CaptionWorkspace court templates", () => {
  let root: Root | null = null;
  let host: HTMLDivElement | null = null;
  let renderRequests: CourtTemplateRenderRequest[] = [];

  beforeEach(() => {
    mocks.generateCaptionPdf.mockClear();
    mocks.saveCaptionPdf.mockClear();
    mocks.saveCourtTemplatePdf.mockClear();
    window.localStorage.clear();
    renderRequests = [];
  });

  afterEach(() => {
    if (root) {
      act(() => root?.unmount());
    }
    host?.remove();
    root = null;
    host = null;
    setCourtTemplateTransport(null);
  });

  it("hides the Court template choice when the host offers no templates (desktop build)", async () => {
    await renderWorkspace();
    expect(host?.textContent).not.toContain("Court template");
    expect(host?.textContent).not.toContain("formbook");
  });

  it("lists formbook courts with the not-reviewed notice and credit, and saves a rendered caption", async () => {
    installTransport();
    await renderWorkspace();

    expect(host?.textContent).toContain("Court template");
    expect(host?.textContent).toContain("machine-checked, not reviewed by a lawyer");
    const credit = host!.querySelector<HTMLAnchorElement>(".caption-template__credit a");
    expect(credit?.href).toBe("https://github.com/davidawad/formbook");
    expect(host?.textContent).toContain("formbook by David Awad");

    await fillValidCaption();
    await select(selectByLabel("Court template"), MO_SUPREME);
    // The reply brief's cover needs fields the caption form doesn't collect, so it isn't offered.
    expect(optionTexts(selectByLabel("Document type"))).toEqual(["Motion brief"]);

    await click(buttonByText("Save as PDF"));

    expect(renderRequests).toEqual([{
      court: MO_SUPREME,
      doctype: "motion-brief",
      part: "caption",
      fields: expect.objectContaining({
        court_line: "IN THE SUPREME COURT OF MISSOURI",
        title: "Motion to Set a Hearing",
        // The empty Defendant block is left out, so the one party ends with a period.
        caption: [{ names: ["AVERY SAMPLE"], designation: "Plaintiff." }],
      }),
    }]);
    expect(mocks.saveCourtTemplatePdf).toHaveBeenCalledWith(TEMPLATE_BYTES, "2026-0001 Caption.pdf");
    expect(mocks.saveCaptionPdf).not.toHaveBeenCalled();
    expect(host?.textContent).toContain("Saved 2026-0001 Caption.pdf.");
  });

  it("asks for the case number and signature block a court template needs before it renders", async () => {
    installTransport();
    await renderWorkspace();
    await fillValidCaption({ templateFields: false });

    // RaioPDF's own caption styles render without them.
    expect(buttonByText("Save as PDF").disabled).toBe(false);

    await select(selectByLabel("Court template"), MO_SUPREME);
    expect(host?.textContent).toContain("This court template needs a case number.");
    expect(buttonByText("Save as PDF").disabled).toBe(true);
    expect(buttonByText("Preview template").disabled).toBe(true);
    // A case profile can still be saved.
    expect(buttonByText("Save profile").disabled).toBe(false);

    await change(inputByLabel("Case number"), "2026-0001");
    expect(host?.textContent).toContain("This court template needs a signature block.");
    expect(buttonByText("Save as PDF").disabled).toBe(true);

    await changeText(textareaByLabel("Signature block lines"), "/s/ Jordan Testwell");
    expect(host?.textContent).not.toContain("This court template needs");
    await click(buttonByText("Save as PDF"));
    expect(renderRequests).toHaveLength(1);
    expect(renderRequests[0]!.fields).toMatchObject({ case_number: "2026-0001", signature: [["/s/ Jordan Testwell"]] });
  });

  it("prepends the rendered cover page to the open document", async () => {
    installTransport();
    const onPrependCaption = vi.fn(async (_file: DocumentFileInput, _index: number) => true);
    await renderWorkspace(onPrependCaption);
    await fillValidCaption();
    await select(selectByLabel("Court template"), MO_SUPREME);
    await select(selectByLabel("Page"), "cover");

    await click(buttonByText("Prepend to current PDF"));

    expect(renderRequests[0]?.part).toBe("cover");
    expect(onPrependCaption).toHaveBeenCalledWith(
      { bytes: TEMPLATE_BYTES, name: "2026-0001 Cover.pdf", path: null },
      0,
    );
  });

  it("shows Typst's error in plain words when a template fails to render", async () => {
    installTransport(new Error("error: unknown variable: case_number"));
    await renderWorkspace();
    await fillValidCaption();
    await select(selectByLabel("Court template"), MO_SUPREME);

    await click(buttonByText("Preview template"));

    expect(host?.textContent).toContain("The court template could not be rendered: error: unknown variable: case_number");
  });

  it("drops a template preview whose caption changed while it rendered", async () => {
    let finish: (() => void) | null = null;
    setCourtTemplateTransport({
      listTemplates: async () => [
        { court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief", "reply-brief"], fields: [] },
      ],
      renderTemplate: (request) => {
        renderRequests.push(request);
        return new Promise((resolve) => {
          finish = () => resolve({ documentId: "0193f0a0-0000-7000-8000-000000000003", name: "ignored.pdf", bytes: TEMPLATE_BYTES });
        });
      },
    });
    await renderWorkspace();
    await fillValidCaption();
    await select(selectByLabel("Court template"), MO_SUPREME);
    const thumb = () => [...host!.querySelectorAll<HTMLElement>("[data-testid='pdf-mini-thumb']")]
      .find((element) => element.textContent === "Court template preview")!;

    // The page changes while the first render is out.
    await click(buttonByText("Preview template"));
    await select(selectByLabel("Page"), "cover");
    await act(async () => {
      finish?.();
      for (let index = 0; index < 6; index += 1) await Promise.resolve();
    });
    expect(thumb().dataset.bytes).toBe("0");
    expect(host?.textContent).toContain("The caption changed while it rendered. Preview it again.");

    // A render whose inputs stayed the same is shown.
    await click(buttonByText("Preview template"));
    await act(async () => {
      finish?.();
      for (let index = 0; index < 6; index += 1) await Promise.resolve();
    });
    expect(renderRequests.map((request) => request.part)).toEqual(["caption", "cover"]);
    expect(thumb().dataset.bytes).toBe(String(TEMPLATE_BYTES.length));
    expect(host?.textContent).toContain("Court template rendered.");
  });

  function installTransport(failure?: Error) {
    setCourtTemplateTransport({
      listTemplates: async () => [
        { court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief", "reply-brief"], fields: [] },
      ],
      renderTemplate: async (request) => {
        renderRequests.push(request);
        if (failure) throw failure;
        return { documentId: "0193f0a0-0000-7000-8000-000000000002", name: "ignored.pdf", bytes: TEMPLATE_BYTES };
      },
    });
  }

  async function renderWorkspace(onPrependCaption = vi.fn(async (_file: DocumentFileInput, _index: number) => true)) {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);

    await act(async () => {
      root?.render(
        <CaptionWorkspace document={memoryDocument()} onPrependCaption={onPrependCaption} onCancel={() => undefined} />,
      );
      await Promise.resolve();
      await Promise.resolve();
    });
  }

  async function fillValidCaption({ templateFields = true } = {}) {
    await change(inputByLabel("Court name"), "IN THE SUPREME COURT OF MISSOURI");
    await change(inputByLabel("Document title"), "Motion to Set a Hearing");
    await change(inputByLabel("Name 1"), "AVERY SAMPLE");
    if (templateFields) {
      await change(inputByLabel("Case number"), "2026-0001");
      await changeText(textareaByLabel("Signature block lines"), "/s/ Jordan Testwell\nExample Law LLC");
    }
  }

  function textareaByLabel(text: string): HTMLTextAreaElement {
    const label = [...host!.querySelectorAll("label")].find((candidate) => candidate.textContent?.includes(text));
    const textarea = label?.querySelector("textarea");
    if (!textarea) throw new Error(`Textarea not found: ${text}`);
    return textarea;
  }

  async function changeText(textarea: HTMLTextAreaElement, value: string) {
    await act(async () => {
      Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value")!.set!.call(textarea, value);
      textarea.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  function inputByLabel(text: string): HTMLInputElement {
    const label = [...host!.querySelectorAll("label")].find((candidate) => candidate.textContent?.includes(text));
    const input = label?.querySelector("input");
    if (!input) throw new Error(`Input not found: ${text}`);
    return input;
  }

  function selectByLabel(text: string): HTMLSelectElement {
    const label = [...host!.querySelectorAll("label")]
      .find((candidate) => candidate.querySelector("span")?.textContent === text);
    const element = label?.querySelector("select");
    if (!element) throw new Error(`Select not found: ${text}`);
    return element;
  }

  function optionTexts(element: HTMLSelectElement): string[] {
    return [...element.options].map((option) => option.textContent ?? "");
  }

  function buttonByText(text: string): HTMLButtonElement {
    const button = [...host!.querySelectorAll("button")].find((candidate) => candidate.textContent?.includes(text));
    if (!button) throw new Error(`Button not found: ${text}`);
    return button;
  }

  async function change(input: HTMLInputElement, value: string) {
    await act(async () => {
      Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  async function select(element: HTMLSelectElement, value: string) {
    await act(async () => {
      Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, "value")!.set!.call(element, value);
      element.dispatchEvent(new Event("change", { bubbles: true }));
    });
  }

  async function click(button: HTMLButtonElement) {
    await act(async () => {
      button.click();
      for (let index = 0; index < 6; index += 1) {
        await Promise.resolve();
      }
    });
  }
});

function memoryDocument(): DocumentState {
  const bytes = new Uint8Array([37, 80, 68, 70]);

  return {
    bytes,
    source: { kind: "memory", bytes },
    generation: 1,
    engineHandle: null,
    pageCount: 2,
    currentPage: 1,
    zoom: 1,
    dirty: false,
    fitWidth: false,
    fileName: "Sample v Placeholder motion.pdf",
    filePath: null,
    fileSizeBytes: bytes.byteLength,
    hasTextLayer: true,
    textLayerCoverage: null,
    pageSizeInches: null,
    outline: null,
    outlineStatus: null,
    signatureInvalidationNotice: null,
    protectionSource: null,
    protectionFacts: null,
    protectedSourceGrant: null,
    tempBackingGrant: null,
    error: null,
  };
}
