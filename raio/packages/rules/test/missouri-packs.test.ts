// Togavsu: tests for the Missouri and federal Missouri packs added for the Togavsu PDF module.
import { describe, expect, it } from "vitest";
import manifestJson from "../data/packs.manifest.json";
import {
  DEFAULT_PACK_ID,
  getDefaultPackId,
  getPack,
  packJsonSha256,
  preflight,
  resolvePrepPlan,
  setDefaultPackId,
  shouldConvertToPdfA,
  verifyBundledPackIntegrity,
  type DocumentFacts,
  type JurisdictionPack,
  type PackManifest,
} from "../src/index";
import { bundledPackSource, loadPackFromSource } from "../src/packLoader.node";

const NEW_PACK_IDS = [
  "missouri-efiling",
  "federal-moed-cmecf",
  "federal-mowd-cmecf",
  "eighth-circuit-cmecf",
] as const;

const VERIFIED = "2026-12-18";
const MB = 1_000_000;

const letterPage = { pageIndex: 0, size: { w: 8.5, h: 11, in: true as const }, orientation: "portrait" as const };

function facts(overrides: Partial<DocumentFacts> = {}): DocumentFacts {
  return {
    filename: "Sample v Placeholder motion.pdf",
    fileBytes: 2 * MB,
    searchableText: true,
    pdfaClaimed: false,
    encryptionState: "none",
    activeContentSignals: { possiblyPresent: false, signals: [] },
    embeddedFileCount: 0,
    formFields: { count: 0, anyFilled: false },
    pages: [letterPage],
    ...overrides,
  };
}

function policies(pack: JurisdictionPack) {
  return {
    pdfa: pack.pdfa,
    activeContent: pack.activeContent,
    encryption: pack.encryption,
    embeddedFiles: pack.embeddedFiles,
    metadataScrub: pack.metadataScrub,
    ocr: pack.ocr,
    flattenForms: pack.flattenForms,
  };
}

