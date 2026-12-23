#!/usr/bin/env node
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { z } from "zod";
// Togavsu: merge firm court pack values in one-shot mode with the same @raiopdf/rules path the app uses.
import {
  applyFirmOverrides,
  effectivePackFromBundledJson,
  registerEffectivePack,
  validateJurisdictionPack,
  type FirmOverride,
} from "@raiopdf/rules";
import { EngineHandle, defaultEngineHandle } from "./engine.js";
import { ENABLE_ACTION, enableFlagPath, isEnabled } from "./gate.js";
import { errorResult, type StructuredToolResult } from "./format.js";
import { parseOneShotInvocation } from "./oneShotInvocation.js";
import { PathPolicyError } from "./paths.js";
import { installToolListing, type ToolListingEntry, type ToolShape } from "./toolListing.js";
import {
  batchCleanupInputSchema,
  batchCleanupOutputSchema,
  handleBatchCleanup,
  type BatchCleanupInput,
} from "./tools/batchCleanup.js";
import {
  handleHealth,
  healthInputSchema,
  healthOutputSchema,
} from "./tools/health.js";
import {
  diagnosticsInputSchema,
  diagnosticsOutputSchema,
  handleDiagnostics,
} from "./tools/diagnostics.js";
import {
  handlePageCount,
  pageCountInputSchema,
  pageCountOutputSchema,
  type PageCountInput,
} from "./tools/pageCount.js";
import {
  compressInputSchema,
  compressOutputSchema,
  handleCompress,
  handleMerge,
  handleOcr,
  handleRemoveEncryption,
  handleRotate,
  handleSanitize,
  handleScrubMetadata,
  mergeInputSchema,
  mergeOutputSchema,
  ocrInputSchema,
  ocrOutputSchema,
  removeEncryptionInputSchema,
  removeEncryptionOutputSchema,
  rotateInputSchema,
  rotateOutputSchema,
  sanitizeInputSchema,
  sanitizeOutputSchema,
  scrubMetadataInputSchema,
  scrubMetadataOutputSchema,
  type CompressInput,
  type MergeInput,
  type OcrInput,
  type RemoveEncryptionInput,
  type RotateInput,
  type SanitizeInput,
  type ScrubMetadataInput,
} from "./tools/core.js";

import {
  batesFolderInputSchema,
  batesFolderOutputSchema,
  batesInputSchema,
  batesOutputSchema,
  binderInputSchema,
  binderOutputSchema,
  coverPageInputSchema,
  coverPageOutputSchema,
  detectAuthoritiesInputSchema,
  detectAuthoritiesOutputSchema,
  handleApplyEditsOneShot,
  handleBuildCoverPage,
  handleBuildBinderOneShot,
  handleDetectAuthorities,
  extractInputSchema,
  extractOutputSchema,
  handleBates,
  handleBatesFolder,
  handleBinder,
  handleExtract,
  handlePageNumbers,
  handleProductionSet,
  handleSplit,
  pageNumbersInputSchema,
  pageNumbersOutputSchema,
  productionSetInputSchema,
  productionSetOutputSchema,
  splitInputSchema,
  splitOutputSchema,
  type ApplyEditsOneShotInput,
  type BatesFolderInput,
  type BatesInput,
  type BuildBinderOneShotInput,
  type BinderInput,
  type CoverPageInput,
  type DetectAuthoritiesInput,
  type ExtractInput,
  type PageNumbersInput,
  type ProductionSetInput,
  type SplitInput,
} from "./tools/legal.js";

import {
  handleRedact,
  redactInputSchema,
  redactOutputSchema,
  type RedactInput,
} from "./tools/redact.js";
import {
  addCommentInputSchema,
  addCommentOutputSchema,
  handleAddComment,
  handleHighlightText,
  handleLocateText,
  handleStrikethroughText,
  handleUnderlineText,
  highlightTextInputSchema,
  highlightTextOutputSchema,
  locateTextInputSchema,
  locateTextOutputSchema,
  strikethroughTextInputSchema,
  strikethroughTextOutputSchema,
  underlineTextInputSchema,
  underlineTextOutputSchema,
  type AddCommentInput,
  type HighlightTextInput,
  type LocateTextInput,
  type StrikethroughTextInput,
  type UnderlineTextInput,
} from "./tools/annotate.js";
import {
  filingPacketInputSchema,
  filingPacketOutputSchema,
  filingInputSchema,
  filingOutputSchema,
  handleBuildFilingPacket,
  handlePrepareForFiling,
  type FilingPacketInput,
  type FilingInput,
} from "./tools/filing.js";
// Togavsu: one-shot handlers for the PDF/A, replace text and table of authorities ops.
import {
  handlePdfAConvertOneShot,
  handleReplaceTextOneShot,
  handleTableOfAuthoritiesOneShot,
  type PdfAConvertOneShotInput,
  type ReplaceTextOneShotInput,
  type TableOfAuthoritiesOneShotInput,
} from "./tools/agentOps.js";

