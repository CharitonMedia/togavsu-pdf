// Togavsu: new file. Shown in the module build when a document opens with
// unsaved changes that autosave kept on the server (lib/host/togavsuAutosave.ts).
import { DismissButton } from "./DismissButton";
import "./TogavsuRestoreNotice.css";

export function TogavsuRestoreNotice({
  fileName,
  onDismiss,
}: {
  fileName: string | null;
  onDismiss: () => void;
}) {
  return (
    <div role="status" className="togavsu-restore-notice">
      <span>
        <strong>Restored unsaved changes</strong>
        {fileName ? ` to ${fileName}` : ""}. Save to keep them on the matter.
      </span>
      <DismissButton label="Close the restored changes notice" onClick={onDismiss} />
    </div>
  );
}
