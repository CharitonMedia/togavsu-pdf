// Togavsu: new file. What App.tsx needs for autosave in the module build:
// which workspace document a tab stands for, the draft it autosaves, and the
// editing state a restored draft puts back (lib/host/togavsuAutosave.ts).

import type { PdfFormFieldValue } from "@raiopdf/engine-api";
import { newEditId, type EditingDocumentSnapshot } from "../../hooks/useEditing";
import type { PendingEdit } from "../edits";
import { getHost } from "./index";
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
