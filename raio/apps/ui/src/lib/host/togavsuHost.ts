// Togavsu: new file. The Togavsu module host (PRD section 5, contract
// docs/contracts/host-api.md). It answers the same commands the Tauri shell
// does, so RaioPDF's call sites stay as they are:
//
// - file dialogs become in-app Togavsu pickers, and file grants become
//   workspace document ids (`/documents`, `/uploads`);
// - every other supported command is `POST /m/pdf/api/host/<command>`, and a
//   job's progress is read as NDJSON and handed to `listen` subscribers;
// - desktop-only commands answer `UNAVAILABLE`, which the UI already handles.

import type { InvokeArgs, InvokeOptions } from "@tauri-apps/api/core";
import { getLargeDocThresholdBytes } from "../largeDocThreshold";
import {
  createTogavsuApi,
  newerVersionFrom,
  TogavsuApiError,
  type FetchLike,
  type MatterFile,
  type MatterSummary,
  type SavedDocument,
  type TogavsuApi,
  type WorkspaceDocument,
} from "./togavsuApi";
import { createTogavsuAutosave, type AutosaveSaved, type TogavsuAutosave } from "./togavsuAutosave";
import { EMPTY_MODULE_CONFIG, type ModuleConfig } from "./togavsuConfig";
import { matterLabel, type PickedSaveTarget as SaveTarget, type TogavsuPickers } from "./togavsuPickers";
import type { Host, HostCapabilities, HostEvent, HostInvoke, HostListen, PrintSource } from "./types";

/** Thrown for a failed command; carries `code` like the shell's error payloads. */
export class HostCommandError extends Error {
  constructor(
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "HostCommandError";
  }
}

export const UNAVAILABLE_CODE = "UNAVAILABLE";

export const TOGAVSU_CAPABILITIES: HostCapabilities = Object.freeze({
  pathOps: true,
  legalBuilders: true,
  print: true,
  word: false,
  windows: false,
  nativeMenus: false,
  updater: false,
  crashReports: false,
  mcpToggle: false,
  folderScan: true,
  fileGrants: true,
  engine: true,
  diagnostics: true,
  revealInFolder: false,
});

/**
 * Commands the module never serves: desktop windows, menus, Word, printers,
 * the updater, crash reports, the MCP toggle and the file manager. They fail
 * locally without a round trip.
 */
export const UNSUPPORTED_COMMANDS: ReadonlySet<string> = new Set([
  "open_pdf_in_new_window_dialog",
  "open_in_new_window",
  "sync_native_menu_state",
  "set_unsaved_state",
  "reveal_file_grant",
  "open_package_root",
  "open_source_licenses",
  "mcp_status",
  "mcp_set_enabled",
  "diagnostics_export_dialog",
  "crash_report_save_dialog",
  "crash_report_take_pending",
  "crash_report_never_ask",
  "crash_report_is_opted_out",
  "crash_report_set_opted_out",
  "print_status",
  "print_list_printers",
  "print_printer_capabilities",
  "print_pdf",
  "print_cancel",
  "word_capability",
  "word_convert_docx",
  "word_reflow_pdf_to_docx",
  "word_pdf_has_text_layer",
  "pick_pdf_for_word",
  "pick_docx_for_import",
  "save_docx_dialog",
  "convert_docx_for_add",
  "engine_status",
]);

const HEADER_FILE_GRANT = "x-raio-file-grant";
const HEADER_DIRECTORY_GRANT = "x-raio-directory-grant";
const HEADER_SUGGESTED_NAME = "x-raio-suggested-name";
const HEADER_FILE_NAME = "x-raio-file-name";
const HEADER_DROPPED_PDF_SIZE = "x-raio-dropped-pdf-size";
const HEADER_DROPPED_PDF_TOKEN = "x-raio-dropped-pdf-token";
/** Togavsu: the autosave key of the document being saved (lib/host/togavsuAutosave.ts). */
export const HEADER_AUTOSAVE_KEY = "x-togavsu-autosave-key";

const BUILDER_COMMANDS = new Set(["build_production_set", "batch_cleanup", "build_filing_packet"]);

/** Path ops whose outputs the module publishes on a matter (contract, Builders). */
const PUBLISHED_PATH_OPS = new Set(["path_op_build_binder", "path_op_split_by_max_bytes"]);

/** Argument names that hold document ids (grants) in path-op payloads. */
const GRANT_KEYS = /^grant$|Grant$/u;
const GRANT_LIST_KEYS = /^grants$|Grants$/u;

