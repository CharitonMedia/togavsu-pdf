// Togavsu: one-shot handlers for the agent API ops that reuse RaioPDF's
// SidecarPdfEngine (convertToPdfA, replaceText) and LocalPdfEngine/rules
// (table_of_authorities) so agents share the exact path the UI uses.
import { promises as fs } from "node:fs";
import {
  PdfEngineError,
  type PdfAFlavor,
  type PdfAuthorityEntry,
  type PdfDocumentHandle,
  type PdfPageSelection,
  type PdfReplaceTextOperation,
  type PdfReplaceTextOptions,
  type PdfTableOfAuthoritiesOptions,
} from "@raiopdf/engine-api";
import { drawToaPages } from "@raiopdf/engine-local";
import {
  authoritiesGarbleGate,
  buildDocumentFacts,
  detectAuthorities,
  reporterTable,
  type AuthorityKind,
} from "@raiopdf/rules";
import { getLocalEngine, type EngineHandle } from "../engine.js";
import { successResult, type StructuredToolResult } from "../format.js";
import { prepareOutput } from "../paths.js";
import { extractPageTextByPage, extractTextLayerCoverage } from "../pdfjs-node.js";

function opError(code: string, message: string, action?: string): StructuredToolResult {
  const error = {
    code,
    message,
    ...(action ? { action } : {}),
  };
  return {
    isError: true,
    content: [{ type: "text", text: action ? `${message} ${action}` : message }],
    structuredContent: {
      ok: false,
      error,
    },
  };
}

const VALID_PDFA_FLAVORS: readonly PdfAFlavor[] = ["pdfa-1", "pdfa-2b", "pdfa-3b"];
const VALID_AUTHORITY_KINDS: readonly AuthorityKind[] = [
  "case",
  "statute",
  "rule",
  "constitutional",
  "other",
];

function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024) {
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }
  return `${bytes} bytes`;
}

async function checkInputFile(
  inputPath: string,
  op: string,
  maxInputBytes: number,
): Promise<StructuredToolResult | null> {
  const stats = await fs.stat(inputPath).catch((error: unknown) => {
    throw new Error(`Input PDF is not accessible: ${inputPath}.`, { cause: error });
  });
  if (!stats.isFile()) {
    return opError("INVALID_ARGUMENT", `Input path is not a regular file: ${inputPath}.`);
  }
  if (stats.size > maxInputBytes) {
    return opError(
      "INVALID_ARGUMENT",
      `Input PDF is too large for ${op} (${formatBytes(stats.size)}).`,
      `Choose a PDF at or below ${formatBytes(maxInputBytes)}.`,
    );
  }
  return null;
}

export interface PdfAConvertOneShotInput {
  inputPath: string;
  outputPath: string;
  flavor?: PdfAFlavor | undefined;
  strict?: boolean | undefined;
  maxInputBytes: number;
}

export async function handlePdfAConvertOneShot(
  input: PdfAConvertOneShotInput,
  engineHandle: EngineHandle,
): Promise<StructuredToolResult> {
  const refused = await checkInputFile(input.inputPath, "pdfa_convert", input.maxInputBytes);
  if (refused) {
    return refused;
  }
  const flavor: PdfAFlavor = input.flavor ?? "pdfa-2b";
  if (!VALID_PDFA_FLAVORS.includes(flavor)) {
    return opError(
      "INVALID_ARGUMENT",
      `Unsupported PDF/A flavor "${String(flavor)}". Choose pdfa-1, pdfa-2b, or pdfa-3b.`,
    );
  }
  const strict = input.strict === true;

  const output = await prepareOutput(input.outputPath);
  const opened: PdfDocumentHandle[] = [];
  let engine: Awaited<ReturnType<EngineHandle["getEngine"]>> | undefined;
  let produced: PdfDocumentHandle | undefined;

  try {
    engine = await engineHandle.getEngine();
    const bytes = new Uint8Array(await fs.readFile(input.inputPath));
    const doc = await engine.open(bytes);
    opened.push(doc);
    produced = await engine.convertToPdfA(doc, { flavor, strict });
    await output.write(await engine.saveToBytes(produced));
    await output.commit();

    return successResult(
      `Converted PDF to ${flavor} into ${input.outputPath}.`,
      { output: output.outputPath, flavor, strict },
    );
  } catch (error) {
    await output.abort();
    if (error instanceof PdfEngineError) {
      return opError(error.code, error.message);
    }
    throw error;
  } finally {
    if (engine !== undefined) {
      if (produced !== undefined && !opened.includes(produced)) {
        opened.push(produced);
      }
      for (const handle of opened) {
        await engine.close(handle).catch(() => undefined);
      }
    }
  }
}

