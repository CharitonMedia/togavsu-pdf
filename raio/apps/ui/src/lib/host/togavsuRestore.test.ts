// Togavsu: new file. What a restored autosave draft puts back into the editor.
import { describe, expect, it } from "vitest";
import { newEditId } from "../../hooks/useEditing";
import { autosaveDocumentId, autosaveDraftFrom, editingFromDraft } from "./togavsuRestore";

describe("togavsu autosave restore", () => {
  it("names the workspace document a tab stands for", () => {
    expect(autosaveDocumentId({ source: { kind: "memory" }, filePath: "doc-1" })).toBe("doc-1");
    expect(autosaveDocumentId({ source: { kind: "rangeGrant", grant: "doc-2" }, filePath: null })).toBe("doc-2");
    expect(autosaveDocumentId({ source: null, filePath: "doc-1" })).toBeNull();
    expect(autosaveDocumentId({ source: { kind: "rangeFile" }, filePath: null })).toBeNull();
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
