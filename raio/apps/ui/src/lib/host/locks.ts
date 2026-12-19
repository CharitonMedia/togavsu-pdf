// Togavsu: new file. `navigator.locks` fallback (PRD section 5 item 5). The
// Web Locks API is missing in some runtimes and refuses requests in an opaque
// origin, so the module build (one frame, one window) uses an in-memory lock.

type LockCallback<T> = () => T | Promise<T>;

const chains = new Map<string, Promise<unknown>>();

/** Runs `run` while holding the named lock, one holder at a time. */
export function withMemoryLock<T>(name: string, run: LockCallback<T>): Promise<T> {
  const previous = chains.get(name) ?? Promise.resolve();
  const result = previous.then(run, run);
  const settled = result.then(() => undefined, () => undefined);
  chains.set(name, settled);
  void settled.then(() => {
    if (chains.get(name) === settled) {
      chains.delete(name);
    }
  });
  return result;
}
