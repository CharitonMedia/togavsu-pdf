import type { PdfCoverPageOptions } from "@raiopdf/engine-api";
import { filePort, type SavedFile } from "./filePort";
import { generateCaptionPdf } from "./captionPreview";

export async function saveCaptionPdf(
  options: PdfCoverPageOptions,
  suggestedName: string,
): Promise<SavedFile | null> {
  const bytes = await generateCaptionPdf(options);
  return filePort.saveFile(bytes, suggestedName, null);
}

// Togavsu: save a caption or cover page rendered from a formbook court template.
export async function saveCourtTemplatePdf(
  bytes: Uint8Array,
  suggestedName: string,
): Promise<SavedFile | null> {
  return filePort.saveFile(bytes, suggestedName, null);
}