export interface ReplaceTextOneShotInput {
  inputPath: string;
  outputPath: string;
  operations: readonly PdfReplaceTextOperation[];
  wholeWord?: boolean | undefined;
  pageIndexes?: PdfPageSelection | undefined;
  allowSignatureInvalidation?: boolean | undefined;
  allowPdfAIdentificationRemoval?: boolean | undefined;
  maxInputBytes: number;
}

export async function handleReplaceTextOneShot(
  input: ReplaceTextOneShotInput,
  engineHandle: EngineHandle,
): Promise<StructuredToolResult> {
  const refused = await checkInputFile(input.inputPath, "replace_text", input.maxInputBytes);
  if (refused) {
    return refused;
  }
  if (!Array.isArray(input.operations) || input.operations.length === 0) {
    return opError("INVALID_ARGUMENT", "replace_text requires at least one replacement operation.");
  }
  for (const op of input.operations) {
    if (typeof op?.find !== "string" || op.find.length === 0 || typeof op.replace !== "string") {
      return opError(
        "INVALID_ARGUMENT",
        "Each replace_text operation requires a non-empty find string and a replace string.",
      );
    }
  }

  const options: PdfReplaceTextOptions = {
    operations: input.operations,
    wholeWord: input.wholeWord ?? false,
    pageIndexes: input.pageIndexes ?? "all",
    ...(input.allowSignatureInvalidation === undefined
      ? {}
      : { allowSignatureInvalidation: input.allowSignatureInvalidation }),
    ...(input.allowPdfAIdentificationRemoval === undefined
      ? {}
      : { allowPdfAIdentificationRemoval: input.allowPdfAIdentificationRemoval }),
  };

  const output = await prepareOutput(input.outputPath);
  const opened: PdfDocumentHandle[] = [];
  let engine: Awaited<ReturnType<EngineHandle["getEngine"]>> | undefined;
  let produced: PdfDocumentHandle | undefined;

  try {
    engine = await engineHandle.getEngine();
    const bytes = new Uint8Array(await fs.readFile(input.inputPath));
    const doc = await engine.open(bytes);
    opened.push(doc);
    const result = await engine.replaceText(doc, options);
    produced = result.document;
    await output.write(await engine.saveToBytes(produced));
    await output.commit();

    return successResult(
      `Applied ${input.operations.length} text replacement${input.operations.length === 1 ? "" : "s"} into ${input.outputPath}.`,
      { output: output.outputPath, warnings: result.warnings },
    );
  } catch (error) {
    await output.abort();
    if (error instanceof PdfEngineError) {
      return opError(error.code, error.message);
    }
    throw error;
  } finally {
    if (engine !== undefined) {
      if (produced !== undefined && !opened.includes(produced)) {
        opened.push(produced);
      }
      for (const handle of opened) {
        await engine.close(handle).catch(() => undefined);
      }
    }
  }
}

export interface TableOfAuthoritiesOneShotInput {
  inputPath: string;
  outputPath: string;
  entries?: readonly PdfAuthorityEntry[] | undefined;
  title?: string | undefined;
  passimThreshold?: number | undefined;
  prepend?: boolean | undefined;
  maxInputBytes: number;
}