const WRITE_TOOL_ANNOTATIONS = {
  readOnlyHint: false,
  destructiveHint: false,
  idempotentHint: false,
  openWorldHint: false,
} as const;

const SERVER_NAME = "raiopdf-mcp";
const SERVER_VERSION = "0.1.0";

export type ToolDependencies = {
  engineHandle: EngineHandle;
  isEnabled: () => Promise<boolean>;
};

export function createDefaultDependencies(): ToolDependencies {
  return {
    engineHandle: defaultEngineHandle,
    isEnabled,
  };
}

export function registerTools(server: McpServer, dependencies: ToolDependencies): void {
  // Every tool goes through `register` so the listing below can advertise the
  // same zod shapes in the JSON Schema dialect clients actually accept — see
  // `installToolListing`.
  const listing: ToolListingEntry[] = [];
  const register: McpServer["registerTool"] = (name, config, cb) => {
    listing.push({
      name,
      title: config.title,
      description: config.description,
      // The SDK types these for zod v3 or v4; this package registers zod v4 shapes only.
      inputSchema: config.inputSchema as ToolShape | undefined,
      outputSchema: config.outputSchema as ToolShape | undefined,
      annotations: config.annotations,
    });
    return server.registerTool(name, config, cb);
  };

  register(
    "raiopdf_health",
    {
      title: "RaioPDF health",
      description: "Checks the RaioPDF engine host health endpoint.",
      inputSchema: healthInputSchema,
      outputSchema: healthOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(dependencies, async () => await handleHealth(dependencies.engineHandle)),
  );

  register(
    "raiopdf_diagnostics",
    {
      title: "RaioPDF diagnostics",
      description:
        "Reads RaioPDF's own recent diagnostics — app, desktop-engine and MCP-engine-host log tails, version and platform — already scrubbed of file paths, file names and email addresses. Use this instead of reading RaioPDF's log files directly: the raw logs are not scrubbed. Pass the correlation id from an error message (e.g. d-1a2b3c4d) to locate a specific failure.",
      inputSchema: diagnosticsInputSchema,
      outputSchema: diagnosticsOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(dependencies, async ({ reference }) => await handleDiagnostics(reference)),
  );

  register(
    "pdf_page_count",
    {
      title: "PDF page count",
      description: "Counts pages in an absolute local PDF path.",
      inputSchema: pageCountInputSchema,
      outputSchema: pageCountOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(
      dependencies,
      async (input: PageCountInput) => await handlePageCount(input, dependencies.engineHandle),
    ),
  );

  register(
    "ocr_pdf",
    {
      title: "OCR PDF",
      description: "Makes a scanned PDF searchable via on-device OCR. Writes a new file.",
      inputSchema: ocrInputSchema,
      outputSchema: ocrOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: OcrInput) => await handleOcr(input, dependencies.engineHandle),
    ),
  );

  register(
    "merge_pdfs",
    {
      title: "Merge PDFs",
      description: "Concatenates two or more PDFs, in order, into one new file.",
      inputSchema: mergeInputSchema,
      outputSchema: mergeOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: MergeInput) => await handleMerge(input, dependencies.engineHandle),
    ),
  );

  register(
    "rotate_pages",
    {
      title: "Rotate pages",
      description: "Rotates selected pages (or all) by a multiple of 90°. Writes a new file.",
      inputSchema: rotateInputSchema,
      outputSchema: rotateOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: RotateInput) => await handleRotate(input, dependencies.engineHandle),
    ),
  );

  register(
    "compress_pdf",
    {
      title: "Compress PDF",
      description: "Creates a smaller copy of a PDF. Writes a new file.",
      inputSchema: compressInputSchema,
      outputSchema: compressOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: CompressInput) => await handleCompress(input, dependencies.engineHandle),
    ),
  );

  register(
    "remove_encryption",
    {
      title: "Remove PDF encryption",
      description:
        "Removes PDF password/encryption using a sensitive password parameter, then writes a new file. The password is never echoed in results.",
      inputSchema: removeEncryptionInputSchema,
      outputSchema: removeEncryptionOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: RemoveEncryptionInput) =>
        await handleRemoveEncryption(input, dependencies.engineHandle),
    ),
  );

  register(
    "sanitize_pdf",
    {
      title: "Sanitize PDF",
      description:
        "Removes active/embedded content (JavaScript, attachments, external links). Writes a new file.",
      inputSchema: sanitizeInputSchema,
      outputSchema: sanitizeOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: SanitizeInput) => await handleSanitize(input, dependencies.engineHandle),
    ),
  );

  register(
    "scrub_metadata",
    {
      title: "Scrub metadata",
      description: "Removes document metadata (author, title, producer, etc.). Writes a new file.",
      inputSchema: scrubMetadataInputSchema,
      outputSchema: scrubMetadataOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: ScrubMetadataInput) =>
        await handleScrubMetadata(input, dependencies.engineHandle),
    ),
  );

  register(
    "build_exhibit_binder",
    {
      title: "Build exhibit binder",
      description:
        "Assembles a main document with ordered, labeled exhibits into one bookmarked binder (optional slip sheets + exhibit stamps). Writes a new file.",
      inputSchema: binderInputSchema,
      outputSchema: binderOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: BinderInput) => await handleBinder(input, dependencies.engineHandle),
    ),
  );

  register(
    "build_cover_page",
    {
      title: "Build court caption cover page",
      description:
        "Generates a court caption/cover page from the case details you provide. This is a document-drafting tool, not legal advice; review before filing. Writes a new file.",
      inputSchema: coverPageInputSchema,
      outputSchema: coverPageOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: CoverPageInput) =>
        await handleBuildCoverPage(input, dependencies.engineHandle),
    ),
  );

  register(
    "detect_authorities",
    {
      title: "Detect legal authorities",
      description:
        "Detect the legal authorities (cases, statutes, rules, constitutional provisions) a PDF cites, with the pages each appears on. Read-only — inspects the document, never changes it. Deterministic pattern matching, not legal advice; review before relying on it.",
      inputSchema: detectAuthoritiesInputSchema,
      outputSchema: detectAuthoritiesOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(
      dependencies,
      async (input: DetectAuthoritiesInput) =>
        await handleDetectAuthorities(input, dependencies.engineHandle),
    ),
  );

  register(
    "bates_stamp",
    {
      title: "Bates stamp",
      description: "Stamps sequential Bates numbers across a single PDF. Writes a new file.",
      inputSchema: batesInputSchema,
      outputSchema: batesOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: BatesInput) => await handleBates(input, dependencies.engineHandle),
    ),
  );

  register(
    "bates_stamp_folder",
    {
      title: "Bates stamp a document set",
      description:
        "Stamps one continuous Bates sequence across an ordered set of files, writing one stamped copy per input into an output directory.",
      inputSchema: batesFolderInputSchema,
      outputSchema: batesFolderOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: BatesFolderInput) =>
        await handleBatesFolder(input, dependencies.engineHandle),
    ),
  );

  register(
    "build_production_set",
    {
      title: "Build production set",
      description:
        "Builds a Bates-stamped discovery production package with upload files, production index, manifest, checksums, optional volumes, optional combined PDF, and an optional litigation load file (production.dat, includeLoadFiles). Detects duplicate sources and reports them (duplicateGroups/duplicateCount); duplicateHandling controls whether every occurrence is produced (default) or only the first. Per-source status marks a document withhold (its own bytes are never produced; requires privilegeAsserted) or produce-redacted (produced normally -- this tool applies no redaction itself); either writes a draft-privilege-log.csv (withheldCount/redactedCount/privilegeLogLocation) that is NOT ready to serve without manual completion. How a withheld document's place is represented is controlled by withheldHandling: the default \"slip-sheet\" puts a Bates-stamped placeholder in its position (appearing in upload/, the index, and the DAT, consuming one Bates number), while \"omit\" leaves it out entirely, consuming none.",
      inputSchema: productionSetInputSchema,
      outputSchema: productionSetOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: ProductionSetInput) =>
        await handleProductionSet(input, dependencies.engineHandle),
    ),
  );

  register(
    "batch_cleanup",
    {
      title: "Batch cleanup PDFs",
      description:
        "Runs a serial batch OCR/cleanup worklist and writes a package with cleaned PDFs in upload/, batch-report.pdf, manifest JSON, and checksums.",
      inputSchema: batchCleanupInputSchema,
      outputSchema: batchCleanupOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: BatchCleanupInput) =>
        await handleBatchCleanup(input, dependencies.engineHandle),
    ),
  );

  register(
    "page_numbers",
    {
      title: "Add page numbers",
      description: "Stamps page numbers on selected pages (or all). Writes a new file.",
      inputSchema: pageNumbersInputSchema,
      outputSchema: pageNumbersOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: PageNumbersInput) =>
        await handlePageNumbers(input, dependencies.engineHandle),
    ),
  );

  register(
    "split_pdf",
    {
      title: "Split PDF by size",
      description:
        "Splits a PDF at page boundaries into parts under a byte cap, writing the parts into an output directory.",
      inputSchema: splitInputSchema,
      outputSchema: splitOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: SplitInput) => await handleSplit(input, dependencies.engineHandle),
    ),
  );

  register(
    "extract_pages",
    {
      title: "Extract pages",
      description: "Keeps only the selected pages (in document order). Writes a new file.",
      inputSchema: extractInputSchema,
      outputSchema: extractOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: ExtractInput) => await handleExtract(input, dependencies.engineHandle),
    ),
  );

  register(
    "redact_terms",
    {
      title: "Redact terms",
      description:
        "Redacts text terms by rasterizing the pages so the text is truly removed, then verifies no term remains extractable. Writes a new file only if verification passes.",
      inputSchema: redactInputSchema,
      outputSchema: redactOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: RedactInput) => await handleRedact(input, dependencies.engineHandle),
    ),
  );

  register(
    "locate_text",
    {
      title: "Locate PDF text",
      description:
        "Finds text in a PDF text layer and returns page indexes, snippets, and PDF user-space rectangles for annotation.",
      inputSchema: locateTextInputSchema,
      outputSchema: locateTextOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(
      dependencies,
      async (input: LocateTextInput) =>
        await handleLocateText(input, dependencies.engineHandle),
    ),
  );

  register(
    "highlight_text",
    {
      title: "Highlight PDF text",
      description:
        "Adds live editable highlight annotations from a quote or rectangles returned by locate_text. Writes a new file.",
      inputSchema: highlightTextInputSchema,
      outputSchema: highlightTextOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: HighlightTextInput) =>
        await handleHighlightText(input, dependencies.engineHandle),
    ),
  );

  register(
    "underline_text",
    {
      title: "Underline PDF text",
      description:
        "Adds live editable underline annotations from a quote or rectangles returned by locate_text. Writes a new file.",
      inputSchema: underlineTextInputSchema,
      outputSchema: underlineTextOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: UnderlineTextInput) =>
        await handleUnderlineText(input, dependencies.engineHandle),
    ),
  );

  register(
    "strikethrough_text",
    {
      title: "Strikethrough PDF text",
      description:
        "Adds live editable strikethrough annotations from a quote or rectangles returned by locate_text. Writes a new file.",
      inputSchema: strikethroughTextInputSchema,
      outputSchema: strikethroughTextOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: StrikethroughTextInput) =>
        await handleStrikethroughText(input, dependencies.engineHandle),
    ),
  );

  register(
    "add_comment",
    {
      title: "Add PDF comment",
      description:
        "Adds a live editable sticky-note comment anchored by text or by a page/point. Writes a new file.",
      inputSchema: addCommentInputSchema,
      outputSchema: addCommentOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: AddCommentInput) =>
        await handleAddComment(input, dependencies.engineHandle),
    ),
  );

  register(
    "prepare_for_filing",
    {
      title: "E-filing preflight",
      description:
        "Checks a PDF against a jurisdiction's e-filing rules (page size, orientation, searchable text, file-size caps, PDF/A) and returns each check with its rule citation plus a guidance disclaimer. Read-only — does not modify the file.",
      inputSchema: filingInputSchema,
      outputSchema: filingOutputSchema,
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
        openWorldHint: false,
      },
    },
    withGate(
      dependencies,
      async (input: FilingInput) =>
        await handlePrepareForFiling(input, dependencies.engineHandle),
    ),
  );

  register(
    "build_filing_packet",
    {
      title: "Build filing packet",
      description:
        "Builds a Prepare for Filing packet package from ordered PDFs with upload files, manifest PDF, machine JSON, checksums, selection preflight checks, and optional combined-PDF mode.",
      inputSchema: filingPacketInputSchema,
      outputSchema: filingPacketOutputSchema,
      annotations: WRITE_TOOL_ANNOTATIONS,
    },
    withGate(
      dependencies,
      async (input: FilingPacketInput) =>
        await handleBuildFilingPacket(input, dependencies.engineHandle),
    ),
  );

  installToolListing(server, listing);
}

