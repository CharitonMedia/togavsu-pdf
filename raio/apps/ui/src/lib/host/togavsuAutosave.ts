// Togavsu: new file. Autosave for the module build (docs/contracts/host-api.md,
// Documents, Autosave). The module runs in a sandboxed frame without
// allow-modals, so a `beforeunload` prompt never shows and unsaved work would
// be lost when the frame goes away. Instead the app keeps unsaved work on the
// server: changed page bytes go into the document's working copy
// (`PUT /documents/{id}/working`, no version written) and pending edits go
// into its draft (`PUT /documents/{id}/draft`). Both are sent a short while
// after each change, and again when the page is hidden, with
// `fetch(..., {keepalive: true})` so a small body still arrives while the frame
// closes. Opening the document again brings the work back (`takeRestore`).
//
// A document made in the app (a merge, extracted pages, an OCR result) has no
// workspace document yet: `newCopy` gives it a key, and its first autosave
// stages it as a workspace copy marked unsaved, so the module opens it again
// at startup. A request that fails keeps its work and is tried again, sooner
// or later, until it goes through or newer work replaces it.

import { KEEPALIVE_MAX_BYTES, TogavsuApiError, type TogavsuApi, type WorkspaceDocument } from "./togavsuApi";

/** Draft format version; a draft of another version is not restored. */
export const AUTOSAVE_DRAFT_VERSION = 1;

/** How long after the first unsent change the work is sent. */
export const AUTOSAVE_DELAY_MS = 1500;

/** The first wait before a failed autosave is tried again; it doubles each time. */
export const AUTOSAVE_RETRY_FIRST_MS = 2000;

/** The longest wait between tries of a failed autosave. Tries never stop. */
export const AUTOSAVE_RETRY_MAX_MS = 60_000;

/** Keys of documents made in the app start with this (`newCopy`). */
export const AUTOSAVE_COPY_PREFIX = "copy:";
const COPY_PREFIX = AUTOSAVE_COPY_PREFIX;

/** What the app autosaves for one document. */
export interface AutosaveState {
  /** Pending edits and redaction areas, or null when there are none. */
  draft: unknown;
  /** The document's current bytes when they differ from the working copy, else null. */
  bytes: Uint8Array | null;
  /**
   * The document holds unsaved work even when no bytes or draft are sent (a
   * changed document whose bytes are already on the server, or an op output).
   */
  unsaved?: boolean;
}

/** What opening a document found on the server. */
export interface AutosaveRestore {
  documentId: string;
  /** The working copy holds autosaved bytes (open the document dirty). */
  dirty: boolean;
  /** The autosaved pending edits, or null. */
  draft: unknown;
}

/** What a save wrote: its answer for the app, and the workspace document that now holds the saved file. */
export interface AutosaveSaved<T> {
  result: T;
  documentId: string;
}

