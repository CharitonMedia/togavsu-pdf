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
    pickers: { pickMatterFiles: async () => null, pickMatter: async () => null, pickSaveTarget: async () => null },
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

  it("keeps Macrify's section and adds the module, Chariton Media and formbook line", () => {
    const openWindow = installModuleHost();
    mount(<AboutMacrifySection />);
    const credit = document.querySelector("[data-testid='togavsu-credit']")!;
    expect(credit.textContent).toContain("Chariton Media");
    expect(credit.textContent).toContain("formbook");
    expect(credit.querySelector("a")?.getAttribute("href")).toBe(TOGAVSU_PDF_SOURCE_URL);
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
