// @vitest-environment jsdom
// Togavsu: new file. The module build's UI: desktop-only menu items hidden,
// the module credit line on the About screen, and the in-app picker.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MenuBar } from "./MenuBar";
import { AboutMacrifySection, TOGAVSU_PDF_SOURCE_URL } from "./AboutMacrifySection";
import { TogavsuPickerHost } from "./TogavsuPickerDialog";
import { setHost } from "../lib/host";
import { createTogavsuHost } from "../lib/host/togavsuHost";
import { createPickerService } from "../lib/host/togavsuPickers";
import type { TogavsuApi } from "../lib/host/togavsuApi";
import { createFakeFetch, jsonResponse } from "../lib/host/fakeModuleApi";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | null = null;
let container: HTMLDivElement | null = null;

function mount(node: React.ReactNode) {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  act(() => {
    root!.render(node);
  });
}

function installModuleHost(openWindow = vi.fn()) {
  setHost(createTogavsuHost({
    contextToken: "t",
    pickers: {
      pickMatterFiles: async () => null,
      pickMatter: async () => null,
      pickSaveTarget: async () => null,
      chooseForNewerVersion: async () => null,
    },
    fetch: async () => new Response("{}"),
    openWindow,
  }));
  return openWindow;
}

afterEach(() => {
  if (root) {
    act(() => root?.unmount());
  }
  container?.remove();
  root = null;
  container = null;
  setHost(null);
});

function menuItems(): string[] {
  const trigger = [...document.querySelectorAll<HTMLButtonElement>("[role='menuitem']")]
    .find((button) => button.textContent === "File")!;
  act(() => {
    trigger.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  });
  return [...document.querySelectorAll("[role='menu'] [role='menuitem']")].map((item) => item.textContent ?? "");
}

describe("module build menu", () => {
  it("keeps RaioPDF's full File menu on the desktop and browser builds", () => {
    mount(<MenuBar hasDocument canUndo={false} onCommand={vi.fn()} onExit={vi.fn()} />);
    const items = menuItems();
    expect(items.some((label) => label.startsWith("Import Word Document"))).toBe(true);
    expect(items).toContain("Exit");
    expect(items).toContain("Open Raio to AI...");
    expect(items).toContain("Export Diagnostics...");
  });

  it("hides Word, new windows, diagnostics export, the MCP toggle and Exit in the module", () => {
    installModuleHost();
    mount(<MenuBar hasDocument canUndo={false} onCommand={vi.fn()} onExit={vi.fn()} />);
    const items = menuItems();
    expect(items.some((label) => label.includes("Word"))).toBe(false);
    expect(items).not.toContain("Open in New Window...");
    expect(items).not.toContain("Exit");
    expect(items).not.toContain("Open Raio to AI...");
    expect(items).not.toContain("Export Diagnostics...");
    expect(items).toEqual(expect.arrayContaining(["Open...", "Save", "Save As...", "Print...", "About Macrify..."]));
  });
});

describe("About screen", () => {
  it("shows no module line on the desktop", () => {
    mount(<AboutMacrifySection />);
    expect(document.querySelector("[data-testid='togavsu-credit']")).toBeNull();
    expect(document.body.textContent).toContain("Macrify");
  });

  // Togavsu: MOD-PDF-17 requires working credit links in the module's About screen.
  it("MOD-PDF-17 credits RaioPDF, its fork and formbook on the About screen", () => {
    const openWindow = installModuleHost();
    mount(<AboutMacrifySection />);
    const credit = document.querySelector("[data-testid='togavsu-credit']")!;
    expect(credit.textContent).toContain("Chariton Media");
    expect(credit.textContent).toContain("formbook");
    expect(Array.from(credit.querySelectorAll("a"), (link) => link.href)).toEqual([
      "https://github.com/Macrify-LLC/raiopdf",
      "https://github.com/CharitonMedia/raiopdf",
      "https://github.com/davidawad/formbook",
      TOGAVSU_PDF_SOURCE_URL,
    ]);
    expect(document.body.textContent).toContain("See what Macrify builds");
    const licenses = [...document.querySelectorAll("button")].find((button) => button.textContent === "Open source licenses")!;
    act(() => {
      licenses.click();
    });
    return vi.waitFor(() => expect(openWindow).toHaveBeenCalledWith(TOGAVSU_PDF_SOURCE_URL));
  });
});