export interface TogavsuAutosave {
  /** The latest unsaved work for a document; sent a short while after the first unsent change. */
  update(key: string, state: AutosaveState): void;
  /** Sends every document's pending work now (page hidden). */
  flushAll(options?: { keepalive?: boolean }): Promise<void>;
  /**
   * A key for a document made in the app, with no workspace document yet. Its
   * first update must carry its bytes. `takenFrom` names the documents whose
   * unsaved work it carries on: their autosaved work is removed once this one
   * is saved or discarded. `carriedBy` is a workspace document the copy
   * stands in for (an op output reopened in memory): the work it carried on
   * passes to the copy.
   */
  newCopy(name: string, takenFrom?: readonly string[], carriedBy?: string | null): string;
  /**
   * The document `toKey` now carries on the unsaved work of `fromKey` (an op
   * output opened in its place): that work is removed once `toKey` is saved
   * or discarded.
   */
  carryOver(fromKey: string, toKey: string): void;
  /**
   * The keys of the documents open in tabs. Work another document carries on
   * is never removed from one of these: its own tab holds it.
   */
  setOpenDocuments(keys: readonly string[]): void;
  /** A key from `newCopy`. */
  isCopyKey(key: string): boolean;
  /** The workspace document a key stands for now, or null for a copy not staged yet. */
  documentIdFor(key: string): string | null;
  /**
   * A Save or Save As of a document. Autosave settles first and waits while it
   * runs; `save` gets the workspace document id (null for a copy not staged
   * yet) and answers what it wrote, or null when the person cancelled. After a
   * save the document starts clean; after a failure or a cancel its unsaved
   * work is sent again.
   */
  saving<T>(key: string, save: (documentId: string | null) => Promise<AutosaveSaved<T> | null>): Promise<T | null>;
  /** The person discarded the document's unsaved work: drop it on the server too. */
  discard(key: string): Promise<void>;
  /** Looks for autosaved work when a document is opened, for `takeRestore`. */
  noteOpened(doc: WorkspaceDocument): Promise<void>;
  // Togavsu: claim restored workspace documents until their tab closes.
  claimRecovery(id: string, takeOver: boolean): Promise<void>;
  releaseUnopenedRecovery(id: string): Promise<void>;
  /** The autosaved work found when the document was opened, once. */
  takeRestore(documentId: string): AutosaveRestore | null;
  /** Stops listening for page hide and stops waiting sends (tests). */
  dispose(): void;
}

interface DocAutosave {
  key: string;
  /** The workspace document; null for a copy until it is staged. */
  serverId: string | null;
  /** The name a copy is staged under. */
  name: string;
  copy: boolean;
  pending: AutosaveState | null;
  timer: ReturnType<typeof setTimeout> | null;
  /** The last draft JSON the server holds, or null for none. */
  sentDraft: string | null;
  /** The last bytes put in the working copy. */
  sentBytes: Uint8Array | null;
  /** The server's working copy holds unsaved work (dirty). */
  workingDirty: boolean;
  /** Every request for this document runs after the one before it. */
  chain: Promise<void>;
  /** Failed sends in a row; sets the wait before the next try. */
  failures: number;
  /** A save is running: sends wait for it. */
  saving: boolean;
  /** Work held back while a save runs, sent again if the save doesn't go through. */
  held: AutosaveState | null;
  /** False once discarded: nothing for it is sent or kept again. */
  live: boolean;
  /** Keys whose autosaved work this document carries on. */
  takenFrom: string[];
  /** Sends handed to the chain so far; a failed send is kept only if it was the last. */
  queued: number;
}