export async function handleTableOfAuthoritiesOneShot(
  input: TableOfAuthoritiesOneShotInput,
): Promise<StructuredToolResult> {
  const refused = await checkInputFile(input.inputPath, "table_of_authorities", input.maxInputBytes);
  if (refused) {
    return refused;
  }
  if (
    input.passimThreshold !== undefined &&
    (!Number.isInteger(input.passimThreshold) || input.passimThreshold < 0)
  ) {
    return opError("INVALID_ARGUMENT", "passimThreshold must be a non-negative integer.");
  }

  const bytes = new Uint8Array(await fs.readFile(input.inputPath));
  let entries: PdfAuthorityEntry[];

  if (input.entries !== undefined) {
    if (!Array.isArray(input.entries)) {
      return opError("INVALID_ARGUMENT", "entries must be an array of authority entries.");
    }
    entries = [];
    for (const entry of input.entries) {
      if (
        !entry ||
        !VALID_AUTHORITY_KINDS.includes(entry.kind) ||
        typeof entry.citation !== "string" ||
        entry.citation.trim().length === 0 ||
        !Array.isArray(entry.pages) ||
        entry.pages.length === 0 ||
        entry.pages.some((page: unknown) => typeof page !== "number" || !Number.isInteger(page) || page <= 0)
      ) {
        return opError(
          "INVALID_ARGUMENT",
          "Each authority entry needs a valid kind, non-empty citation, and positive 1-based pages.",
        );
      }
      entries.push({
        kind: entry.kind,
        citation: entry.citation.trim(),
        pages: entry.pages,
      });
    }
  } else {
    const facts = await buildDocumentFacts(bytes, {
      textExtractor: {
        extractTextLayerCoverage,
        extractPageTextByPage,
      },
    });
    const gate = authoritiesGarbleGate(facts);
    if (gate.blocked) {
      return opError(
        "GARBLED_TEXT",
        gate.guidance ??
          "The document's hidden searchable text looks garbled; run OCR before building a Table of Authorities.",
      );
    }
    const pages = facts.pageTextByPage ?? (await extractPageTextByPage(bytes));
    entries = detectAuthorities(pages, reporterTable).map((authority) => ({
      kind: authority.kind,
      citation: authority.canonical,
      pages: authority.hits.map((hit) => hit.pageIndex + 1),
    }));
  }

  if (entries.length === 0) {
    return opError(
      "NO_AUTHORITIES",
      "No authorities were found or provided for the Table of Authorities.",
    );
  }

  const options: PdfTableOfAuthoritiesOptions = {
    entries,
    ...(input.title === undefined ? {} : { title: input.title }),
    ...(input.passimThreshold === undefined ? {} : { passimThreshold: input.passimThreshold }),
  };

  const prepended = input.prepend === true;
  const output = await prepareOutput(input.outputPath);
  const engine = getLocalEngine();
  const opened: PdfDocumentHandle[] = [];
  let produced: PdfDocumentHandle | undefined;

  try {
    let outBytes: Uint8Array;
    if (prepended) {
      const source = await engine.open(bytes);
      opened.push(source);
      produced = await engine.buildTableOfAuthorities(source, options);
      outBytes = await engine.saveToBytes(produced);
    } else {
      const rendered = await drawToaPages(options, "source");
      outBytes = await rendered.doc.save();
    }
    await output.write(outBytes);
    await output.commit();

    return successResult(
      `Built Table of Authorities with ${entries.length} authorit${entries.length === 1 ? "y" : "ies"} into ${input.outputPath}.`,
      { output: output.outputPath, authorityCount: entries.length, prepended },
    );
  } catch (error) {
    await output.abort();
    if (error instanceof PdfEngineError) {
      return opError(error.code, error.message);
    }
    throw error;
  } finally {
    if (produced !== undefined && !opened.includes(produced)) {
      opened.push(produced);
    }
    for (const handle of opened) {
      await engine.close(handle).catch(() => undefined);
    }
  }
}
