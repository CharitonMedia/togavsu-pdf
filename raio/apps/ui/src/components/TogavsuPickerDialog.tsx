// Togavsu: new file. The in-app Togavsu picker (PRD section 5 item 7): open,
// add, save to a matter, and pick the matter for outputs. Rendered only in the
// module build; the host asks for a pick through the picker service.

import { useCallback, useEffect, useMemo, useState } from "react";
import type { MatterFile, MatterSummary, TogavsuApi } from "../lib/host/togavsuApi";
import { matterLabel, type PickerRequest } from "../lib/host/togavsuPickers";
import { FloatingDialog } from "./FloatingDialog";
import "./TogavsuPickerDialog.css";

type NewerVersionRequest = Extract<PickerRequest, { kind: "newerVersion" }>;
type FilePickerRequest = Exclude<PickerRequest, NewerVersionRequest>;

interface PickerSource {
  subscribe(listener: (request: PickerRequest | null) => void): () => void;
}

export function TogavsuPickerHost({ pickers, api }: { pickers: PickerSource; api: TogavsuApi }) {
  const [request, setRequest] = useState<PickerRequest | null>(null);

  useEffect(() => pickers.subscribe(setRequest), [pickers]);

  if (!request) {
    return null;
  }
  if (request.kind === "newerVersion") {
    return <TogavsuNewerVersionDialog key={requestKey(request)} request={request} />;
  }
  // A new key per request resets the dialog's state.
  return <TogavsuPickerDialog key={requestKey(request)} request={request} api={api} />;
}

const requestKeys = new WeakMap<PickerRequest, string>();
let requestKeyCounter = 0;
function requestKey(request: PickerRequest): string {
  let key = requestKeys.get(request);
  if (!key) {
    requestKeyCounter += 1;
    key = `picker-${requestKeyCounter}`;
    requestKeys.set(request, key);
  }
  return key;
}

/** Asked when a save finds that someone saved the file while it was open here. */
function TogavsuNewerVersionDialog({ request }: { request: NewerVersionRequest }) {
  const { fileName, newer } = request;
  const cancel = useCallback(() => {
    request.resolve(null);
  }, [request]);
  const when = savedAtLabel(newer.saved_at);

  return (
    <FloatingDialog title={request.title} eyebrow="Togavsu" width="md" scrim onClose={cancel}>
      <div className="togavsu-picker" data-testid="togavsu-newer-version">
        <p>
          {newer.saved_by_name || "Someone"} saved a newer version of {fileName}
          {when ? ` on ${when}` : ""}. Your changes aren't saved yet.
        </p>
        <p>Save yours as a new file to keep both. If you save on top, theirs stays in the file's version history.</p>
        <div className="togavsu-picker__actions">
          <button type="button" className="togavsu-picker__secondary" onClick={cancel}>
            Cancel
          </button>
          <button type="button" className="togavsu-picker__secondary" onClick={() => request.resolve("saveOnTop")}>
            Save on top
          </button>
          <button type="button" className="togavsu-picker__primary" onClick={() => request.resolve("saveAsNew")}>
            Save as a new file
          </button>
        </div>
      </div>
    </FloatingDialog>
  );
}

function savedAtLabel(value: string): string {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime())
    ? ""
    : new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(parsed);
}

