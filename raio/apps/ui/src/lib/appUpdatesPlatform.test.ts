// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  detectSystemManagedInstall,
  isUpdaterRuntime,
  resetSystemManagedInstallForTests,
  updatesInstallInBackground,
} from "./appUpdates";

const resourceDir = vi.hoisted(() => ({ value: "/opt/raiopdf/bin" }));
vi.mock("@tauri-apps/api/path", () => ({
  resourceDir: () => Promise.resolve(resourceDir.value),
}));

const originalUserAgent = navigator.userAgent;

function setRuntime(tauri: boolean, userAgent: string): void {
  if (tauri) {
    (window as unknown as Record<string, unknown>).__TAURI_INTERNALS__ = {};
  } else {
    delete (window as unknown as Record<string, unknown>).__TAURI_INTERNALS__;
  }
  Object.defineProperty(window.navigator, "userAgent", { value: userAgent, configurable: true });
}

afterEach(() => {
  setRuntime(false, originalUserAgent);
  resetSystemManagedInstallForTests();
});

const LINUX_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 (KHTML, like Gecko)";

describe("isUpdaterRuntime", () => {
  it("checks for updates in the Windows and macOS desktop apps", () => {
    setRuntime(true, "Mozilla/5.0 (Windows NT 10.0; Win64; x64)");
    expect(isUpdaterRuntime()).toBe(true);
    setRuntime(true, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)");
    expect(isUpdaterRuntime()).toBe(true);
  });

  it("checks for updates on Linux", () => {
    setRuntime(true, LINUX_UA);
    expect(isUpdaterRuntime()).toBe(true);
  });

  it("leaves an /opt install to the system updater", async () => {
    setRuntime(true, LINUX_UA);
    resourceDir.value = "/opt/raiopdf/bin";
    expect(updatesInstallInBackground()).toBe(false);
    await expect(detectSystemManagedInstall()).resolves.toBe(true);
    expect(updatesInstallInBackground()).toBe(true);
  });

  it("installs in the app for a .deb under /usr or an AppImage", async () => {
    setRuntime(true, LINUX_UA);
    resourceDir.value = "/usr/lib/RaioPDF";
    await expect(detectSystemManagedInstall()).resolves.toBe(false);
    expect(updatesInstallInBackground()).toBe(false);
    resetSystemManagedInstallForTests();
    resourceDir.value = "/tmp/.mount_RaioPDabc/usr/lib/RaioPDF";
    await expect(detectSystemManagedInstall()).resolves.toBe(false);
  });

  it("installs in the app on Windows", async () => {
    setRuntime(true, "Mozilla/5.0 (Windows NT 10.0; Win64; x64)");
    await expect(detectSystemManagedInstall()).resolves.toBe(false);
    expect(updatesInstallInBackground()).toBe(false);
  });

  it("stays off in a plain browser", () => {
    setRuntime(false, "Mozilla/5.0 (X11; Linux x86_64)");
    expect(isUpdaterRuntime()).toBe(false);
  });
});