export interface TogavsuHostOptions {
  contextToken: string | null;
  pickers: TogavsuPickers;
  apiBase?: string | undefined;
  fetch?: FetchLike | undefined;
  /** Document id from the frame URL (`?doc=`), opened once at startup. */
  startupDocumentId?: string | null | undefined;
  // Togavsu: the recent documents list offers an explicit recovery takeover.
  takeOverStartupRecovery?: boolean | undefined;
  openWindow?: ((url: string) => void) | undefined;
  /** Opens a blank tab synchronously (inside the click) and returns it. */
  openBlankTab?: (() => { location: { href: string }; close(): void } | null) | undefined;
  /** Resolves a module path against the frame's URL. */
  baseUri?: string | undefined;
  /** Autosave controller (tests pass one with no page listeners). */
  autosave?: TogavsuAutosave | undefined;
}

export interface TogavsuHost extends Host {
  readonly api: TogavsuApi;
  /** Keeps unsaved work on the server (the frame can't prompt on leave). */
  readonly autosave: TogavsuAutosave;
  // Togavsu: keep a page operation's output recoverable from the source file.
  rememberRecoveryOutput(outputId: string, sourceId: string): Promise<void>;
  /** The module settings from `GET /config` (empty until startup reads them). */
  readonly config: ModuleConfig;
  setConfig(config: ModuleConfig): void;
  /** Display text for an output target value (a matter for outputs). */
  describeOutputTarget(value: string): string | null;
  /** Asks for the matter that receives outputs; returns the field value. */
  pickOutputTarget(): Promise<string | null>;
}

type Handler = (event: HostEvent<unknown>) => void;
type SavedAnswer = { fileGrant: string; name: string };
type LocalCommand = (args: InvokeArgs | undefined, options: InvokeOptions | undefined) => Promise<unknown>;

/** Field value for a matter chosen as the output target. */
const OUTPUT_TARGET_PREFIX = "togavsu-matter:";