export function withGate<Args>(
  dependencies: ToolDependencies,
  handler: (args: Args) => Promise<StructuredToolResult>,
): (args: Args) => Promise<StructuredToolResult> {
  return async (args: Args) => {
    if (!(await dependencies.isEnabled())) {
      return errorResult(
        "MCP_DISABLED",
        `RaioPDF MCP is disabled. Flag path: ${enableFlagPath()}.`,
        ENABLE_ACTION,
      );
    }

    try {
      return await handler(args);
    } catch (error) {
      return toolError(error);
    }
  };
}

export function createServer(dependencies = createDefaultDependencies()): McpServer {
  const server = new McpServer({
    name: SERVER_NAME,
    version: SERVER_VERSION,
  });

  registerTools(server, dependencies);

  return server;
}

async function main(): Promise<void> {
  const dependencies = createDefaultDependencies();
  const server = createServer(dependencies);
  const transport = new StdioServerTransport();

  installShutdownHandlers(server, transport, dependencies.engineHandle);
  await server.connect(transport);
}

// Togavsu: every MCP tool also runs in one-shot mode, so a host with no MCP
// client (the Togavsu PDF module's raio-serverd) can call any of them with a JSON
// request on stdin. Inputs are checked against the tool's own MCP input schema,
// and the handlers keep their own path checks (paths.ts). As before, the MCP
// enable gate does not apply to one-shot runs: the host decides who may call.
type OneShotTool = {
  inputSchema: ToolShape;
  run: (input: never, engineHandle: EngineHandle) => Promise<StructuredToolResult>;
};

