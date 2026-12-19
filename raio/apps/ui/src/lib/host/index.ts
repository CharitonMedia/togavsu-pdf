// Togavsu: new file. The one place the UI gets its host from. The desktop
// build uses the Tauri host; the module build (`vite --mode togavsu`) installs
// the Togavsu host at startup (togavsuBoot.ts) before the app renders.

import { createTauriHost } from "./tauriHost";
import type { Host, HostCapabilities, HostInvoke, HostListen } from "./types";

export type {
  Host,
  HostCapabilities,
  HostEvent,
  HostInvoke,
  HostListen,
  HostUnlisten,
  PrintSource,
} from "./types";

const desktopHost = createTauriHost();
let currentHost: Host = desktopHost;

export function getHost(): Host {
  return currentHost;
}

/** Installs a host (the module build at startup; tests). */
export function setHost(next: Host | null): void {
  currentHost = next ?? desktopHost;
}

export function hostCapabilities(): HostCapabilities {
  return currentHost.capabilities;
}

export function isTogavsuHost(): boolean {
  return currentHost.kind === "togavsu";
}

/** The host's `invoke`, the drop-in for `import("@tauri-apps/api/core").invoke`. */
export function hostInvoke(): HostInvoke {
  return currentHost.invoke;
}

/** The host's `listen`, the drop-in for `import("@tauri-apps/api/event").listen`. */
export function hostListen(): HostListen {
  return currentHost.listen;
}