export function createTogavsuHost(options: TogavsuHostOptions): TogavsuHost {
  const api = createTogavsuApi({
    contextToken: options.contextToken,
    apiBase: options.apiBase,
    fetch: options.fetch,
  });
  const pickers = options.pickers;
  const autosave = options.autosave ?? createTogavsuAutosave(api);
  let config: ModuleConfig = EMPTY_MODULE_CONFIG;
  const listeners = new Map<string, Set<Handler>>();
  let eventId = 0;
  let startupDocumentId = options.startupDocumentId ?? null;
  let startupOpened: string | null = null;

  // Local state that stands in for the shell's one-use tokens.
  const outputTargets = new Map<string, MatterSummary>();
  const protectedTargets = new Map<string, { matter_id: string; name: string }>();
  const folderScans = new Map<string, MatterFile[]>();
  const continuationFiles = new Map<string, string>();
  const uploadOffsets = new Map<string, number>();
  let tokenCounter = 0;

  function nextToken(prefix: string): string {
    tokenCounter += 1;
    return `${prefix}-${Date.now().toString(36)}-${tokenCounter}`;
  }

  function emit(event: string, payload: unknown) {
    const handlers = listeners.get(event);
    if (!handlers) {
      return;
    }
    eventId += 1;
    for (const handler of [...handlers]) {
      handler({ event, id: eventId, payload });
    }
  }

  function rememberMatter(matter: MatterSummary): string {
    outputTargets.set(matter.id, matter);
    return `${OUTPUT_TARGET_PREFIX}${matter.id}`;
  }

  function matterIdFromTarget(value: unknown): string {
    if (typeof value === "string" && value.startsWith(OUTPUT_TARGET_PREFIX)) {
      return value.slice(OUTPUT_TARGET_PREFIX.length);
    }
    if (typeof value === "string" && outputTargets.has(value)) {
      return value;
    }
    throw new HostCommandError(
      "OUTPUT_TARGET_REQUIRED",
      "Choose the matter that receives the outputs (Browse).",
    );
  }

  function openedFromDocument(doc: WorkspaceDocument) {
    const thresholdBytes = getLargeDocThresholdBytes();
    return {
      bytesToken: doc.size < thresholdBytes ? doc.id : null,
      fileGrant: doc.id,
      name: doc.name,
      sizeBytes: doc.size,
      thresholdBytes,
    };
  }

  /** Opens a document for the app, after looking for autosaved work on it. */
  async function openedWithAutosave(doc: WorkspaceDocument, takeOver = false) {
    // Togavsu: only one browser tab restores a given workspace document.
    if (doc.dirty || doc.has_draft) await autosave.claimRecovery(doc.id, takeOver);
    try {
      await autosave.noteOpened(doc);
    } catch (error) {
      await autosave.releaseUnopenedRecovery(doc.id);
      throw error;
    }
    return openedFromDocument(doc);
  }

  /** The module refuses files above `max_input_bytes`; say so before sending one. */
  function checkInputSize(size: number) {
    const limit = config.maxInputBytes;
    if (limit !== null && size > limit) {
      throw new HostCommandError(
        "TOO_LARGE",
        `This file is larger than the ${formatMegabytes(limit)} the PDF module takes. Ask your admin to raise the limit.`,
      );
    }
  }

  function pickedForAdd(doc: WorkspaceDocument) {
    return { grant: doc.id, name: doc.name, sizeBytes: doc.size, source: "pdf" as const };
  }

  async function openPicked(files: readonly MatterFile[]) {
    const opened: ReturnType<typeof pickedForAdd>[] = [];
    const skipped: { name: string; message: string }[] = [];
    for (const file of files) {
      try {
        opened.push(pickedForAdd(await api.openDocument(file.file_id, file.version_id)));
      } catch (error) {
        skipped.push({ name: file.name, message: errorMessage(error) });
      }
    }
    return { files: opened, thresholdBytes: getLargeDocThresholdBytes(), skipped };
  }

  /** Publishes bytes as a new file on the target matter through a fresh upload. */
  async function publishUpload(bytes: Uint8Array, target: SaveTarget): Promise<AutosaveSaved<SavedAnswer>> {
    checkInputSize(bytes.byteLength);
    const staged = await api.uploadBytes(target.name, bytes);
    const saved = await api.saveDocumentAs(staged.id, { matterId: target.matter.id, name: target.name });
    return { result: { fileGrant: saved.id, name: target.name }, documentId: saved.id };
  }

  /**
   * Save As of a document's bytes. The workspace document that holds its
   * autosaved work is the one published, so that work is saved with it and
   * never comes back on the original (with no autosave key, or a copy not
   * staged yet, the bytes go up as a new upload).
   */
  async function saveBytesAs(bytes: Uint8Array, suggestedName: string, autosaveKey: string | null) {
    const target = await pickers.pickSaveTarget({ title: "Save to a matter", suggestedName });
    if (!target) {
      return null;
    }
    checkInputSize(bytes.byteLength);
    if (!autosaveKey) {
      return (await publishUpload(bytes, target)).result;
    }
    return autosave.saving(autosaveKey, async (documentId) => {
      if (documentId) {
        try {
          const saved = await api.saveDocumentAs(documentId, { matterId: target.matter.id, name: target.name }, bytes);
          return { result: { fileGrant: saved.id, name: target.name }, documentId: saved.id };
        } catch (error) {
          if (!(error instanceof TogavsuApiError && error.status === 404)) {
            throw error;
          }
          // The working copy is gone (retention): publish the bytes as a new file.
        }
      }
      return publishUpload(bytes, target);
    });
  }

  /** A Save or Save As of a document: autosave settles first and starts clean after. */
  async function savingDocument(documentId: string, save: () => Promise<SavedDocument>) {
    return autosave.saving(documentId, async () => {
      const saved = await save();
      return { result: saved, documentId: saved.id };
    });
  }

  /** Startup: documents with unsaved work that no matter file leads back to, opened after `?doc=`. */
  let recovery: WorkspaceDocument[] | null = null;
  async function nextRecovered(skip: string | null): Promise<WorkspaceDocument | null> {
    if (!recovery) {
      try {
        const listed = await api.listDocuments();
        recovery = (Array.isArray(listed) ? listed : []).filter((doc) =>
          !doc.file_id && (doc.dirty || doc.has_draft) && doc.id !== skip);
      } catch {
        // Not listed, so nothing comes back now; the documents stay on the PDF home page.
        recovery = [];
      }
    }
    return recovery.shift() ?? null;
  }

  const local: Record<string, LocalCommand> = {
    async open_pdf_dialog() {
      const picked = await pickers.pickMatterFiles({ title: "Open a PDF", multiple: false });
      const first = picked?.[0];
      if (!first) {
        return null;
      }
      return openedWithAutosave(await api.openDocument(first.file.file_id, first.file.version_id));
    },
    async take_startup_pdf() {
      const id = startupDocumentId;
      startupDocumentId = null;
      if (id) {
        const doc = await api.getDocument(id, true);
        startupOpened = doc.id;
        try {
          return await openedWithAutosave(doc, options.takeOverStartupRecovery);
        } catch (error) {
          if (!recoveryClaimed(error)) throw error;
        }
      }
      // Then every document made in the app whose unsaved work was autosaved:
      // the frame lost it, and no matter file opens it again.
      for (let recovered = await nextRecovered(startupOpened); recovered; recovered = await nextRecovered(startupOpened)) {
        try {
          return await openedWithAutosave(recovered);
        } catch (error) {
          if (!recoveryClaimed(error)) throw error;
        }
      }
      return null;
    },
    async read_opened_pdf_bytes(args) {
      const id = stringArg(args, "token");
      try {
        return await api.readContent(id);
      } catch (error) {
        // Togavsu: the initial read can fail before a workspace tab is created.
        await autosave.releaseUnopenedRecovery(id);
        throw error;
      }
    },
    async read_pdf_range(args) {
      const grant = stringArg(args, "grant");
      const offset = numberArg(args, "offset");
      const length = numberArg(args, "length");
      try {
        return await api.readContent(grant, { offset, length });
      } catch (error) {
        throw rangeError(error);
      }
    },
    async pick_pdfs_for_add() {
      const picked = await pickers.pickMatterFiles({ title: "Add PDFs", multiple: true });
      if (!picked) {
        return null;
      }
      return openPicked(picked.map((entry) => entry.file));
    },
    async scan_folder_for_add() {
      const matter = await pickers.pickMatter({
        title: "Add every PDF on a matter",
        description: "Every PDF on the matter you pick is offered.",
      });
      if (!matter) {
        return null;
      }
      const files = await api.listMatterFiles(matter.id);
      const token = nextToken("scan");
      folderScans.set(token, files);
      return {
        token,
        folderName: matterLabel(matter),
        totalPdfs: files.length,
        topLevelPdfs: files.length,
        subfolderPdfs: 0,
        skippedNonPdf: 0,
        skippedHidden: 0,
        skippedLinks: 0,
        permissionFailures: 0,
        permissionFailureExamples: [],
        truncated: false,
      };
    },
    async claim_folder_scan(args) {
      const token = stringArg(args, "token");
      const files = folderScans.get(token);
      folderScans.delete(token);
      if (!files) {
        throw new HostCommandError("SCAN_EXPIRED", "That matter scan is no longer available. Pick the matter again.");
      }
      return openPicked(files);
    },
    async pick_output_directory() {
      const matter = await pickers.pickMatter({ title: "Pick the matter for outputs" });
      if (!matter) {
        return null;
      }
      const value = rememberMatter(matter);
      return { grant: value, path: value };
    },
    async save_pdf_to_path(args, invokeOptions) {
      const bytes = bytesArg(args);
      const grant = headerValue(invokeOptions, HEADER_FILE_GRANT);
      if (!grant) {
        throw new HostCommandError("GRANT_NOT_FOUND", "This document has no working copy to save.");
      }
      // The newer version the person chose to save on top of. If yet another one
      // comes in meanwhile, the module refuses again and they are asked again.
      let replaceVersion: string | undefined;
      for (;;) {
        try {
          const saved = await savingDocument(grant, () => api.saveDocument(grant, bytes, replaceVersion));
          if (!saved) {
            return null;
          }
          const doc = await api.getDocument(saved.id).catch(() => null);
          return { fileGrant: saved.id, name: doc?.name ?? "" };
        } catch (error) {
          if (error instanceof TogavsuApiError && error.code === "SAVE_AS_REQUIRED") {
            // No matter file yet (an upload or a document made in the app):
            // publish this document on the matter the person picks.
            const doc = await api.getDocument(grant).catch(() => null);
            return saveBytesAs(bytes, doc?.name ?? "Document.pdf", grant);
          }
          const newer = newerVersionFrom(error);
          if (!newer) {
            throw error;
          }
          // Someone saved this file while it was open here. Nothing was saved.
          const doc = await api.getDocument(grant).catch(() => null);
          const fileName = doc?.name ?? "Document.pdf";
          const choice = await pickers.chooseForNewerVersion({ fileName, newer });
          if (choice === "saveAsNew") {
            return saveBytesAs(bytes, copyName(fileName), grant);
          }
          if (choice !== "saveOnTop") {
            return null;
          }
          replaceVersion = newer.version_id;
        }
      }
    },
    async save_pdf_dialog(args, invokeOptions) {
      const bytes = bytesArg(args);
      const suggestedName = headerValue(invokeOptions, HEADER_SUGGESTED_NAME) ?? "Document.pdf";
      return saveBytesAs(bytes, suggestedName, headerValue(invokeOptions, HEADER_AUTOSAVE_KEY));
    },
    async save_pdf_into_dir(args, invokeOptions) {
      const bytes = bytesArg(args);
      const matterId = matterIdFromTarget(headerValue(invokeOptions, HEADER_DIRECTORY_GRANT));
      const name = headerValue(invokeOptions, HEADER_FILE_NAME) ?? "Document.pdf";
      checkInputSize(bytes.byteLength);
      const staged = await api.uploadBytes(name, bytes);
      const saved = await api.saveDocumentAs(staged.id, { matterId, name });
      return { fileGrant: saved.id, name };
    },
    async save_pdf_copy_dialog(args) {
      const sourceGrant = stringArg(args, "sourceGrant");
      const suggestedName = optionalString(args, "suggestedName") ?? "Document.pdf";
      const target = await pickers.pickSaveTarget({ title: "Save a copy to a matter", suggestedName });
      if (!target) {
        return null;
      }
      const saved = await savingDocument(
        sourceGrant,
        () => api.saveDocumentAs(sourceGrant, { matterId: target.matter.id, name: target.name }),
      );
      return saved ? { fileGrant: saved.id, name: target.name } : null;
    },
    async save_pdf_copy_into_dir(args) {
      const sourceGrant = stringArg(args, "sourceGrant");
      const matterId = matterIdFromTarget(stringArg(args, "directoryGrant"));
      const name = optionalString(args, "fileName") ?? "Document.pdf";
      const saved = await savingDocument(sourceGrant, () => api.saveDocumentAs(sourceGrant, { matterId, name }));
      if (!saved) {
        throw new HostCommandError("SAVE_FAILED", "The copy could not be saved.");
      }
      return { fileGrant: saved.id, name };
    },
    async dropped_pdf_begin(_args, invokeOptions) {
      const name = headerValue(invokeOptions, HEADER_FILE_NAME) ?? "Dropped.pdf";
      const size = Number(headerValue(invokeOptions, HEADER_DROPPED_PDF_SIZE) ?? "0");
      checkInputSize(Number.isFinite(size) ? size : 0);
      const uploadId = await api.uploadBegin(name, Number.isFinite(size) ? size : 0);
      uploadOffsets.set(uploadId, 0);
      return uploadId;
    },
    async dropped_pdf_append(args, invokeOptions) {
      const uploadId = requiredHeader(invokeOptions, HEADER_DROPPED_PDF_TOKEN);
      const chunk = bytesArg(args);
      const offset = uploadOffsets.get(uploadId) ?? 0;
      await api.uploadChunk(uploadId, offset, chunk);
      uploadOffsets.set(uploadId, offset + chunk.byteLength);
      return null;
    },
    async dropped_pdf_finish(_args, invokeOptions) {
      const uploadId = requiredHeader(invokeOptions, HEADER_DROPPED_PDF_TOKEN);
      uploadOffsets.delete(uploadId);
      return openedFromDocument(await api.uploadFinish(uploadId));
    },
    async dropped_pdf_abort(_args, invokeOptions) {
      const uploadId = requiredHeader(invokeOptions, HEADER_DROPPED_PDF_TOKEN);
      uploadOffsets.delete(uploadId);
      await api.uploadAbort(uploadId);
      return null;
    },
    async pick_protected_output_target(args) {
      const suggestedName = optionalString(args, "suggestedName") ?? "Protected.pdf";
      const target = await pickers.pickSaveTarget({ title: "Save the protected copy to a matter", suggestedName });
      if (!target) {
        return null;
      }
      const targetToken = nextToken("protect");
      protectedTargets.set(targetToken, { matter_id: target.matter.id, name: target.name });
      return { targetToken, name: target.name };
    },
    async release_protected_output_target(args) {
      return protectedTargets.delete(stringArg(args, "targetToken"));
    },
    async protect_to_target(args) {
      const { targetToken, ...rest } = objectArgs(args);
      const target = typeof targetToken === "string" ? protectedTargets.get(targetToken) : undefined;
      if (!target) {
        throw new HostCommandError("TARGET_NOT_FOUND", "Choose where the protected copy goes, then try again.");
      }
      protectedTargets.delete(targetToken as string);
      return remote("protect_to_target", { ...rest, target }, undefined);
    },
    async read_production_continuation(args) {
      const directoryGrant = stringArg(args, "directoryGrant");
      const matterId = matterIdFromTarget(directoryGrant);
      const matter = outputTargets.get(matterId);
      const picked = await pickers.pickMatterFiles({
        title: `Pick the prior production package${matter ? ` on ${matterLabel(matter)}` : ""}`,
        multiple: false,
        // Togavsu: packages and manifests aren't PDFs, so the server lists every file.
        fileType: "any",
        accept: (file) => /\.(zip|json)$/i.test(file.name),
      });
      const file = picked?.[0]?.file;
      if (!file) {
        throw new HostCommandError("CANCELLED", "No prior production package was picked.");
      }
      continuationFiles.set(directoryGrant, file.file_id);
      return remote("read_production_continuation", { file_id: file.file_id }, undefined);
    },
    async engine_start() {
      const response = await remote("engine_start", {}, undefined);
      return response;
    },
    async engine_stop() {
      return null;
    },
  };

  /**
   * Builders take `{"matter_id"}` in place of an output folder path. The
   * production set's fields go at the top level, as the module reads them
   * (the shell takes them nested under `args`).
   */
  function translateBuilderArgs(command: string, args: Record<string, unknown>): Record<string, unknown> {
    const flat = command === "build_production_set" && args.args && typeof args.args === "object" && !Array.isArray(args.args)
      ? { ...(args.args as Record<string, unknown>) }
      : { ...args };
    if ("outputDir" in flat) {
      flat.outputDir = { matter_id: matterIdFromTarget(flat.outputDir) };
    }
    if (command === "build_production_set") {
      const fileId = typeof flat.continueFrom === "string" ? continuationFiles.get(flat.continueFrom) : undefined;
      flat.continueFrom = fileId ? { file_id: fileId } : null;
    }
    return flat;
  }

  /**
   * Binders and split parts are published on a matter (contract, Builders):
   * the matter of the first source document, or the one the person picks
   * when the sources have none.
   */
  async function withOutputMatter(args: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (args.outputDir && typeof args.outputDir === "object") {
      return args;
    }
    for (const id of grantsIn(args)) {
      const doc = await api.getDocument(id).catch(() => null);
      if (doc?.matter_id) {
        return { ...args, outputDir: { matter_id: doc.matter_id } };
      }
    }
    const matter = await pickers.pickMatter({
      title: "Pick the matter for the new PDFs",
      description: "These pages aren't on a matter yet. The new PDFs are saved on the matter you pick.",
    });
    if (!matter) {
      throw new HostCommandError("CANCELLED", "No matter was picked for the new PDFs.");
    }
    rememberMatter(matter);
    return { ...args, outputDir: { matter_id: matter.id } };
  }

  async function remote(
    command: string,
    args: InvokeArgs | undefined,
    invokeOptions: InvokeOptions | undefined,
  ): Promise<unknown> {
    const path = `/host/${encodeURIComponent(command)}`;
    // Host commands take JSON only. No custom header goes with them: the core's
    // preflight answer for the frame doesn't allow the x-raio-* headers.
    void invokeOptions;
    if (args instanceof Uint8Array || args instanceof ArrayBuffer || Array.isArray(args)) {
      throw unavailable(command);
    }
    let body = (args ?? {}) as Record<string, unknown>;
    if (BUILDER_COMMANDS.has(command)) {
      body = translateBuilderArgs(command, body);
    } else if (PUBLISHED_PATH_OPS.has(command)) {
      body = await withOutputMatter(body);
    }
    const init: RequestInit = {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    };

    let response: Response;
    try {
      response = await api.request(path, init);
    } catch (error) {
      if (error instanceof TogavsuApiError && error.status === 404 && error.code === UNAVAILABLE_CODE) {
        throw unavailable(command);
      }
      throw toCommandError(error);
    }

    let result: unknown;
    if (response.status === 202) {
      const accepted = (await response.json()) as { job_id?: unknown };
      if (typeof accepted.job_id !== "string") {
        throw new HostCommandError("BAD_RESPONSE", "The PDF module started a job without an id.");
      }
      try {
        result = await api.followJob(accepted.job_id, { onEvent: emit });
      } catch (error) {
        throw toCommandError(error);
      }
    } else {
      result = await readBody(response);
    }
    return BUILDER_COMMANDS.has(command) ? publishedOutputsAsNames(result) : result;
  }

  const invoke: HostInvoke = async <T>(
    command: string,
    args?: InvokeArgs,
    invokeOptions?: InvokeOptions,
  ): Promise<T> => {
    if (UNSUPPORTED_COMMANDS.has(command)) {
      throw unavailable(command);
    }
    const handler = local[command];
    try {
      if (handler) {
        return (await handler(args, invokeOptions)) as T;
      }
      return (await remote(command, args, invokeOptions)) as T;
    } catch (error) {
      throw toCommandError(error);
    }
  };

  const listen: HostListen = async <T>(event: string, handler: (event: HostEvent<T>) => void) => {
    let handlers = listeners.get(event);
    if (!handlers) {
      handlers = new Set();
      listeners.set(event, handlers);
    }
    const entry = handler as Handler;
    handlers.add(entry);
    return () => {
      handlers?.delete(entry);
    };
  };

  const openWindow = options.openWindow ?? ((url: string) => {
    window.open(url, "_blank", "noopener,noreferrer");
  });

  const openBlankTab = options.openBlankTab ?? (() => window.open("about:blank", "_blank"));
  const baseUri = () => options.baseUri ?? document.baseURI;

  return {
    kind: "togavsu",
    capabilities: TOGAVSU_CAPABILITIES,
    api,
    autosave,
    // Togavsu: claim the output before it becomes visible as unsaved work.
    async rememberRecoveryOutput(outputId, sourceId) {
      await autosave.claimRecovery(outputId, false);
      try {
        await api.markUnsaved(outputId, { recoveryFrom: sourceId, keepalive: true });
      } catch (error) {
        await autosave.releaseUnopenedRecovery(outputId);
        throw error;
      }
    },
    get config() {
      return config;
    },
    setConfig(next: ModuleConfig) {
      config = next;
    },
    engineFetch: ((input: RequestInfo | URL, init?: RequestInit) =>
      api.engineFetch(typeof input === "string" ? input : input instanceof URL ? input.href : input.url, init)) as typeof fetch,
    invoke,
    listen,
    async openExternal(url: string) {
      openWindow(url);
    },
    describeOutputTarget(value: string) {
      if (!value) {
        return null;
      }
      const id = value.startsWith(OUTPUT_TARGET_PREFIX) ? value.slice(OUTPUT_TARGET_PREFIX.length) : value;
      const matter = outputTargets.get(id);
      return matter ? `Matter ${matterLabel(matter)}` : null;
    },
    async printInNewTab(source: PrintSource) {
      // Open the tab inside the click so the browser allows it, then point it
      // at the one-time print URL once the module has made it.
      const tab = openBlankTab();
      try {
        const ready = "prepare" in source ? await source.prepare() : source;
        if (!ready) {
          tab?.close();
          return;
        }
        const url = new URL(await api.printUrl(ready), baseUri()).href;
        if (tab) {
          tab.location.href = url;
        } else {
          openWindow(url);
        }
      } catch (error) {
        tab?.close();
        throw toCommandError(error);
      }
    },
    async pickOutputTarget() {
      const matter = await pickers.pickMatter({ title: "Pick the matter for outputs" });
      return matter ? rememberMatter(matter) : null;
    },
  };
}