function oneShotTool<Input>(
  inputSchema: ToolShape,
  run: (input: Input, engineHandle: EngineHandle) => Promise<StructuredToolResult>,
): OneShotTool {
  return { inputSchema, run: run as OneShotTool["run"] };
}

export const ONE_SHOT_MCP_TOOLS: Readonly<Record<string, OneShotTool>> = {
  raiopdf_health: oneShotTool(healthInputSchema, async (_input: unknown, engine) =>
    await handleHealth(engine)),
  raiopdf_diagnostics: oneShotTool(
    diagnosticsInputSchema,
    async ({ reference }: { reference?: string }) => await handleDiagnostics(reference),
  ),
  pdf_page_count: oneShotTool(pageCountInputSchema, async (input: PageCountInput, engine) =>
    await handlePageCount(input, engine)),
  ocr_pdf: oneShotTool(ocrInputSchema, async (input: OcrInput, engine) =>
    await handleOcr(input, engine)),
  merge_pdfs: oneShotTool(mergeInputSchema, async (input: MergeInput, engine) =>
    await handleMerge(input, engine)),
  rotate_pages: oneShotTool(rotateInputSchema, async (input: RotateInput, engine) =>
    await handleRotate(input, engine)),
  compress_pdf: oneShotTool(compressInputSchema, async (input: CompressInput, engine) =>
    await handleCompress(input, engine)),
  remove_encryption: oneShotTool(
    removeEncryptionInputSchema,
    async (input: RemoveEncryptionInput, engine) => await handleRemoveEncryption(input, engine),
  ),
  sanitize_pdf: oneShotTool(sanitizeInputSchema, async (input: SanitizeInput, engine) =>
    await handleSanitize(input, engine)),
  scrub_metadata: oneShotTool(scrubMetadataInputSchema, async (input: ScrubMetadataInput, engine) =>
    await handleScrubMetadata(input, engine)),
  build_exhibit_binder: oneShotTool(binderInputSchema, async (input: BinderInput, engine) =>
    await handleBinder(input, engine)),
  build_cover_page: oneShotTool(coverPageInputSchema, async (input: CoverPageInput, engine) =>
    await handleBuildCoverPage(input, engine)),
  detect_authorities: oneShotTool(
    detectAuthoritiesInputSchema,
    async (input: DetectAuthoritiesInput, engine) => await handleDetectAuthorities(input, engine),
  ),
  bates_stamp: oneShotTool(batesInputSchema, async (input: BatesInput, engine) =>
    await handleBates(input, engine)),
  bates_stamp_folder: oneShotTool(batesFolderInputSchema, async (input: BatesFolderInput, engine) =>
    await handleBatesFolder(input, engine)),
  build_production_set: oneShotTool(
    productionSetInputSchema,
    async (input: ProductionSetInput, engine) => await handleProductionSet(input, engine),
  ),
  batch_cleanup: oneShotTool(batchCleanupInputSchema, async (input: BatchCleanupInput, engine) =>
    await handleBatchCleanup(input, engine)),
  page_numbers: oneShotTool(pageNumbersInputSchema, async (input: PageNumbersInput, engine) =>
    await handlePageNumbers(input, engine)),
  split_pdf: oneShotTool(splitInputSchema, async (input: SplitInput, engine) =>
    await handleSplit(input, engine)),
  extract_pages: oneShotTool(extractInputSchema, async (input: ExtractInput, engine) =>
    await handleExtract(input, engine)),
  redact_terms: oneShotTool(redactInputSchema, async (input: RedactInput, engine) =>
    await handleRedact(input, engine)),
  locate_text: oneShotTool(locateTextInputSchema, async (input: LocateTextInput, engine) =>
    await handleLocateText(input, engine)),
  highlight_text: oneShotTool(highlightTextInputSchema, async (input: HighlightTextInput, engine) =>
    await handleHighlightText(input, engine)),
  underline_text: oneShotTool(underlineTextInputSchema, async (input: UnderlineTextInput, engine) =>
    await handleUnderlineText(input, engine)),
  strikethrough_text: oneShotTool(
    strikethroughTextInputSchema,
    async (input: StrikethroughTextInput, engine) => await handleStrikethroughText(input, engine),
  ),
  add_comment: oneShotTool(addCommentInputSchema, async (input: AddCommentInput, engine) =>
    await handleAddComment(input, engine)),
  prepare_for_filing: oneShotTool(filingInputSchema, async (input: FilingInput, engine) =>
    await handlePrepareForFiling(input, engine)),
  build_filing_packet: oneShotTool(
    filingPacketInputSchema,
    async (input: FilingPacketInput, engine) => await handleBuildFilingPacket(input, engine),
  ),
};

