// @vitest-environment jsdom
// Togavsu: new file. Startup of main.tsx when the host has diagnostics on from
// the first line (the desktop Tauri host): installing error logging at module
// load must not read the install flag before it is declared.
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("./App", () => ({ App: () => null }));
vi.mock("./components/AppErrorBoundary", () => ({
  AppErrorBoundary: ({ children }: { children: unknown }) => children,
}));
vi.mock("./icons/RpIcon", () => ({ RpIconSprite: () => null }));
vi.mock("./lib/diagnostics", () => ({ recordDiagnosticEvent: vi.fn() }));
vi.mock("./lib/host", () => ({ hostCapabilities: () => ({ diagnostics: true }) }));
vi.mock("react-dom/client", () => ({ createRoot: () => ({ render: vi.fn() }) }));

describe("main startup with diagnostics on", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("installs error logging at load without a ReferenceError", async () => {
    const root = document.createElement("div");
    root.id = "root";
    document.body.appendChild(root);
    const added = vi.spyOn(window, "addEventListener");

    await expect(import("./main")).resolves.toBeDefined();

    const kinds = added.mock.calls.map(([kind]) => kind);
    expect(kinds.filter((kind) => kind === "error")).toHaveLength(1);
    expect(kinds.filter((kind) => kind === "unhandledrejection")).toHaveLength(1);
    added.mockRestore();
  });
});