/**
 * Builders answer with published outputs as `{document_id, file_id, name}`
 * where the shell gave paths; the UI shows them by name.
 */
export function publishedOutputsAsNames(value: unknown): unknown {
  if (Array.isArray(value)) {
    return value.map(publishedOutputsAsNames);
  }
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    // A published output: `document_id` is null for side files that aren't PDFs.
    if ("document_id" in record && typeof record.file_id === "string" && typeof record.name === "string") {
      return record.name;
    }
    const next: Record<string, unknown> = {};
    for (const [key, entry] of Object.entries(record)) {
      next[key] = publishedOutputsAsNames(entry);
    }
    return next;
  }
  return value;
}

async function readBody(response: Response): Promise<unknown> {
  if (response.status === 204) {
    return null;
  }
  const type = response.headers.get("Content-Type") ?? "";
  if (type.includes("json")) {
    const text = await response.text();
    return text ? JSON.parse(text) : null;
  }
  return response.arrayBuffer();
}

/** Document ids named in a path-op payload, in order. */
function grantsIn(args: Record<string, unknown>): string[] {
  const out: string[] = [];
  const walk = (value: unknown) => {
    if (Array.isArray(value)) {
      value.forEach(walk);
      return;
    }
    if (!value || typeof value !== "object") {
      return;
    }
    for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
      if (typeof entry === "string" && entry && GRANT_KEYS.test(key)) {
        out.push(entry);
      } else if (Array.isArray(entry) && GRANT_LIST_KEYS.test(key)) {
        out.push(...entry.filter((item): item is string => typeof item === "string" && item.length > 0));
      } else {
        walk(entry);
      }
    }
  };
  walk(args);
  return out;
}

