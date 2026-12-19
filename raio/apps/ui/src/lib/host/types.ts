// Togavsu: new file. The host layer (PRD section 5 item 1) puts every call the
// UI makes to its runtime behind one interface. The desktop build keeps the
// Tauri shell (tauriHost.ts); the Togavsu module build (`vite --mode togavsu`)
// talks HTTP to the module server (togavsuHost.ts).

import type { InvokeArgs, InvokeOptions } from "@tauri-apps/api/core";

/** Same shape as `@tauri-apps/api/core` `invoke`, including the raw-body form. */
export type HostInvoke = <T>(
  command: string,
  args?: InvokeArgs,
  options?: InvokeOptions,
) => Promise<T>;

/** Same shape as the Tauri event payload the UI's handlers read. */
export interface HostEvent<T> {
  event: string;
  id: number;
  payload: T;
}

export type HostUnlisten = () => void;

/** Same shape as `@tauri-apps/api/event` `listen`. */
export type HostListen = <T>(
  event: string,
  handler: (event: HostEvent<T>) => void,
) => Promise<HostUnlisten>;

/**
 * What the runtime can do. Every feature that used to check
 * `"__TAURI_INTERNALS__" in window` now checks one of these flags.
 */
export interface HostCapabilities {
  /** The large-document lane (`path_op_*`, protect, OCR on disk). */
  readonly pathOps: boolean;
  /** Production set, batch cleanup, filing packet (output package builders). */
  readonly legalBuilders: boolean;
  /** Printing the whole document (native printers on the desktop, a new tab in Togavsu). */
  readonly print: boolean;
  /** Word import and export through Microsoft Word. */
  readonly word: boolean;
  /** New windows, title bar window controls, OS open events and the quit guard. */
  readonly windows: boolean;
  /** Native menu state sync and native menu events. */
  readonly nativeMenus: boolean;
  /** The signed app updater. */
  readonly updater: boolean;
  /** Crash-report prompts and diagnostics export to a file. */
  readonly crashReports: boolean;
  /** The "Open Raio to AI" MCP enable toggle. */
  readonly mcpToggle: boolean;
  /** Adding every PDF in a folder (a matter in Togavsu). */
  readonly folderScan: boolean;
  /** Host-backed files: open/save pickers, grants, ranged reads, drop staging. */
  readonly fileGrants: boolean;
  /** The PDF engine (`engine_start`). */
  readonly engine: boolean;
  /** Diagnostics recording and scrubbing through the host. */
  readonly diagnostics: boolean;
  /** "Show in folder" and "open package folder" in the system file manager. */
  readonly revealInFolder: boolean;
}

export type PrintSource =
  | { documentId: string }
  | { bytes: Uint8Array; name: string }
  // Togavsu: bytes made after the tab opens (a copy with pending annotations
  // flattened); null when there is nothing to print.
  | { prepare: () => Promise<{ bytes: Uint8Array; name: string } | null> };

export type HostKind = "tauri" | "browser" | "togavsu";

export interface Host {
  /** Which runtime this is. Desktop reports "tauri" or "browser" at call time. */
  readonly kind: HostKind;
  readonly capabilities: HostCapabilities;
  readonly invoke: HostInvoke;
  readonly listen: HostListen;
  /** Opens an external link (help links, bug reports, module source). */
  openExternal(url: string): Promise<void>;
  /**
   * Opens the PDF in a new browser tab for the browser's own print dialog
   * (Togavsu, where `window.print()` is blocked). Call it from the click.
   */
  readonly printInNewTab?: (source: PrintSource) => Promise<void>;
  /** Fetch for the engine client when the host needs extra headers (Togavsu). */
  readonly engineFetch?: typeof fetch;
}
