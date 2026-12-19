// Togavsu: new file. The desktop host: the Tauri shell exactly as RaioPDF
// calls it. Capabilities are read at call time (tests toggle
// `window.__TAURI_INTERNALS__`), and the Tauri modules are imported lazily at
// call time so `vi.mock("@tauri-apps/api/core")` in tests still applies.

import type { Host, HostCapabilities, HostInvoke, HostListen } from "./types";

export function isTauriWindow(): boolean {
  return typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
}

const tauriInvoke: HostInvoke = async (...callArgs) => {
  const { invoke } = await import("@tauri-apps/api/core");
  // Pass exactly the arguments the call site gave, as the direct call did.
  return (invoke as (...args: unknown[]) => Promise<never>)(...callArgs);
};

const tauriListen: HostListen = async (event, handler) => {
  const { listen } = await import("@tauri-apps/api/event");
  return listen(event, handler);
};

function desktopCapabilities(): HostCapabilities {
  // Every desktop-only feature was gated on the Tauri runtime; keep it that way.
  const tauri = isTauriWindow;
  return {
    get pathOps() { return tauri(); },
    get legalBuilders() { return tauri(); },
    get print() { return tauri(); },
    get word() { return tauri(); },
    get windows() { return tauri(); },
    get nativeMenus() { return tauri(); },
    get updater() { return tauri(); },
    get crashReports() { return tauri(); },
    get mcpToggle() { return tauri(); },
    get folderScan() { return tauri(); },
    get fileGrants() { return tauri(); },
    get engine() { return tauri(); },
    get diagnostics() { return tauri(); },
    get revealInFolder() { return tauri(); },
  };
}

export function createTauriHost(): Host {
  const capabilities = desktopCapabilities();
  return {
    get kind() {
      return isTauriWindow() ? "tauri" : "browser";
    },
    capabilities,
    invoke: tauriInvoke,
    listen: tauriListen,
    async openExternal(url: string) {
      if (isTauriWindow()) {
        const { openUrl } = await import("@tauri-apps/plugin-opener");
        await openUrl(url);
        return;
      }
      window.open(url, "_blank", "noopener,noreferrer");
    },
  };
}
