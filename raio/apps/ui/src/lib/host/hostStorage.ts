// Togavsu: new file. Storage for RaioPDF's preferences (PRD section 5 item 5).
// In the module frame (an opaque origin) localStorage and sessionStorage throw,
// so a `HostStorage` with the same `Storage` interface serves every key from
// memory, loaded once from `GET /m/pdf/api/prefs`, and writes through with
// `PUT`/`DELETE /m/pdf/api/prefs/{key}`. The desktop build keeps the browser's
// own storage.

/** Every key RaioPDF stores. */
export const RAIOPDF_STORAGE_KEYS = [
  "raiopdf.exhibit-stamps.v1",
  "raio.caseProfiles.v1",
  "raiopdf.filingPreferences.v1",
  "raiopdf.uiPreferences.v1",
  "raiopdf.productionLastUsedByPrefix.v1",
  "raiopdf:binder-preset:v1",
  "raiopdf.saved-signatures",
  "raiopdf.errorBoundary.reloadAttempts",
] as const;

export interface PrefsBackend {
  putPref(key: string, value: string): Promise<void>;
  deletePref(key: string): Promise<void>;
}

/** A `Storage` held in memory that writes each change through to the module. */
export class HostStorage implements Storage {
  readonly #values: Map<string, string>;
  readonly #backend: PrefsBackend | null;
  readonly #onWriteError: (key: string, error: unknown) => void;
  /** Writes for one key go out in order. */
  readonly #pending = new Map<string, Promise<void>>();

  constructor(
    initial: Record<string, string> | Map<string, string> = {},
    backend: PrefsBackend | null = null,
    onWriteError: (key: string, error: unknown) => void = defaultWriteError,
  ) {
    this.#values = new Map(initial instanceof Map ? initial : Object.entries(initial));
    this.#backend = backend;
    this.#onWriteError = onWriteError;
  }

  get length(): number {
    return this.#values.size;
  }

  key(index: number): string | null {
    return [...this.#values.keys()][index] ?? null;
  }

  getItem(key: string): string | null {
    return this.#values.get(String(key)) ?? null;
  }

  setItem(key: string, value: string): void {
    const name = String(key);
    const text = String(value);
    this.#values.set(name, text);
    this.#write(name, (backend) => backend.putPref(name, text));
  }

  removeItem(key: string): void {
    const name = String(key);
    if (!this.#values.delete(name)) {
      return;
    }
    this.#write(name, (backend) => backend.deletePref(name));
  }

  clear(): void {
    for (const key of [...this.#values.keys()]) {
      this.removeItem(key);
    }
  }

  /** Resolves when every write started so far has settled. */
  async flush(): Promise<void> {
    await Promise.all([...this.#pending.values()]);
  }

  #write(key: string, run: (backend: PrefsBackend) => Promise<void>): void {
    const backend = this.#backend;
    if (!backend) {
      return;
    }
    const previous = this.#pending.get(key) ?? Promise.resolve();
    const next = previous
      .then(() => run(backend))
      .catch((error: unknown) => this.#onWriteError(key, error))
      .finally(() => {
        if (this.#pending.get(key) === next) {
          this.#pending.delete(key);
        }
      });
    this.#pending.set(key, next);
  }

  [name: string]: unknown;
}

function defaultWriteError(key: string, error: unknown): void {
  console.warn(
    `RaioPDF could not save the preference "${key}" to Togavsu: ${
      error instanceof Error ? error.message : String(error)
    }`,
  );
}

let localOverride: Storage | null = null;
let sessionOverride: Storage | null = null;

/** Installs the module's storage; only the togavsu build calls this. */
export function installHostStorage(local: Storage, session: Storage): void {
  localOverride = local;
  sessionOverride = session;
  // Safety net for any code that still reaches for the globals directly. The
  // properties are configurable on Window, so this replaces the throwing
  // getters in the opaque-origin frame.
  for (const [name, storage] of [["localStorage", local], ["sessionStorage", session]] as const) {
    try {
      Object.defineProperty(window, name, { configurable: true, get: () => storage });
    } catch {
      // The call sites use appLocalStorage()/appSessionStorage(), so this is optional.
    }
  }
}

/** The app's localStorage: the module's HostStorage, or the browser's own. */
export function appLocalStorage(): Storage {
  return localOverride ?? window.localStorage;
}

/** The app's sessionStorage: the module's HostStorage, or the browser's own. */
export function appSessionStorage(): Storage {
  return sessionOverride ?? window.sessionStorage;
}

/** Test hook: drop installed storage. */
export function resetHostStorageForTests(): void {
  localOverride = null;
  sessionOverride = null;
}
