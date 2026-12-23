// Togavsu: new file. What a restored autosave draft puts back into the editor.
import { describe, expect, it, vi } from "vitest";
import { newEditId } from "../../hooks/useEditing";
import {
  autosaveDocumentId,
  autosaveDraftFrom,
  currentAutosaveKey,
  editingFromDraft,
  resolveAutosaveKey,
  tabShowingDocument,
} from "./togavsuRestore";

describe("togavsu autosave restore", () => {
  it("names the workspace document a tab stands for", () => {
    expect(autosaveDocumentId({ source: { kind: "memory" }, filePath: "doc-1" })).toBe("doc-1");
    expect(autosaveDocumentId({ source: { kind: "rangeGrant", grant: "doc-2" }, filePath: null })).toBe("doc-2");
    expect(autosaveDocumentId({ source: null, filePath: "doc-1" })).toBeNull();
    expect(autosaveDocumentId({ source: { kind: "rangeFile" }, filePath: null })).toBeNull();
  });

  it("gives a document made in the app an autosave copy of its own, apart from its Save destination", () => {
    let counter = 0;
    const autosave = {
      newCopy: vi.fn((_name: string, _takenFrom?: readonly string[], _carriedBy?: string | null) => `copy:${++counter}`),
      isCopyKey: (key: string) => key.startsWith("copy:"),
    };
    const memory = { kind: "memory" };
    // Backed by a workspace document: its id.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: "doc-1", fileName: "Motion.pdf" })).toBe("doc-1");
    // A merge cleared filePath so Save can't overwrite the source: a new copy
    // that carries on the source's work.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: null, fileName: "Merged.pdf", autosaveKey: "doc-1" })).toBe("copy:1");
    expect(autosave.newCopy).toHaveBeenLastCalledWith("Merged.pdf", ["doc-1"], null);
    // Later edits of that document keep its copy.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: null, fileName: "Merged.pdf", autosaveKey: "copy:1" })).toBe("copy:1");
    // An OCR result or Word import opened with no file: a copy with nothing to carry on.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: null, fileName: "Scan.pdf" })).toBe("copy:2");
    expect(autosave.newCopy).toHaveBeenLastCalledWith("Scan.pdf", [], null);
    // Once saved, the document's own id again.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: "copy-doc", fileName: "Merged.pdf", autosaveKey: "copy:1" })).toBe("copy-doc");
    // A streamed document is always backed by its grant; a browser file has nothing to autosave to.
    expect(resolveAutosaveKey(autosave, { source: { kind: "rangeGrant", grant: "doc-3" }, filePath: null, fileName: null })).toBe("doc-3");
    expect(resolveAutosaveKey(autosave, { source: { kind: "rangeFile" }, filePath: null, fileName: null })).toBeNull();
    expect(resolveAutosaveKey(autosave, { source: null, filePath: null, fileName: null })).toBeNull();
    // An op output reopened in memory: the copy stands in for the output grant.
    expect(resolveAutosaveKey(autosave, { source: memory, filePath: null, fileName: "Edited.pdf", tempBackingGrant: "out-1" })).toBe("copy:3");
    expect(autosave.newCopy).toHaveBeenLastCalledWith("Edited.pdf", [], "out-1");
    expect(autosave.newCopy).toHaveBeenCalledTimes(3);
  });

  it("names the autosave key Save As and Discard act on", () => {
    const memory = { kind: "memory" };
    expect(currentAutosaveKey({ source: memory, filePath: "doc-1", autosaveKey: "copy:3" })).toBe("doc-1");
    expect(currentAutosaveKey({ source: memory, filePath: null, autosaveKey: "copy:3" })).toBe("copy:3");
    // A key left from the document this one was made from is not this one's.
    expect(currentAutosaveKey({ source: memory, filePath: null, autosaveKey: "doc-1" })).toBeNull();
    expect(currentAutosaveKey({ source: { kind: "rangeGrant", grant: "doc-2" }, filePath: null })).toBe("doc-2");
  });

  it("finds the tab that already shows a workspace document", () => {
    const tabs = [
      { id: "tab-1", document: { source: { kind: "memory" }, filePath: "doc-1" } },
      { id: "tab-2", document: { source: { kind: "rangeGrant", grant: "doc-2" }, filePath: "doc-2" } },
      { id: "tab-3", document: { source: { kind: "memory" }, filePath: null } },
    ];
    expect(tabShowingDocument(tabs, "doc-1")?.id).toBe("tab-1");
    expect(tabShowingDocument(tabs, "doc-2")?.id).toBe("tab-2");
    expect(tabShowingDocument(tabs, "doc-9")).toBeNull();
    expect(tabShowingDocument(tabs, null)).toBeNull();
  });

  it("puts the editing state back with new edit ids", () => {
    const edit = { id: "edit-1", kind: "comment", pageIndex: 0, at: { x: 10, y: 20 }, text: "Check with Riley Placeholder", status: "draft" };
    const draft = autosaveDraftFrom(
      { pendingEdits: [edit as never], importedAnnotIds: new Set(["annot-9"]), formValues: { client: "Avery Sample" } },
      [{ id: "r-1", area: { pageIndex: 0, x: 1, y: 2, width: 3, height: 4 } }],
    );
    const restored = editingFromDraft(JSON.parse(JSON.stringify(draft)) as unknown)!;
    expect(restored.editing.pendingEdits).toHaveLength(1);
    expect(restored.editing.pendingEdits[0]).toMatchObject({ kind: "comment", text: "Check with Riley Placeholder" });
    // Restored edits take ids from this page's counter, so the next edit's id is new.
    expect(restored.editing.pendingEdits[0]!.id).not.toBe(newEditId());
    expect([...restored.editing.importedAnnotIds]).toEqual(["annot-9"]);
    expect(restored.editing.formValues).toEqual({ client: "Avery Sample" });
    expect(restored.pendingRedactions).toHaveLength(1);
  });

  it("ignores a draft autosave didn't write", () => {
    expect(editingFromDraft(null)).toBeNull();
    expect(editingFromDraft({ something: "else" })).toBeNull();
  });
});
