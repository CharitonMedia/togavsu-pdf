// Togavsu: new file. Autosave for the module build (docs/contracts/host-api.md,
// Documents, Autosave). The module runs in a sandboxed frame without
// allow-modals, so a `beforeunload` prompt never shows and unsaved work would
// be lost when the frame goes away. Instead the app keeps unsaved work on the
// server: changed page bytes go into the document's working copy
// (`PUT /documents/{id}/working`, no version written) and pending edits go
// into its draft (`PUT /documents/{id}/draft`). Both are sent a short while
// after each change, and again when the page is hidden, with
// `fetch(..., {keepalive: true})` so a small body still arrives while the frame
// closes. Opening the document again brings the work back (`restoreFor`).

import { KEEPALIVE_MAX_BYTES, type TogavsuApi, type WorkspaceDocument } from "./togavsuApi";

/** Draft format version; a draft of another version is not restored. */
export const AUTOSAVE_DRAFT_VERSION = 1;

/** How long after the first unsent change the work is sent. */
export const AUTOSAVE_DELAY_MS = 1500;

/** What the app autosaves for one document. */
export interface AutosaveState {
  /** Pending edits and redaction areas, or null when there are none. */
  draft: unknown;
  /** The document's current bytes when they differ from the working copy, else null. */
  bytes: Uint8Array | null;
}

/** What opening a document found on the server. */
export interface AutosaveRestore {
  documentId: string;
  /** The working copy holds autosaved bytes (open the document dirty). */
  dirty: boolean;
  /** The autosaved pending edits, or null. */
  draft: unknown;
}

export interface TogavsuAutosave {
  /** The latest unsaved work for a document; sent a short while after the first unsent change. */
  update(documentId: string, state: AutosaveState): void;
  /** Sends every document's pending work now (page hidden). */
  flushAll(options?: { keepalive?: boolean }): Promise<void>;
  /** Waits for a document's autosave to finish before a Save writes it. */
  beforeSave(documentId: string): Promise<void>;
  /** After a Save: the server dropped the draft and the copy is clean. */
  afterSave(documentId: string): void;
  /** The person discarded the document's unsaved work: drop it on the server too. */
  discard(documentId: string): Promise<void>;
  /** Looks for autosaved work when a document is opened, for `takeRestore`. */
  noteOpened(doc: WorkspaceDocument): Promise<void>;
  /** The autosaved work found when the document was opened, once. */
  takeRestore(documentId: string): AutosaveRestore | null;
  /** Stops listening for page hide (tests). */
  dispose(): void;
}

interface DocAutosave {
  pending: AutosaveState | null;
  timer: ReturnType<typeof setTimeout> | null;
  /** The last draft JSON the server holds, or null for none. */
  sentDraft: string | null;
  /** The last bytes put in the working copy. */
  sentBytes: Uint8Array | null;
  /** The server's working copy holds autosaved bytes. */
  workingDirty: boolean;
  /** Every request for this document runs after the one before it. */
  chain: Promise<void>;
}

