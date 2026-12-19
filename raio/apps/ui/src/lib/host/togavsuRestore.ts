// Togavsu: new file. What App.tsx needs for autosave in the module build:
// which workspace document a tab stands for, the draft it autosaves, and the
// editing state a restored draft puts back (lib/host/togavsuAutosave.ts).

import type { PdfFormFieldValue } from "@raiopdf/engine-api";
import { newEditId, type EditingDocumentSnapshot } from "../../hooks/useEditing";
import type { PendingEdit } from "../edits";
import { getHost } from "./index";
import { AUTOSAVE_COPY_PREFIX, type TogavsuAutosave } from "./togavsuAutosave";
import type { TogavsuHost } from "./togavsuHost";

/** The Togavsu host, or null in the desktop and browser builds. */
export function togavsuHostOrNull(): TogavsuHost | null {
  const host = getHost();
  return host.kind === "togavsu" ? (host as TogavsuHost) : null;
}

/**
 * The workspace document id a tab stands for: the grant of a streamed
 * document, or the file grant (`filePath`) of one held in memory.
 */
export function autosaveDocumentId(document: {
  source: { kind: string; grant?: string } | null;
  filePath: string | null;
}): string | null {
  if (!document.source) {
    return null;
  }
  if (document.source.kind === "rangeGrant" && typeof document.source.grant === "string") {
    return document.source.grant;
  }
  return document.source.kind === "memory" ? document.filePath : null;
}

/**
 * The key a document's unsaved work autosaves under. A document backed by a
 * workspace document uses its id. A document made in the app (a merge,
 * extracted pages, an OCR result: held in memory with no file to save back
 * to) gets a copy of its own, which carries on the work of the document it
 * was made from, so that work is cleared once the new one is saved or
 * discarded. Save never writes the source, so the copy is kept apart from
 * `filePath`.
 */
export function resolveAutosaveKey(
  autosave: Pick<TogavsuAutosave, "newCopy" | "isCopyKey">,
  document: {
    source: { kind: string; grant?: string } | null;
    filePath: string | null;
    fileName: string | null;
    autosaveKey?: string | null | undefined;
    /** The op output a document reopened in memory stands in for. */
    tempBackingGrant?: string | null | undefined;
  },
): string | null {
  if (!document.source) {
    return null;
  }
  const id = autosaveDocumentId(document);
  const recorded = document.autosaveKey ?? null;
  if (id) {
    return id;
  }
  if (document.source.kind !== "memory") {
    return null;
  }
  if (recorded && autosave.isCopyKey(recorded)) {
    // Later edits of the same document, staged or not yet.
    return recorded;
  }
  return autosave.newCopy(document.fileName ?? "Document.pdf", recorded ? [recorded] : [], document.tempBackingGrant ?? null);
}

/**
 * The key a document's autosaved work is under now, for Save As and Discard:
 * its workspace document, or its copy. Null when it has neither yet.
 */
export function currentAutosaveKey(document: {
  source: { kind: string; grant?: string } | null;
  filePath: string | null;
  autosaveKey?: string | null | undefined;
}): string | null {
  const id = autosaveDocumentId(document);
  if (id) {
    return id;
  }
  const recorded = document.autosaveKey ?? null;
  return recorded && recorded.startsWith(AUTOSAVE_COPY_PREFIX) ? recorded : null;
}

/**
 * The tab that already shows a workspace document. The module answers a file
 * opened again while it holds unsaved work with the same document, and two
 * tabs on one document would overwrite each other's autosaved work.
 */
export function tabShowingDocument<Tab extends {
  document: { source: { kind: string; grant?: string } | null; filePath: string | null };
}>(tabs: readonly Tab[], documentId: string | null): Tab | null {
  if (!documentId) {
    return null;
  }
  return tabs.find((tab) => autosaveDocumentId(tab.document) === documentId) ?? null;
}

/** The draft autosave keeps for a document. */
export interface AutosaveDraft<Redaction = unknown> {
  editing: {
    pendingEdits: readonly PendingEdit[];
    importedAnnotIds: readonly string[];
    formValues: Readonly<Record<string, PdfFormFieldValue>>;
  };
  pendingRedactions: readonly Redaction[];
}

export function autosaveDraftFrom<Redaction>(
  editing: EditingDocumentSnapshot,
  pendingRedactions: readonly Redaction[],
): AutosaveDraft<Redaction> {
  return {
    editing: {
      pendingEdits: editing.pendingEdits,
      importedAnnotIds: [...editing.importedAnnotIds],
      formValues: editing.formValues,
    },
    pendingRedactions,
  };
}

/**
 * The editing state a restored draft puts back, or null when the draft isn't
 * one autosave wrote. Pending edits get new ids, so they never clash with the
 * ids this page hands out next.
 */
export function editingFromDraft<Redaction>(
  draft: unknown,
): { editing: EditingDocumentSnapshot; pendingRedactions: Redaction[] } | null {
  if (!draft || typeof draft !== "object") {
    return null;
  }
  const { editing, pendingRedactions } = draft as Partial<AutosaveDraft<Redaction>>;
  if (!editing || typeof editing !== "object" || !Array.isArray(editing.pendingEdits)) {
    return null;
  }
  const pendingEdits = editing.pendingEdits
    .filter((edit): edit is PendingEdit => Boolean(edit) && typeof edit === "object" && typeof (edit as { kind?: unknown }).kind === "string")
    .map((edit) => ({ ...edit, id: newEditId() }) as PendingEdit);
  const importedAnnotIds = new Set(
    (Array.isArray(editing.importedAnnotIds) ? editing.importedAnnotIds : []).filter(
      (id): id is string => typeof id === "string",
    ),
  );
  const formValues = editing.formValues && typeof editing.formValues === "object" && !Array.isArray(editing.formValues)
    ? { ...editing.formValues }
    : {};
  return {
    editing: { pendingEdits, importedAnnotIds, formValues },
    pendingRedactions: Array.isArray(pendingRedactions) ? [...pendingRedactions] : [],
  };
}
