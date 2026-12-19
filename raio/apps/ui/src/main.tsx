import { StrictMode, type ReactNode } from "react"; // Togavsu: ReactNode
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { AppErrorBoundary } from "./components/AppErrorBoundary";
import { RpIconSprite } from "./icons/RpIcon";
import { recordDiagnosticEvent } from "./lib/diagnostics";
// Togavsu: the host layer decides which runtime features exist.
import { hostCapabilities } from "./lib/host";
import "./styles.css";

declare global {
  interface Window {
    __TAURI_INTERNALS__?: unknown;
  }
}

const root = document.getElementById("root");

if (!root) {
  throw new Error("RaioPDF root element was not found.");
}

// Togavsu: the module build installs error logging after its host is ready.
// Declared before the first installLocalErrorLogging() call: a later `let`
// would still be in its temporal dead zone there and throw on the desktop,
// where diagnostics is on from the start.
let errorLoggingInstalled = false;

installLocalErrorLogging();

void mountApp();

// e2e-webdriver builds (Vite `--mode e2e`) load the WebDriver test bridge so
// @wdio/tauri-service can drive the app. `import.meta.env.MODE` is inlined at
// build time, so this branch — and the `@wdio/tauri-plugin` import with it — is
// stripped from every shipped build by dead-code elimination.
async function mountApp(): Promise<void> {
  if (import.meta.env.MODE === "e2e") {
    await import("@wdio/tauri-plugin");
  }

  // Togavsu: the module build (`--mode togavsu`) installs the Togavsu host,
  // loads preferences and starts pdf.js before the first render, and renders
  // the in-app picker beside the app. `MODE` is inlined at build time, so the
  // desktop build drops this branch and its imports.
  let moduleExtras: ReactNode = null;
  if (import.meta.env.MODE === "togavsu") {
    const [{ bootTogavsu }, { TogavsuPickerHost }] = await Promise.all([
      import("./lib/host/togavsuBoot"),
      import("./components/TogavsuPickerDialog"),
    ]);
    const boot = await bootTogavsu();
    installLocalErrorLogging();
    moduleExtras = <TogavsuPickerHost pickers={boot.pickers} api={boot.host.api} />;
  }

  createRoot(root!).render(
    <StrictMode>
      <RpIconSprite />
      {/* Outside App on purpose: a boundary cannot catch a throw from its own
          subtree's parent, and App is where the render work happens. */}
      <AppErrorBoundary>
        <App />
      </AppErrorBoundary>
      {moduleExtras}
    </StrictMode>,
  );
}

function installLocalErrorLogging(): void {
  // Togavsu: gate on the host's diagnostics, not on the Tauri runtime.
  if (!hostCapabilities().diagnostics || errorLoggingInstalled) {
    return;
  }
  errorLoggingInstalled = true;

  window.addEventListener("error", (event) => {
    recordDiagnosticEvent("window.error", event.message || "Uncaught UI error", [
      event.filename ? `file=${event.filename}` : null,
      Number.isFinite(event.lineno) ? `line=${event.lineno}` : null,
      Number.isFinite(event.colno) ? `column=${event.colno}` : null,
      event.error instanceof Error && event.error.stack ? event.error.stack : null,
    ]);
  });

  window.addEventListener("unhandledrejection", (event) => {
    recordDiagnosticEvent("window.unhandledrejection", reasonMessage(event.reason), [
      reasonStack(event.reason),
    ]);
  });
}

function reasonMessage(reason: unknown): string {
  if (reason instanceof Error) {
    return reason.message;
  }
  if (typeof reason === "string") {
    return reason;
  }

  return "Unhandled promise rejection";
}

function reasonStack(reason: unknown): string | null {
  return reason instanceof Error && reason.stack ? reason.stack : null;
}