export function createTogavsuAutosave(
  api: TogavsuApi,
  options: {
    delayMs?: number;
    /** Where page hide is listened for; null for none (tests). */
    target?: { addEventListener: Window["addEventListener"]; removeEventListener: Window["removeEventListener"] } | null;
    visibility?: () => DocumentVisibilityState;
    warn?: (message: string) => void;
  } = {},
): TogavsuAutosave {
  const delayMs = options.delayMs ?? AUTOSAVE_DELAY_MS;
  const warn = options.warn ?? ((message: string) => console.warn(message));
  const docs = new Map<string, DocAutosave>();
  const restores = new Map<string, AutosaveRestore>();

  function entry(documentId: string): DocAutosave {
    let doc = docs.get(documentId);
    if (!doc) {
      doc = { pending: null, timer: null, sentDraft: null, sentBytes: null, workingDirty: false, chain: Promise.resolve() };
      docs.set(documentId, doc);
    }
    return doc;
  }

  function enqueue(doc: DocAutosave, work: () => Promise<void>): Promise<void> {
    const next = doc.chain.then(work).catch((error: unknown) => {
      // Messages come from the module's error bodies; the token is never in them.
      warn(`RaioPDF could not autosave your changes: ${error instanceof Error ? error.message : String(error)}`);
    });
    doc.chain = next;
    return next;
  }

  function send(documentId: string, keepalive: boolean): Promise<void> {
    const doc = entry(documentId);
    if (doc.timer) {
      clearTimeout(doc.timer);
      doc.timer = null;
    }
    const state = doc.pending;
    doc.pending = null;
    if (!state) {
      return doc.chain;
    }
    return enqueue(doc, async () => {
      if (state.bytes && state.bytes !== doc.sentBytes) {
        await api.putWorking(documentId, state.bytes, { keepalive: keepalive && state.bytes.byteLength < KEEPALIVE_MAX_BYTES });
        doc.sentBytes = state.bytes;
        doc.workingDirty = true;
      }
      const draft = state.draft === null || state.draft === undefined ? null : serializeDraft(state.draft);
      if (draft === doc.sentDraft) {
        return;
      }
      if (draft === null) {
        await api.deleteDraft(documentId, { keepalive });
      } else {
        await api.putDraft(documentId, draft, { keepalive });
      }
      doc.sentDraft = draft;
    });
  }

  const visibility = options.visibility
    ?? (() => (typeof document !== "undefined" ? document.visibilityState : "visible"));
  const onHide = () => {
    if (visibility() === "hidden") {
      void flushAll({ keepalive: true });
    }
  };
  const onPageHide = () => {
    void flushAll({ keepalive: true });
  };
  const target = options.target === undefined
    ? (typeof window !== "undefined" ? window : null)
    : options.target;
  const visibilityTarget = typeof document !== "undefined" && options.target === undefined ? document : null;
  target?.addEventListener("pagehide", onPageHide);
  visibilityTarget?.addEventListener("visibilitychange", onHide);

  async function flushAll(flushOptions: { keepalive?: boolean } = {}): Promise<void> {
    await Promise.all([...docs.keys()].map((id) => send(id, Boolean(flushOptions.keepalive))));
  }

  return {
    update(documentId, state) {
      const doc = entry(documentId);
      doc.pending = state;
      // The first change starts the wait and later ones ride along, so steady
      // re-renders never put the send off.
      if (doc.timer) {
        return;
      }
      doc.timer = setTimeout(() => {
        doc.timer = null;
        void send(documentId, false);
      }, delayMs);
    },
    flushAll,
    async beforeSave(documentId) {
      const doc = docs.get(documentId);
      if (!doc) {
        return;
      }
      // A Save writes the document as it is now: what was waiting to be sent is
      // not needed, and what is on its way must land before the Save does.
      if (doc.timer) {
        clearTimeout(doc.timer);
        doc.timer = null;
      }
      doc.pending = null;
      await doc.chain;
    },
    afterSave(documentId) {
      const doc = entry(documentId);
      doc.sentDraft = null;
      doc.workingDirty = false;
    },
    async discard(documentId) {
      const doc = entry(documentId);
      if (doc.timer) {
        clearTimeout(doc.timer);
        doc.timer = null;
      }
      doc.pending = null;
      restores.delete(documentId);
      await enqueue(doc, async () => {
        if (doc.workingDirty) {
          // The working copy holds the discarded bytes: close it, so the file
          // opens clean next time.
          await api.closeDocument(documentId);
        } else if (doc.sentDraft !== null) {
          await api.deleteDraft(documentId);
        }
        doc.sentDraft = null;
        doc.sentBytes = null;
        doc.workingDirty = false;
      });
      docs.delete(documentId);
    },
    async noteOpened(doc) {
      if (!doc.dirty && !doc.has_draft) {
        restores.delete(doc.id);
        return;
      }
      let draft: unknown = null;
      if (doc.has_draft) {
        try {
          const found = await api.getDraft(doc.id);
          draft = parseDraft(found?.draft ?? null);
        } catch (error) {
          warn(`RaioPDF could not read your autosaved edits: ${error instanceof Error ? error.message : String(error)}`);
        }
      }
      const state = entry(doc.id);
      state.workingDirty = Boolean(doc.dirty);
      state.sentDraft = draft === null ? null : serializeDraft(draft);
      if (draft === null && !doc.dirty) {
        return;
      }
      restores.set(doc.id, { documentId: doc.id, dirty: Boolean(doc.dirty), draft });
    },
    takeRestore(documentId) {
      const found = restores.get(documentId) ?? null;
      restores.delete(documentId);
      return found;
    },
    dispose() {
      target?.removeEventListener("pagehide", onPageHide);
      visibilityTarget?.removeEventListener("visibilitychange", onHide);
      for (const doc of docs.values()) {
        if (doc.timer) {
          clearTimeout(doc.timer);
        }
      }
    },
  };
}

const BYTES_KEY = "$bytes";

/**
 * JSON for a draft, with `Uint8Array` values (image stamps, signatures) as
 * `{"$bytes": "<base64>"}` and `Set` values as arrays.
 */
export function serializeDraft(value: unknown): string {
  return JSON.stringify({ version: AUTOSAVE_DRAFT_VERSION, value }, (_key, entry: unknown) => {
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