function formatMegabytes(bytes: number): string {
  return `${Math.round(bytes / (1024 * 1024))} MB`;
}

function plainHeaders(options: InvokeOptions | undefined): Record<string, string> {
  const headers = options?.headers;
  if (!headers) {
    return {};
  }
  if (headers instanceof Headers) {
    return Object.fromEntries(headers.entries());
  }
  if (Array.isArray(headers)) {
    return Object.fromEntries(headers);
  }
  return { ...(headers as Record<string, string>) };
}

function headerValue(options: InvokeOptions | undefined, name: string): string | null {
  const headers = plainHeaders(options);
  const key = Object.keys(headers).find((entry) => entry.toLowerCase() === name);
  if (!key) {
    return null;
  }
  try {
    return decodeURIComponent(headers[key]!);
  } catch {
    return headers[key]!;
  }
}

function requiredHeader(options: InvokeOptions | undefined, name: string): string {
  const value = headerValue(options, name);
  if (!value) {
    throw new HostCommandError("BAD_REQUEST", `Missing ${name}.`);
  }
  return value;
}

function objectArgs(args: InvokeArgs | undefined): Record<string, unknown> {
  if (args && typeof args === "object" && !(args instanceof Uint8Array) && !(args instanceof ArrayBuffer) && !Array.isArray(args)) {
    return args as Record<string, unknown>;
  }
  return {};
}