export function createTogavsuAutosave(
  api: TogavsuApi,
  options: {
    delayMs?: number;
    retryFirstMs?: number;
    retryMaxMs?: number;
    /** Where page hide is listened for; null for none (tests). */
    target?: { addEventListener: Window["addEventListener"]; removeEventListener: Window["removeEventListener"] } | null;
    visibility?: () => DocumentVisibilityState;
    warn?: (message: string) => void;
  } = {},
): TogavsuAutosave {
  const delayMs = options.delayMs ?? AUTOSAVE_DELAY_MS;
  const retryFirstMs = options.retryFirstMs ?? AUTOSAVE_RETRY_FIRST_MS;
  const retryMaxMs = options.retryMaxMs ?? AUTOSAVE_RETRY_MAX_MS;
  const warn = options.warn ?? ((message: string) => console.warn(message));
  /** Entries by their current key (a workspace document id, or a copy key until it is saved). */
  const docs = new Map<string, DocAutosave>();
  /** Where an earlier key went: a copy to its staged document, a saved document to the one it was saved as. */
  const aliases = new Map<string, string>();
  const restores = new Map<string, AutosaveRestore>();
  /** Workspace documents open in tabs (setOpenDocuments). */
  let openIds = new Set<string>();
  // Togavsu: one opaque coordination ID per frame. Claims don't expire.
  const tabId = globalThis.crypto.randomUUID();
  const claims = new Set<string>();
  async function releaseRecovery(id: string) {
    if (claims.delete(id)) {
      await api.releaseRecovery(id, tabId).catch(() => undefined);
    }
  }
  /** The copy that stands in for a workspace document (an op output reopened in memory). */
  const standIns = new Map<string, string>();
  /** Removals that failed and wait to be tried again. */
  const retryTimers = new Set<ReturnType<typeof setTimeout>>();
  let copyCounter = 0;
  let disposed = false;

  function resolveKey(key: string): string {
    let current = key;
    for (let hops = 0; hops < 32 && !docs.has(current) && aliases.has(current); hops += 1) {
      current = aliases.get(current)!;
    }
    return current;
  }

  function lookup(key: string): DocAutosave | undefined {
    return docs.get(resolveKey(key));
  }

  function entry(documentId: string): DocAutosave {
    let doc = lookup(documentId);
    if (!doc) {
      doc = blank(documentId, documentId, "", false);
      docs.set(documentId, doc);
    }
    return doc;
  }

  function blank(key: string, serverId: string | null, name: string, copy: boolean): DocAutosave {
    return {
      key,
      serverId,
      name,
      copy,
      pending: null,
      timer: null,
      sentDraft: null,
      sentBytes: null,
      workingDirty: false,
      chain: Promise.resolve(),
      failures: 0,
      saving: false,
      held: null,
      live: true,
      takenFrom: [],
      queued: 0,
    };
  }

  function clearTimer(doc: DocAutosave) {
    if (doc.timer) {
      clearTimeout(doc.timer);
      doc.timer = null;
    }
  }

  function schedule(doc: DocAutosave, wait: number) {
    if (doc.timer || disposed) {
      return;
    }
    doc.timer = setTimeout(() => {
      doc.timer = null;
      void send(doc, false);
    }, wait);
  }

  function retryWait(failures: number): number {
    return Math.min(retryFirstMs * 2 ** Math.max(0, failures - 1), retryMaxMs);
  }

  function describe(error: unknown): string {
    // Messages come from the module's error bodies; the token is never in them.
    return error instanceof Error ? error.message : String(error);
  }

  /** Worth trying again by itself: the module could not be reached, was busy, or failed for now. */
  function transient(error: unknown): boolean {
    if (!(error instanceof TogavsuApiError)) {
      return true;
    }
    return error.status === 0 || error.status >= 500 || [408, 409, 423, 425, 429].includes(error.status);
  }

  function send(doc: DocAutosave, keepalive: boolean): Promise<void> {
    clearTimer(doc);
    if (!doc.live || doc.saving) {
      // A save writes the document as it is; what waits is sent once it ends.
      return doc.chain;
    }
    const state = doc.pending;
    doc.pending = null;
    if (!state) {
      return doc.chain;
    }
    doc.queued += 1;
    const order = doc.queued;
    const next = doc.chain
      .then(async () => {
        if (!doc.live) {
          return;
        }
        await deliver(doc, state, keepalive);
        doc.failures = 0;
      })
      .catch((error: unknown) => {
        if (!doc.live || order !== doc.queued) {
          // Discarded, or newer work is already queued behind this one and
          // goes in its place (it keeps itself if it fails too).
          return;
        }
        if (doc.saving) {
          // The save decides: this work comes back only if the save doesn't go through.
          doc.held ??= state;
          return;
        }
        // Keep the work for the next try, unless newer work came in meanwhile.
        doc.pending ??= state;
        doc.failures += 1;
        const again = transient(error);
        if (doc.failures === 1) {
          warn(again
            ? `RaioPDF could not autosave your changes and will keep trying: ${describe(error)}`
            : `RaioPDF could not autosave your changes and will try again with your next change: ${describe(error)}`);
        }
        if (again) {
          schedule(doc, retryWait(doc.failures));
        }
      });
    doc.chain = next;
    return next;
  }

  async function deliver(doc: DocAutosave, state: AutosaveState, keepalive: boolean) {
    if (!doc.serverId) {
      if (!state.bytes) {
        // A copy is staged from its bytes; work without them waits for the next update.
        doc.pending ??= state;
        return;
      }
      const staged = await api.uploadBytes(doc.name || "Document.pdf", state.bytes);
      doc.serverId = staged.id;
      aliases.set(doc.key, staged.id);
      doc.sentBytes = state.bytes;
    }
    const id = doc.serverId;
    // The documents whose work this one carries on go with its draft, so a
    // reload doesn't lose them (only those with a workspace document).
    const carries = carriedIds(doc);
    const value = state.draft === undefined ? null : state.draft;
    const draft = value === null && carries.length === 0 ? null : serializeDraft(value, carries);
    if (state.bytes && state.bytes !== doc.sentBytes) {
      // New bytes with no draft left (the edits went into the bytes): the
      // module drops the draft in the same request, so recovery never finds
      // these bytes beside edits already in them.
      const dropDraft = draft === null && doc.sentDraft !== null;
      await api.putWorking(id, state.bytes, {
        keepalive: keepalive && state.bytes.byteLength < KEEPALIVE_MAX_BYTES,
        dropDraft,
      });
      doc.sentBytes = state.bytes;
      doc.workingDirty = true;
      if (dropDraft) {
        doc.sentDraft = null;
      }
    }
    if (draft !== doc.sentDraft) {
      if (draft === null) {
        await api.deleteDraft(id, { keepalive });
      } else {
        await api.putDraft(id, draft, { keepalive });
      }
      doc.sentDraft = draft;
    }
    // A copy is unsaved work by itself, and so is a changed document whose
    // bytes are already on the server: mark the working copy so the module
    // brings it back.
    if (!doc.workingDirty && (doc.copy || (state.unsaved && doc.sentDraft === null))) {
      await api.markUnsaved(id, { keepalive });
      doc.workingDirty = true;
    }
  }

  /** Removes the work a saved or discarded document carried on, but not from a document open in a tab. */
  function clearCarried(keys: readonly string[]): Promise<void>[] {
    return keys
      .filter((from) => {
        const id = documentIdFor(from);
        return !(id && openIds.has(id)) && !openIds.has(from);
      })
      .map((from) => discard(from));
  }

  function carriedIds(doc: DocAutosave): string[] {
    const ids = doc.takenFrom
      .map((from) => documentIdFor(from))
      .filter((id): id is string => id !== null && id !== doc.serverId);
    return [...new Set(ids)];
  }

  /** Runs a read until it goes through while its failures are passing ones, waiting longer each time. */
  async function readUntilDone<T>(work: () => Promise<T>): Promise<T> {
    for (let failures = 0; ; failures += 1) {
      try {
        return await work();
      } catch (error) {
        if (failures === 0) {
          warn(`RaioPDF could not read your autosaved edits yet: ${describe(error)}`);
        }
        if (disposed || !transient(error)) {
          throw error;
        }
        await new Promise<void>((resolve) => {
          const timer = setTimeout(() => {
            retryTimers.delete(timer);
            resolve();
          }, retryWait(failures + 1));
          retryTimers.add(timer);
        });
      }
    }
  }

  /** Runs a removal until it goes through, waiting longer after each failure. */
  function untilDone(work: () => Promise<void>): Promise<void> {
    return new Promise<void>((resolve) => {
      let failures = 0;
      const attempt = () => {
        work().then(resolve, (error: unknown) => {
          if (error instanceof TogavsuApiError && error.status === 404) {
            // Already gone.
            resolve();
            return;
          }
          failures += 1;
          if (failures === 1) {
            warn(`RaioPDF could not remove autosaved changes yet and will keep trying: ${describe(error)}`);
          }
          if (disposed || !transient(error)) {
            resolve();
            return;
          }
          const timer = setTimeout(() => {
            retryTimers.delete(timer);
            attempt();
          }, retryWait(failures));
          retryTimers.add(timer);
        });
      };
      attempt();
    });
  }

  const visibility = options.visibility
    ?? (() => (typeof document !== "undefined" ? document.visibilityState : "visible"));
  const onHide = () => {
    if (visibility() === "hidden") {
      void flushAll({ keepalive: true });
    }
  };
  const onPageHide = (event: PageTransitionEvent) => {
    void flushAll({ keepalive: true });
    // Togavsu: a page in the back/forward cache still has its open tabs.
    if (!event.persisted) {
      for (const id of claims) void releaseRecovery(id);
    }
  };
  const target = options.target === undefined
    ? (typeof window !== "undefined" ? window : null)
    : options.target;
  const visibilityTarget = typeof document !== "undefined" && options.target === undefined ? document : null;
  target?.addEventListener("pagehide", onPageHide);
  visibilityTarget?.addEventListener("visibilitychange", onHide);

  async function flushAll(flushOptions: { keepalive?: boolean } = {}): Promise<void> {
    await Promise.all([...docs.values()].map((doc) => send(doc, Boolean(flushOptions.keepalive))));
  }

  /** The entry now stands for another workspace document (a copy staged, or a Save As). */
  function rekey(doc: DocAutosave, documentId: string) {
    if (doc.key !== documentId) {
      docs.delete(doc.key);
      aliases.set(doc.key, documentId);
      const other = docs.get(documentId);
      if (other && other !== doc) {
        other.live = false;
        clearTimer(other);
      }
      doc.key = documentId;
      docs.set(documentId, doc);
    }
    doc.serverId = documentId;
    doc.copy = false;
  }

  function documentIdFor(key: string): string | null {
    const resolved = resolveKey(key);
    const doc = docs.get(resolved);
    if (doc) {
      return doc.serverId;
    }
    return resolved.startsWith(COPY_PREFIX) ? null : resolved;
  }

  async function discard(key: string): Promise<void> {
    const doc = lookup(key);
    if (!doc) {
      if (key.startsWith(COPY_PREFIX)) {
        return;
      }
      const id = resolveKey(key);
      restores.delete(id);
      // Nothing known here: ask the module what it holds for the document.
      await untilDone(async () => {
        const found = await api.getDocument(id);
        if (found.file_id === null || found.dirty) {
          await api.closeDocument(id);
        } else if (found.has_draft) {
          await api.deleteDraft(id);
        }
      });
      return;
    }
    doc.live = false;
    clearTimer(doc);
    doc.pending = null;
    doc.held = null;
    docs.delete(doc.key);
    const takenFrom = doc.takenFrom;
    doc.takenFrom = [];
    if (doc.serverId) {
      restores.delete(doc.serverId);
    }
    const removal = doc.chain.then(() =>
      untilDone(async () => {
        const id = doc.serverId;
        if (!id) {
          return;
        }
        if (doc.workingDirty || doc.copy) {
          // The working copy holds the discarded work: close it, so the file
          // opens clean next time (a copy has nothing else to keep).
          await api.closeDocument(id);
        } else if (doc.sentDraft !== null) {
          await api.deleteDraft(id);
        }
        doc.sentDraft = null;
        doc.sentBytes = null;
        doc.workingDirty = false;
      }),
    );
    await Promise.all([removal, ...clearCarried(takenFrom)]);
  }

  return {
    update(key, state) {
      const doc = key.startsWith(COPY_PREFIX) ? lookup(key) : entry(key);
      if (!doc || !doc.live) {
        return;
      }
      doc.pending = state;
      if (doc.saving) {
        return;
      }
      // The first change starts the wait and later ones ride along, so steady
      // re-renders never put the send off. After a failure the wait is the
      // retry's.
      schedule(doc, delayMs);
    },
    flushAll,
    newCopy(name, takenFrom = [], carriedBy = null) {
      copyCounter += 1;
      const key = `${COPY_PREFIX}${copyCounter}`;
      const doc = blank(key, null, name, true);
      const carrier = carriedBy ? lookup(carriedBy) : undefined;
      const carried = carrier ? carrier.takenFrom : [];
      if (carrier) {
        carrier.takenFrom = [];
      }
      if (carriedBy) {
        // Work handed to the output later goes to this copy too.
        standIns.set(carriedBy, key);
      }
      doc.takenFrom = [...new Set([...takenFrom, ...carried])].filter((from) => from !== key);
      docs.set(key, doc);
      return key;
    },
    carryOver(fromKey, toKey) {
      const target = standIns.get(toKey) ?? toKey;
      const to = target.startsWith(COPY_PREFIX) ? lookup(target) : entry(target);
      if (!to || resolveKey(fromKey) === resolveKey(target) || to.takenFrom.includes(fromKey)) {
        return;
      }
      to.takenFrom.push(fromKey);
    },
    setOpenDocuments(keys) {
      const next = new Set(keys.map((key) => documentIdFor(key) ?? key));
      // Togavsu: release only claims that belonged to a committed open tab.
      for (const id of openIds) {
        if (!next.has(id)) void releaseRecovery(id);
      }
      openIds = next;
    },
    isCopyKey(key) {
      return key.startsWith(COPY_PREFIX);
    },
    documentIdFor,
    async saving<T>(key: string, save: (documentId: string | null) => Promise<AutosaveSaved<T> | null>): Promise<T | null> {
      const doc = lookup(key);
      if (!doc) {
        const outcome = await save(documentIdFor(key));
        if (outcome && !key.startsWith(COPY_PREFIX) && outcome.documentId !== resolveKey(key)) {
          aliases.set(resolveKey(key), outcome.documentId);
        }
        return outcome ? outcome.result : null;
      }
      clearTimer(doc);
      doc.saving = true;
      doc.held = doc.pending;
      doc.pending = null;
      await doc.chain;
      const resume = () => {
        doc.saving = false;
        doc.pending ??= doc.held;
        doc.held = null;
        if (doc.pending) {
          schedule(doc, doc.failures > 0 ? retryWait(doc.failures) : delayMs);
        }
      };
      let outcome: AutosaveSaved<T> | null;
      try {
        outcome = await save(doc.serverId);
      } catch (error) {
        resume();
        throw error;
      }
      if (!outcome) {
        resume();
        return null;
      }
      // Saved: the server dropped the draft and the copy is clean. Work held
      // back is older than what was saved.
      doc.saving = false;
      doc.held = null;
      doc.pending = null;
      doc.failures = 0;
      const previous = doc.serverId;
      rekey(doc, outcome.documentId);
      doc.sentDraft = null;
      doc.sentBytes = null;
      doc.workingDirty = false;
      const takenFrom = doc.takenFrom;
      doc.takenFrom = [];
      const leftovers = previous && previous !== outcome.documentId ? [previous] : [];
      // The work they held is saved now; removing it doesn't hold up the save.
      void Promise.all([
        ...leftovers.map((id) => untilDone(() => api.closeDocument(id))),
        ...clearCarried(takenFrom),
      ]);
      return outcome.result;
    },
    discard,
    // Togavsu: after an explicit takeover, a later release from the old tab
    // can't remove the new tab's claim.
    async claimRecovery(id, takeOver) {
      if (!claims.has(id) || takeOver) {
        await api.claimRecovery(id, tabId, takeOver);
        claims.add(id);
      }
    },
    async releaseUnopenedRecovery(id) {
      if (!openIds.has(id)) {
        restores.delete(id);
        await releaseRecovery(id);
      }
    },
    async noteOpened(doc) {
      const dirty = Boolean(doc.dirty);
      if (!dirty && !doc.has_draft) {
        restores.delete(doc.id);
        return;
      }
      let draft: unknown = null;
      let carries: string[] = [];
      if (doc.has_draft) {
        // The draft is read before the document opens: opening without it
        // would let the next autosave or Save replace edits never put back.
        // A read that fails for now is tried again until it goes through; any
        // other failure stops the open, and the draft stays for the next try.
        const found = await readUntilDone(() => api.getDraft(doc.id));
        draft = parseDraft(found?.draft ?? null);
        carries = parseDraftCarries(found?.draft ?? null).filter((id) => id !== doc.id);
      }
      const state = entry(doc.id);
      state.workingDirty = dirty;
      // The work it carried on before the reload is still cleared once it is saved or discarded.
      state.takenFrom = [...new Set([...state.takenFrom, ...carries])];
      state.sentDraft = draft === null && carries.length === 0 ? null : serializeDraft(draft, carries);
      if (draft === null && !dirty) {
        return;
      }
      restores.set(doc.id, { documentId: doc.id, dirty, draft });
    },
    takeRestore(documentId) {
      const found = restores.get(documentId) ?? null;
      restores.delete(documentId);
      return found;
    },
    dispose() {
      disposed = true;
      target?.removeEventListener("pagehide", onPageHide);
      visibilityTarget?.removeEventListener("visibilitychange", onHide);
      for (const doc of docs.values()) {
        clearTimer(doc);
      }
      for (const timer of retryTimers) {
        clearTimeout(timer);
      }
      retryTimers.clear();
    },
  };
}