/**
 * The one-shot tools the desktop shell has always called with its own request
 * shapes. They keep running without the MCP schema check so the shell's
 * requests behave exactly as before.
 */
const SHELL_ONE_SHOT_TOOLS: Readonly<Record<string, OneShotTool["run"]>> = {
  build_production_set: async (input: ProductionSetInput, engine: EngineHandle) =>
    await handleProductionSet(input, engine),
  batch_cleanup: async (input: BatchCleanupInput, engine: EngineHandle) =>
    await handleBatchCleanup(input, engine),
  build_filing_packet: async (input: FilingPacketInput, engine: EngineHandle) =>
    await handleBuildFilingPacket(input, engine),
  build_binder: async (input: BuildBinderOneShotInput) => await handleBuildBinderOneShot(input),
  apply_edits: async (input: ApplyEditsOneShotInput) => await handleApplyEditsOneShot(input),
  // Togavsu: one-shot ops for the module's agent API (/ops/pdfa_convert, replace_text, table_of_authorities).
  pdfa_convert: async (input: PdfAConvertOneShotInput, engine: EngineHandle) =>
    await handlePdfAConvertOneShot(input, engine),
  replace_text: async (input: ReplaceTextOneShotInput, engine: EngineHandle) =>
    await handleReplaceTextOneShot(input, engine),
  table_of_authorities: async (input: TableOfAuthoritiesOneShotInput) =>
    await handleTableOfAuthoritiesOneShot(input),
} as Record<string, OneShotTool["run"]>;