describe("Togavsu picker", () => {
  const matter = { id: "m-1", number: "2026-0001", name: "Sample v. Placeholder" };
  const file = {
    file_id: "f-1",
    version_id: "v-1",
    name: "Complaint.pdf",
    size: 2048,
    attorney_only: true,
    updated_at: "2026-12-18T00:00:00Z",
  };
  const api = {
    listMatters: vi.fn(async () => [matter]),
    listMatterFiles: vi.fn(async () => [file]),
  } as unknown as TogavsuApi;

  async function settle() {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }

  function clickText(text: string) {
    const button = [...document.querySelectorAll("button")].find((entry) => entry.textContent?.includes(text));
    if (!button) {
      throw new Error(`no button ${text}`);
    }
    act(() => {
      button.click();
    });
  }

  it("lists matters and their PDFs and resolves the picked file", async () => {
    const service = createPickerService();
    mount(<TogavsuPickerHost pickers={service} api={api} />);
    const picked = service.pickMatterFiles({ title: "Open a PDF", multiple: false });
    await settle();
    clickText("2026-0001 Sample v. Placeholder");
    await settle();
    expect(document.body.textContent).toContain("attorney only");
    clickText("Complaint.pdf");
    clickText("Open");
    await expect(picked).resolves.toEqual([{ matter, file }]);
    await settle();
    expect(document.querySelector("[data-testid='togavsu-picker']")).toBeNull();
  });

  it("lists a prior production package for Continue from prior production", async () => {
    // A server that honors the documented `type=pdf` filter.
    const files = [
      file,
      { ...file, file_id: "f-zip", version_id: "v-zip", name: "Production 0001.zip" },
      { ...file, file_id: "f-json", version_id: "v-json", name: "manifest.json" },
    ];
    const fake = createFakeFetch({
      "GET /m/pdf/api/matters": () => jsonResponse([matter]),
      "GET /m/pdf/api/matters/m-1/files": (request) => {
        const type = new URL(request.url, "http://module.test/").searchParams.get("type");
        return jsonResponse(type === "pdf" ? files.filter((entry) => entry.name.endsWith(".pdf")) : files);
      },
      "POST /m/pdf/api/host/read_production_continuation": () => jsonResponse({ nextNumber: 12 }),
    });
    const service = createPickerService();
    const host = createTogavsuHost({ contextToken: "t", pickers: service, fetch: fake.fetch });
    mount(<TogavsuPickerHost pickers={service} api={host.api} />);

    const target = host.invoke<{ grant: string }>("pick_output_directory");
    await settle();
    clickText("2026-0001 Sample v. Placeholder");
    clickText("Choose");
    const { grant } = (await target)!;

    const continuation = host.invoke("read_production_continuation", { directoryGrant: grant });
    await settle();
    clickText("2026-0001 Sample v. Placeholder");
    await settle();
    expect(document.body.textContent).toContain("Production 0001.zip");
    expect(document.body.textContent).toContain("manifest.json");
    expect(document.body.textContent).not.toContain("Complaint.pdf");
    clickText("Production 0001.zip");
    clickText("Open");
    await expect(continuation).resolves.toEqual({ nextNumber: 12 });
  });

  it("says who saved a newer version and offers to keep both, save on top or cancel", async () => {
    const newer = { version_id: "v-2", number: 2, saved_at: "2026-12-29T16:14:00Z", saved_by_name: "Riley Placeholder" };
    const service = createPickerService();
    mount(<TogavsuPickerHost pickers={service} api={api} />);
    for (const [label, expected] of [["Save as a new file", "saveAsNew"], ["Save on top", "saveOnTop"], ["Cancel", null]] as const) {
      const choice = service.chooseForNewerVersion({ fileName: "Complaint.pdf", newer });
      await settle();
      expect(document.body.textContent).toContain("Riley Placeholder saved a newer version of Complaint.pdf on ");
      expect(document.body.textContent).toContain("Your changes aren't saved yet.");
      clickText(label);
      await expect(choice).resolves.toBe(expected);
      await settle();
      expect(document.querySelector("[data-testid='togavsu-newer-version']")).toBeNull();
    }
    // A version whose saver or time isn't known still reads as a sentence.
    void service.chooseForNewerVersion({ fileName: "Complaint.pdf", newer: { ...newer, saved_at: "", saved_by_name: "" } });
    await settle();
    expect(document.body.textContent).toContain("Someone saved a newer version of Complaint.pdf. Your changes");
  });

  function typeInto(input: HTMLInputElement, text: string) {
    const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    for (const character of text) {
      act(() => {
        setValue.call(input, input.value + character);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    }
  }

  it("keeps focus in the search and file name fields while the user types", async () => {
    const service = createPickerService();
    mount(<TogavsuPickerHost pickers={service} api={api} />);
    void service.pickSaveTarget({ title: "Save to a matter", suggestedName: "Brief" });
    await settle();

    const search = document.querySelector<HTMLInputElement>("input[type='search']")!;
    act(() => search.focus());
    typeInto(search, "2026");
    await settle();
    expect(search.value).toBe("2026");
    expect(document.activeElement).toBe(search);

    const fileName = [...document.querySelectorAll<HTMLInputElement>("input")].find((input) => input.type !== "search")!;
    act(() => fileName.focus());
    typeInto(fileName, " v2");
    await settle();
    expect(fileName.value).toBe("Brief v2");
    expect(document.activeElement).toBe(fileName);
    clickText("Cancel");
  });

  it("asks for a matter and a file name to save to, and resolves null on cancel", async () => {
    const service = createPickerService();
    mount(<TogavsuPickerHost pickers={service} api={api} />);
    const target = service.pickSaveTarget({ title: "Save to a matter", suggestedName: "Brief" });
    await settle();
    clickText("2026-0001 Sample v. Placeholder");
    clickText("Save");
    await expect(target).resolves.toEqual({ matter, name: "Brief.pdf" });

    const cancelled = service.pickMatter({ title: "Pick the matter for outputs" });
    await settle();
    clickText("Cancel");
    await expect(cancelled).resolves.toBeNull();
  });
});