function stringArg(args: InvokeArgs | undefined, name: string): string {
  const value = objectArgs(args)[name];
  if (typeof value !== "string" || !value) {
    throw new HostCommandError("BAD_REQUEST", `Missing ${name}.`);
  }
  return value;
}

function optionalString(args: InvokeArgs | undefined, name: string): string | null {
  const value = objectArgs(args)[name];
  return typeof value === "string" && value ? value : null;
}

function numberArg(args: InvokeArgs | undefined, name: string): number {
  const value = objectArgs(args)[name];
  if (typeof value !== "number" || !Number.isFinite(value)) {
    throw new HostCommandError("BAD_REQUEST", `Missing ${name}.`);
  }
  return value;
}

function bytesArg(args: InvokeArgs | undefined): Uint8Array {
  if (args instanceof Uint8Array) {
    return args;
  }
  if (args instanceof ArrayBuffer) {
    return new Uint8Array(args);
  }
  if (Array.isArray(args)) {
    return Uint8Array.from(args as number[]);
  }
  throw new HostCommandError("BAD_REQUEST", "Expected PDF bytes.");
}

/** The name offered when both versions are kept: "Motion copy.pdf". */
function copyName(name: string): string {
  return `${name.replace(/\.pdf$/i, "")} copy.pdf`;
}

function unavailable(command: string): HostCommandError {
  return new HostCommandError(UNAVAILABLE_CODE, `${command} is not available in the Togavsu PDF module.`);
}

function rangeError(error: unknown): unknown {
  if (error instanceof TogavsuApiError) {
    if (error.status === 416) {
      return new HostCommandError("OUT_OF_BOUNDS", error.message);
    }
    if (error.status === 404) {
      return new HostCommandError("GRANT_NOT_FOUND", error.message);
    }
    if (error.code === "FILE_CHANGED" || error.status === 409 || error.status === 412) {
      return new HostCommandError("FILE_CHANGED", error.message);
    }
  }
  return toCommandError(error);
}

function toCommandError(error: unknown): unknown {
  if (error instanceof HostCommandError) {
    return error;
  }
  if (error instanceof TogavsuApiError) {
    return new HostCommandError(error.code, error.message);
  }
  return error;
}

// Togavsu: a claimed draft is skipped only during automatic startup recovery.
function recoveryClaimed(error: unknown): boolean {
  return error instanceof TogavsuApiError && error.code === "RECOVERY_CLAIMED";
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : "The file could not be opened.";
}