export function isOneShotTool(toolName: string | undefined): toolName is string {
  return toolName !== undefined
    && (Object.hasOwn(SHELL_ONE_SHOT_TOOLS, toolName) || Object.hasOwn(ONE_SHOT_MCP_TOOLS, toolName));
}

export type OneShotOutcome = {
  /** True when the tool threw; the runtime then writes to stderr and exits 1. */
  thrown: boolean;
  result: StructuredToolResult;
};

// Togavsu: tools that read a court pack from @raiopdf/rules and accept a module-supplied
// firmPack envelope ({id, source, pack, firm_values}) in one-shot mode.
const FIRM_PACK_ONE_SHOT_TOOLS: ReadonlySet<string> = new Set([
  "prepare_for_filing",
  "build_filing_packet",
  "batch_cleanup",
]);

interface OneShotFirmPackValue {
  pointer: string;
  value: unknown;
  changed_by: string;
  changed_by_name?: string | undefined;
  changed_at: string;
}

interface OneShotFirmPackEnvelope {
  id: string;
  source: string;
  pack: unknown;
  firm_values: readonly OneShotFirmPackValue[];
}

function installOneShotFirmPack(
  raw: unknown,
): { ok: true; restore: () => void } | { ok: false; result: StructuredToolResult } {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return {
      ok: false,
      result: errorResult("INVALID_ARGUMENT", "firmPack must be a JSON object."),
    };
  }
  const envelope = raw as Partial<OneShotFirmPackEnvelope>;
  if (
    typeof envelope.id !== "string" ||
    envelope.id.length === 0 ||
    (envelope.source !== "bundled" && envelope.source !== "firm") ||
    !Array.isArray(envelope.firm_values)
  ) {
    return {
      ok: false,
      result: errorResult("INVALID_ARGUMENT", "firmPack is missing id, source, or firm_values."),
    };
  }
  const overrides: FirmOverride[] = [];
  for (const entry of envelope.firm_values) {
    if (
      !entry ||
      typeof entry !== "object" ||
      typeof entry.pointer !== "string" ||
      typeof entry.changed_by !== "string" ||
      typeof entry.changed_at !== "string"
    ) {
      return {
        ok: false,
        result: errorResult("INVALID_ARGUMENT", "firmPack.firm_values contains a malformed entry."),
      };
    }
    const name =
      typeof entry.changed_by_name === "string" && entry.changed_by_name.trim().length > 0
        ? entry.changed_by_name.trim()
        : entry.changed_by;
    overrides.push({
      pointer: entry.pointer,
      value: entry.value,
      changedBy: name,
      changedAt: entry.changed_at,
    });
  }
  try {
    const merged = envelope.source === "firm"
      ? applyFirmOverrides(validateJurisdictionPack(envelope.pack, `firm pack ${envelope.id}`), overrides)
      : effectivePackFromBundledJson(envelope.pack, overrides);
    if (!merged.ok) {
      return {
        ok: false,
        result: errorResult(
          "INVALID_ARGUMENT",
          `The ${envelope.id} court pack could not be merged with firm values: ${merged.errors.map((e) => e.reason).join("; ")}`,
        ),
      };
    }
    return { ok: true, restore: registerEffectivePack(merged.pack) };
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    return {
      ok: false,
      result: errorResult("INVALID_ARGUMENT", `Invalid court pack ${envelope.id}: ${message}`),
    };
  }
}