const BYTES_KEY = "$bytes";

/**
 * JSON for a draft, with `Uint8Array` values (image stamps, signatures) as
 * `{"$bytes": "<base64>"}` and `Set` values as arrays. `carries` lists the
 * workspace documents whose autosaved work this document carries on.
 */
export function serializeDraft(value: unknown, carries: readonly string[] = []): string {
  const envelope = carries.length > 0
    ? { version: AUTOSAVE_DRAFT_VERSION, value, carries: [...carries] }
    : { version: AUTOSAVE_DRAFT_VERSION, value };
  return JSON.stringify(envelope, (_key, entry: unknown) => {
    if (entry instanceof Uint8Array) {
      return { [BYTES_KEY]: bytesToBase64(entry) };
    }
    if (entry instanceof Set) {
      return [...(entry as Set<unknown>)];
    }
    return entry;
  });
}

/** The draft's value from what `serializeDraft` wrote, or null for another version. */
export function parseDraft(stored: unknown): unknown {
  const parsed = typeof stored === "string" ? (JSON.parse(stored) as unknown) : stored;
  if (!parsed || typeof parsed !== "object" || (parsed as { version?: unknown }).version !== AUTOSAVE_DRAFT_VERSION) {
    return null;
  }
  return revive((parsed as { value?: unknown }).value ?? null);
}