function TogavsuPickerDialog({ request, api }: { request: FilePickerRequest; api: TogavsuApi }) {
  const [query, setQuery] = useState("");
  const [matters, setMatters] = useState<MatterSummary[] | null>(null);
  const [matter, setMatter] = useState<MatterSummary | null>(null);
  const [files, setFiles] = useState<MatterFile[] | null>(null);
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [name, setName] = useState(request.kind === "saveTarget" ? request.suggestedName : "");
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setError(null);
    api.listMatters(query || undefined)
      .then((list) => {
        if (!cancelled) {
          setMatters(list);
        }
      })
      .catch((reason: unknown) => {
        if (!cancelled) {
          setError(reason instanceof Error ? reason.message : "Matters could not be listed.");
          setMatters([]);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [api, query]);

  useEffect(() => {
    if (request.kind !== "matterFiles" || !matter) {
      setFiles(null);
      return;
    }
    let cancelled = false;
    setFiles(null);
    setSelected(new Set());
    api.listMatterFiles(matter.id, { type: request.fileType ?? "pdf" })
      .then((list) => {
        if (!cancelled) {
          setFiles(request.accept ? list.filter(request.accept) : list);
        }
      })
      .catch((reason: unknown) => {
        if (!cancelled) {
          setError(reason instanceof Error ? reason.message : "Files could not be listed.");
          setFiles([]);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [api, matter, request]);

  const canConfirm = useMemo(() => {
    if (!matter) {
      return false;
    }
    if (request.kind === "matterFiles") {
      return selected.size > 0;
    }
    if (request.kind === "saveTarget") {
      return name.trim().length > 0;
    }
    return true;
  }, [matter, name, request.kind, selected.size]);

  // Stable across renders: FloatingDialog refocuses itself whenever onClose
  // changes, which would pull focus out of the search and name fields.
  const cancel = useCallback(() => {
    request.resolve(null);
  }, [request]);

  function confirm() {
    if (!matter || !canConfirm) {
      return;
    }
    if (request.kind === "matterFiles") {
      const picked = (files ?? []).filter((file) => selected.has(file.file_id));
      request.resolve(picked.map((file) => ({ matter, file })));
    } else if (request.kind === "saveTarget") {
      request.resolve({ matter, name: withPdfExtension(name.trim()) });
    } else {
      request.resolve(matter);
    }
  }

  function toggleFile(file: MatterFile) {
    setSelected((current) => {
      if (request.kind === "matterFiles" && !request.multiple) {
        return new Set([file.file_id]);
      }
      const next = new Set(current);
      if (next.has(file.file_id)) {
        next.delete(file.file_id);
      } else {
        next.add(file.file_id);
      }
      return next;
    });
  }

  return (
    <FloatingDialog title={request.title} eyebrow="Togavsu" width="md" scrim onClose={cancel}>
      <div className="togavsu-picker" data-testid="togavsu-picker">
        {request.kind === "matter" && request.description ? <p>{request.description}</p> : null}
        <label className="togavsu-picker__field">
          <span>Matter</span>
          <input
            type="search"
            value={query}
            placeholder="Search matters"
            onChange={(event) => setQuery(event.target.value)}
          />
        </label>
        <ul className="togavsu-picker__list" aria-label="Matters">
          {matters === null ? <li className="togavsu-picker__empty">Loading matters...</li> : null}
          {matters?.length === 0 ? <li className="togavsu-picker__empty">No matters found.</li> : null}
          {matters?.map((entry) => (
            <li key={entry.id}>
              <button
                type="button"
                className="togavsu-picker__row"
                aria-pressed={matter?.id === entry.id}
                onClick={() => setMatter(entry)}
              >
                {matterLabel(entry)}
              </button>
            </li>
          ))}
        </ul>
        {request.kind === "matterFiles" && matter ? (
          <ul className="togavsu-picker__list" aria-label="Files">
            {files === null ? <li className="togavsu-picker__empty">Loading files...</li> : null}
            {files?.length === 0 ? <li className="togavsu-picker__empty">No matching files on this matter.</li> : null}
            {files?.map((file) => (
              <li key={file.file_id}>
                <button
                  type="button"
                  className="togavsu-picker__row"
                  aria-pressed={selected.has(file.file_id)}
                  onClick={() => toggleFile(file)}
                  onDoubleClick={() => {
                    if (!request.multiple) {
                      request.resolve([{ matter, file }]);
                    }
                  }}
                >
                  <span>{file.name}</span>
                  <span className="togavsu-picker__meta">
                    {formatSize(file.size)}{file.attorney_only ? " · attorney only" : ""}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        ) : null}
        {request.kind === "saveTarget" ? (
          <label className="togavsu-picker__field">
            <span>File name</span>
            <input value={name} onChange={(event) => setName(event.target.value)} />
          </label>
        ) : null}
        {error ? <p className="togavsu-picker__error" role="alert">{error}</p> : null}
        <div className="togavsu-picker__actions">
          <button type="button" className="togavsu-picker__secondary" onClick={cancel}>
            Cancel
          </button>
          <button
            type="button"
            className="togavsu-picker__primary"
            disabled={!canConfirm}
            onClick={confirm}
          >
            {request.kind === "matterFiles" ? (request.multiple ? "Add" : "Open") : request.kind === "saveTarget" ? "Save" : "Choose"}
          </button>
        </div>
      </div>
    </FloatingDialog>
  );
}

function withPdfExtension(name: string): string {
  return /\.pdf$/i.test(name) ? name : `${name}.pdf`;
}

function formatSize(bytes: number): string {
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${Math.max(1, Math.round(bytes / 1024))} KB`;
}