export async function runOneShotTool(
  toolName: string | undefined,
  input: unknown,
  engineHandle: EngineHandle = defaultEngineHandle,
): Promise<OneShotOutcome> {
  if (!isOneShotTool(toolName)) {
    throw new Error(`Unsupported one-shot tool: ${toolName ?? "(missing)"}`);
  }

  let effectiveInput = input;
  let restoreFirmPack: (() => void) | undefined;
  if (
    FIRM_PACK_ONE_SHOT_TOOLS.has(toolName) &&
    input !== null &&
    typeof input === "object" &&
    !Array.isArray(input) &&
    Object.hasOwn(input, "firmPack")
  ) {
    const copy = { ...(input as Record<string, unknown>) };
    const rawFirmPack = copy["firmPack"];
    delete copy["firmPack"];
    effectiveInput = copy;
    if (rawFirmPack !== undefined && rawFirmPack !== null) {
      const installed = installOneShotFirmPack(rawFirmPack);
      if (!installed.ok) {
        return { thrown: false, result: installed.result };
      }
      restoreFirmPack = installed.restore;
    }
  }

  try {
    const shellRun = Object.hasOwn(SHELL_ONE_SHOT_TOOLS, toolName)
      ? SHELL_ONE_SHOT_TOOLS[toolName]
      : undefined;
    if (shellRun) {
      return { thrown: false, result: await shellRun(effectiveInput as never, engineHandle) };
    }

    const tool = ONE_SHOT_MCP_TOOLS[toolName] as OneShotTool;
    const schema = tool.inputSchema instanceof z.ZodType
      ? tool.inputSchema
      : z.object(tool.inputSchema);
    const parsed = schema.safeParse(effectiveInput);
    if (!parsed.success) {
      return {
        thrown: false,
        result: errorResult(
          "INVALID_ARGUMENT",
          `Invalid ${toolName} input: ${parsed.error.issues
            .map((issue) => `${issue.path.join(".") || "(input)"}: ${issue.message}`)
            .join("; ")}`,
          "Send the fields the tool's input schema lists.",
        ),
      };
    }
    return { thrown: false, result: await tool.run(parsed.data as never, engineHandle) };
  } catch (error) {
    return { thrown: true, result: toolError(error) };
  } finally {
    restoreFirmPack?.();
  }
}