/** The workspace documents a draft says its document carries on, from what `serializeDraft` wrote. */
export function parseDraftCarries(stored: unknown): string[] {
  const parsed = typeof stored === "string" ? (JSON.parse(stored) as unknown) : stored;
  if (!parsed || typeof parsed !== "object" || (parsed as { version?: unknown }).version !== AUTOSAVE_DRAFT_VERSION) {
    return [];
  }
  const carries = (parsed as { carries?: unknown }).carries;
  return Array.isArray(carries) ? carries.filter((id): id is string => typeof id === "string" && id.length > 0) : [];
}

function revive(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(revive);
  }
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    const keys = Object.keys(record);
    if (keys.length === 1 && keys[0] === BYTES_KEY && typeof record[BYTES_KEY] === "string") {
      return base64ToBytes(record[BYTES_KEY]);
    }
    const out: Record<string, unknown> = {};
    for (const key of keys) {
      out[key] = revive(record[key]);
    }
    return out;
  }
  return value;
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = "";
  const step = 0x8000;
  for (let offset = 0; offset < bytes.length; offset += step) {
    binary += String.fromCharCode(...bytes.subarray(offset, offset + step));
  }
  return btoa(binary);
}

function base64ToBytes(text: string): Uint8Array {
  const binary = atob(text);
  const out = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) {
    out[index] = binary.charCodeAt(index);
  }
  return out;
}
