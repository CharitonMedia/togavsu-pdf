// Togavsu: new file. File dialogs become in-app Togavsu pickers (PRD section 5
// item 7). The host asks for a pick through this service; the
// `TogavsuPickerDialog` component renders the open request and settles it.

import type { MatterFile, MatterFileType, MatterSummary } from "./togavsuApi";

export interface PickedMatterFile {
  matter: MatterSummary;
  file: MatterFile;
}

export interface PickedSaveTarget {
  matter: MatterSummary;
  name: string;
}

export type PickerRequest =
  | {
    kind: "matterFiles";
    title: string;
    multiple: boolean;
    /** Narrows the list, e.g. to package ZIPs and manifests. */
    accept?: (file: MatterFile) => boolean;
    /** Which files the server lists before `accept` runs (default "pdf"). */
    fileType?: MatterFileType;
    resolve: (value: PickedMatterFile[] | null) => void;
  }
  | {
    kind: "matter";
    title: string;
    description?: string;
    resolve: (value: MatterSummary | null) => void;
  }
  | {
    kind: "saveTarget";
    title: string;
    suggestedName: string;
    resolve: (value: PickedSaveTarget | null) => void;
  };

/** What the host calls; tests inject their own implementation. */
export interface TogavsuPickers {
  pickMatterFiles(options: {
    title: string;
    multiple: boolean;
    accept?: (file: MatterFile) => boolean;
    fileType?: MatterFileType;
  }): Promise<PickedMatterFile[] | null>;
  pickMatter(options: { title: string; description?: string }): Promise<MatterSummary | null>;
  pickSaveTarget(options: { title: string; suggestedName: string }): Promise<PickedSaveTarget | null>;
}

type Listener = (request: PickerRequest | null) => void;

/** A queue of picker requests shown one at a time. */
export function createPickerService(): TogavsuPickers & {
  subscribe(listener: Listener): () => void;
  current(): PickerRequest | null;
} {
  const queue: PickerRequest[] = [];
  const listeners = new Set<Listener>();

  function notify() {
    const head = queue[0] ?? null;
    for (const listener of listeners) {
      listener(head);
    }
  }

  function enqueue<T>(build: (resolve: (value: T) => void) => PickerRequest): Promise<T> {
    return new Promise<T>((resolve) => {
      const request = build((value) => {
        const index = queue.indexOf(request);
        if (index !== -1) {
          queue.splice(index, 1);
        }
        resolve(value);
        notify();
      });
      queue.push(request);
      notify();
    });
  }

  return {
    pickMatterFiles(options) {
      return enqueue<PickedMatterFile[] | null>((resolve) => ({ kind: "matterFiles", ...options, resolve }));
    },
    pickMatter(options) {
      return enqueue<MatterSummary | null>((resolve) => ({ kind: "matter", ...options, resolve }));
    },
    pickSaveTarget(options) {
      return enqueue<PickedSaveTarget | null>((resolve) => ({ kind: "saveTarget", ...options, resolve }));
    },
    subscribe(listener) {
      listeners.add(listener);
      listener(queue[0] ?? null);
      return () => {
        listeners.delete(listener);
      };
    },
    current() {
      return queue[0] ?? null;
    },
  };
}

export function matterLabel(matter: MatterSummary): string {
  return [matter.number, matter.name].filter(Boolean).join(" ");
}