async function runOneShot(toolName: string | undefined): Promise<void> {
  const input = JSON.parse(await readStdin()) as unknown;

  if (!isOneShotTool(toolName)) {
    throw new Error(`Unsupported one-shot tool: ${toolName ?? "(missing)"}`);
  }

  try {
    const outcome = await runOneShotTool(toolName, input, defaultEngineHandle);
    if (outcome.thrown) {
      console.error(JSON.stringify(outcome.result.structuredContent));
      process.exitCode = 1;
    } else {
      console.log(JSON.stringify(outcome.result.structuredContent));
    }
  } finally {
    // Togavsu: stop an engine host a tool started, so the process can exit.
    await defaultEngineHandle.dispose();
  }
}

async function readStdin(): Promise<string> {
  process.stdin.setEncoding("utf8");
  let contents = "";

  for await (const chunk of process.stdin) {
    contents += chunk;
  }

  return contents;
}

function toolError(error: unknown): StructuredToolResult {
  if (error instanceof PathPolicyError) {
    return errorResult("PATH_POLICY", error.message, error.action);
  }

  const message = error instanceof Error ? error.message : "Unknown RaioPDF engine error.";

  return errorResult(
    "ENGINE_ERROR",
    message,
    "Confirm RaioPDF's engine payload is installed and try again.",
  );
}

function installShutdownHandlers(
  server: McpServer,
  transport: StdioServerTransport,
  engineHandle: EngineHandle,
): void {
  const dispose = (): void => {
    void engineHandle.dispose();
  };
  let shuttingDown = false;
  const shutdown = (): void => {
    if (shuttingDown) {
      return;
    }
    shuttingDown = true;
    void server.close().finally(() => {
      void engineHandle.dispose().finally(() => {
        process.exit(0);
      });
    });
  };
  const previousClose = transport.onclose;

  transport.onclose = () => {
    previousClose?.();
    // shutdown() disposes the engine itself; don't stop it twice.
    if (!shuttingDown) {
      dispose();
    }
  };

  process.once("SIGINT", shutdown);
  process.once("SIGTERM", shutdown);
  process.once("beforeExit", dispose);
  process.once("exit", dispose);
  // The SDK's stdio transport never reports a client that simply closes the
  // pipe, so without this the connector (and the engine host + JVM it owns)
  // outlives every AI-client restart. stdin ending is the client going away.
  process.stdin.once("end", shutdown);
  process.stdin.once("close", shutdown);
}

function isMainModule(): boolean {
  const entry = process.argv[1];
  if (entry === undefined) {
    return false;
  }
  const modulePath = fileURLToPath(import.meta.url);
  // When launched via the declared `raiopdf-mcp` bin, argv[1] is usually a
  // symlink into node_modules/.bin; dereference it so the CLI actually starts.
  try {
    return realpathSync(entry) === modulePath;
  } catch {
    return path.resolve(entry) === modulePath;
  }
}

if (isMainModule()) {
  const invocation = parseOneShotInvocation(process.argv);
  const entrypoint = invocation.oneShot
    ? () => runOneShot(invocation.toolName)
    : main;

  entrypoint().catch((error: unknown) => {
    console.error(error);
    process.exit(1);
  });
}
