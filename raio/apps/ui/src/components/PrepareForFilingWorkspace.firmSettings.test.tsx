// @vitest-environment jsdom
// Togavsu: Prepare for Filing shows firm-changed pack values with their citation.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { applyFirmOverrides, getPack, preflight, resolvePrepPlan, type DocumentFacts } from "@raiopdf/rules";
import { PrepareForFilingWorkspace } from "./PrepareForFilingWorkspace";
import type { DocumentState } from "../hooks/useDocument";

const MB = 1_000_000;
const CITATION = "Firm setting (changed by Jordan Testwell on 2026-12-18)";

describe("PrepareForFilingWorkspace firm settings", () => {
  it("lists firm values on the pack and cites them on the checks that read them", () => {
    const merged = applyFirmOverrides(getPack("missouri-efiling"), [
      { pointer: "/maxFileBytes", value: 10 * MB, changedBy: "Jordan Testwell", changedAt: "2026-12-18" },
    ]);
    expect(merged.ok).toBe(true);
    if (!merged.ok) return;
    const pack = merged.pack;
    const facts: DocumentFacts = { pages: [], fileBytes: 12 * MB, filename: "Sample v Placeholder petition.pdf" };
    const report = preflight(facts, pack);

    const html = renderToStaticMarkup(
      <PrepareForFilingWorkspace
        document={memoryDocument()}
        pack={pack}
        availablePacks={[pack, getPack("florida")]}
        prepPlan={resolvePrepPlan(pack, facts)}
        courtProfiles={[]}
        selectedCourtProfile={null}
        facts={facts}
        report={report}
        loadingReport={false}
        progress={{ phase: "done", message: null }}
        result={{
          parts: [{ fileName: "Sample v Placeholder petition.pdf", byteLength: 12 * MB, pageIndexes: [0], oversized: true }],
          report,
          verifiedAt: "2026-12-18T00:00:00.000Z",
          savedDirectoryPath: "/tmp/claude-pdf-filing",
          skippedSteps: [],
          overrides: [],
        }}
        impact={null}
        pdfAAvailable
        compressAvailable
        onPackChange={() => undefined}
        onCourtProfileSelect={() => undefined}
        onCourtProfileSave={() => undefined}
        onPrepare={() => undefined}
        onDismissImpact={() => undefined}
        onCompressFirst={() => undefined}
      />,
    );

    expect(html).toContain("Firm settings");
    expect(html).toContain("File size cap: 10 MB (court pack: 7 MB)");
    expect(html).toContain(CITATION);
    expect(html).toContain("filing-row__firm-setting");
    expect(html).toContain("Missouri - Missouri eFiling System (firm settings)");
    expect(html).toContain("Florida - Florida Courts E-Filing Portal</option>");
  });

  it("shows no firm settings for a bundled pack", () => {
    const pack = getPack("missouri-efiling");
    const facts: DocumentFacts = { pages: [], fileBytes: 2 * MB, filename: "petition.pdf" };
    const html = renderToStaticMarkup(
      <PrepareForFilingWorkspace
        document={memoryDocument()}
        pack={pack}
        prepPlan={resolvePrepPlan(pack, facts)}
        courtProfiles={[]}
        selectedCourtProfile={null}
        facts={facts}
        report={preflight(facts, pack)}
        loadingReport={false}
        progress={{ phase: "idle", message: null }}
        result={null}
        impact={null}
        pdfAAvailable
        compressAvailable
        onPackChange={() => undefined}
        onCourtProfileSelect={() => undefined}
        onCourtProfileSave={() => undefined}
        onPrepare={() => undefined}
        onDismissImpact={() => undefined}
        onCompressFirst={() => undefined}
      />,
    );

    expect(html).not.toContain("Firm settings");
    expect(html).not.toContain("Firm setting (");
  });
});

function memoryDocument(): DocumentState {
  const bytes = new Uint8Array([37, 80, 68, 70]);

  return {
    bytes,
    source: { kind: "memory", bytes },
    generation: 1,
    engineHandle: null,
    pageCount: 1,
    currentPage: 1,
    zoom: 1,
    dirty: false,
    fitWidth: false,
    fileName: "Sample v Placeholder petition.pdf",
    filePath: null,
    fileSizeBytes: bytes.byteLength,
    hasTextLayer: true,
    textLayerCoverage: null,
    pageSizeInches: null,
    outline: null,
    outlineStatus: null,
    signatureInvalidationNotice: null,
    protectionSource: null,
    protectionFacts: null,
    protectedSourceGrant: null,
    tempBackingGrant: null,
    error: null,
  };
}