describe("Missouri and federal Missouri packs", () => {
  it("match the integrity manifest and load from the bundled JSON", () => {
    const manifest = manifestJson as PackManifest;

    for (const packId of NEW_PACK_IDS) {
      const pack = getPack(packId);
      expect(manifest.packs[packId]?.file).toBe(`${packId}.json`);
      expect(manifest.packs[packId]?.sha256).toBe(packJsonSha256(pack));
      expect(verifyBundledPackIntegrity(manifest, packId, pack)).toBeNull();
      expect(loadPackFromSource(packId, bundledPackSource)).toEqual(pack);
    }
  });

  it("cite an authority and the date it was read for every constraint and policy", () => {
    for (const packId of NEW_PACK_IDS) {
      const pack = getPack(packId);

      for (const constraint of pack.constraints) {
        expect(constraint.authority.trim(), `${packId}.${constraint.id}`).not.toBe("");
        expect(constraint.lastVerified, `${packId}.${constraint.id}`).toBe(VERIFIED);
      }

      for (const [key, policy] of Object.entries(policies(pack))) {
        expect(policy.authority?.trim(), `${packId}.${key}`).toBeTruthy();
        expect(policy.lastVerified, `${packId}.${key}`).toBe(VERIFIED);
        if (policy.stance === "unknown") {
          expect(policy.note, `${packId}.${key} unknown needs a note`).toBeTruthy();
        }
      }
    }
  });

  it("keep em dashes out of user-facing pack text", () => {
    for (const packId of NEW_PACK_IDS) {
      expect(JSON.stringify(getPack(packId)), packId).not.toMatch(/\u2014/u);
    }
  });

  it("model the Missouri eFiling System limits", () => {
    const pack = getPack("missouri-efiling");

    expect(pack).toMatchObject({
      portal: "Missouri eFiling System",
      maxFileBytes: 7 * MB,
      recommendedMaxFileBytes: 5 * MB,
      maxEnvelopeBytes: 20 * MB,
      pageSize: { w: 8.5, h: 11, in: true },
      encryption: { stance: "prohibited", prepDefault: "on" },
      ocr: { stance: "preferred", prepDefault: "on" },
      pdfa: { stance: "unknown", prepDefault: "off" },
    });
    expect(shouldConvertToPdfA(pack)).toBe(false);
    expect(pack.constraints.map((constraint) => constraint.id)).toEqual(
      expect.arrayContaining(["redaction", "signature", "hyperlinks", "appendix-separate", "document-title"]),
    );
  });

  it("warns and plans a split for a Missouri document over the 7 MB cap", () => {
    const pack = getPack("missouri-efiling");
    const report = preflight(facts({ fileBytes: 9 * MB }), pack, {
      files: [{ filename: "a.pdf", fileBytes: 9 * MB }, { filename: "b.pdf", fileBytes: 12 * MB }],
    });

    expect(report.checks.find((check) => check.checkId === "file-size")).toMatchObject({
      status: "warn",
      authority: expect.stringContaining("Missouri eFiling Document and Attachment Help"),
    });
    expect(report.selectionChecks?.find((check) => check.checkId === "envelope-size")).toMatchObject({ status: "warn" });

    const split = resolvePrepPlan(pack, facts({ fileBytes: 9 * MB })).find((step) => step.id === "split-by-size");
    expect(split).toMatchObject({ defaultChecked: true });
  });

  it("flags password protection and reports unconfirmed Missouri rules as unknown", () => {
    const report = preflight(facts({ encryptionState: "encrypted" }), getPack("missouri-efiling"));
    const status = Object.fromEntries(report.checks.map((check) => [check.checkId, check.status]));

    expect(status.encryption).toBe("warn");
    expect(status.pdfa).toBe("unknown");
    expect(status["active-content"]).toBe("unknown");
    expect(status["embedded-files"]).toBe("unknown");
    expect(status["flatten-forms"]).toBe("unknown");
    expect(status["searchable-text"]).toBe("pass");
  });

  it("checks the E.D. Mo. 2 x 2 inch upper-right corner with its own size in the detail", () => {
    const pack = getPack("federal-moed-cmecf");
    const occupied = facts({
      pages: [{ ...letterPage, occupiedRegions: [{ x: 7, y: 9.5, w: 1, h: 1 }] }],
    });
    const check = preflight(occupied, pack).checks.find((entry) => entry.checkId === "clerk-stamp-space");

    expect(check).toMatchObject({ status: "warn", authority: "E.D. Mo. L.R. 2.01(A)(2)" });
    expect(check?.detail).toContain("top-right 2x2-inch");

    const clear = preflight(facts({ pages: [{ ...letterPage, occupiedRegions: [{ x: 1, y: 1, w: 6, h: 7 }] }] }), pack)
      .checks.find((entry) => entry.checkId === "clerk-stamp-space");
    expect(clear?.status).toBe("pass");
  });

  it("keeps Florida's clerk stamp wording unchanged", () => {
    const check = preflight(
      facts({ pages: [{ ...letterPage, occupiedRegions: [{ x: 6, y: 9, w: 1, h: 1 }] }] }),
      getPack("florida"),
    ).checks.find((entry) => entry.checkId === "clerk-stamp-space");

    expect(check?.detail).toBe(
      "Content on the first page reaches into the top-right 3x3-inch area the clerk reserves for its stamp. Clear that corner before filing.",
    );
  });

  it("applies the E.D. Mo. 35 MB cap and requires metadata removal", () => {
    const pack = getPack("federal-moed-cmecf");

    expect(pack).toMatchObject({
      maxFileBytes: 35 * MB,
      maxEnvelopeBytes: 350 * MB,
      metadataScrub: { stance: "required", prepDefault: "on" },
      activeContent: { stance: "prohibited" },
      encryption: { stance: "prohibited" },
      embeddedFiles: { stance: "prohibited" },
      pdfa: { stance: "accepted", prepDefault: "off" },
    });
    expect(preflight(facts({ fileBytes: 40 * MB }), pack).checks.find((check) => check.checkId === "file-size")?.status)
      .toBe("warn");
  });

  it("asks for a court profile where the federal cap is court-configured", () => {
    for (const packId of ["federal-mowd-cmecf", "eighth-circuit-cmecf"] as const) {
      const pack = getPack(packId);

      expect(pack.maxFileBytes, packId).toBeUndefined();
      expect(pack.userConfigurable?.maxFileBytes, packId).toBe(true);
      expect(preflight(facts(), pack).checks.find((check) => check.checkId === "file-size")?.status, packId)
        .toBe("unknown");
    }
  });

  it("requires searchable text and a virus-scan statement in the Eighth Circuit", () => {
    const pack = getPack("eighth-circuit-cmecf");

    expect(pack.ocr).toMatchObject({ stance: "required", prepDefault: "on" });
    expect(preflight(facts({ searchableText: false }), pack).checks.find((check) => check.checkId === "searchable-text")?.status)
      .toBe("warn");

    const brief = facts({
      filename: "Appellant brief.pdf",
      pageTextByPage: [{ pageIndex: 0, text: "APPELLANT'S BRIEF\nSample v. Placeholder" }],
    });
    expect(preflight(brief, pack).checks.find((check) => check.checkId === "virus-scan-statement")?.status).toBe("warn");

    const withStatement = facts({
      filename: "Appellant brief.pdf",
      pageTextByPage: [{ pageIndex: 0, text: "APPELLANT'S BRIEF\nThe brief and addendum have been scanned for viruses and are virus-free." }],
    });
    expect(preflight(withStatement, pack).checks.find((check) => check.checkId === "virus-scan-statement")?.status).toBe("pass");
  });

  it("lets a host set the default pack while the desktop default stays Florida", () => {
    expect(DEFAULT_PACK_ID).toBe("florida");
    expect(getDefaultPackId()).toBe("florida");

    try {
      setDefaultPackId("missouri-efiling");
      expect(getDefaultPackId()).toBe("missouri-efiling");
      expect(getPack().id).toBe("missouri-efiling");
      expect(() => setDefaultPackId("no-such-pack")).toThrow(/Unknown jurisdiction pack/u);
      expect(getDefaultPackId()).toBe("missouri-efiling");
    } finally {
      setDefaultPackId(DEFAULT_PACK_ID);
    }

    expect(getPack().id).toBe("florida");
  });
});
