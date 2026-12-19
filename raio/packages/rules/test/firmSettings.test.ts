// Togavsu: tests for firm settings over jurisdiction packs (Togavsu PDF module).
import { describe, expect, it } from "vitest";
import missouriJson from "../data/missouri-efiling.json";
import {
  applyFirmOverrides,
  checkFirmOverrides,
  copyPackAsFirmPack,
  effectivePackFromBundledJson,
  firmSettingsForCheck,
  formatFirmSettingCitation,
  getPack,
  isEffectivePack,
  loadEffectiveBundledPack,
  parseJsonPointer,
  preflight,
  resetFirmValue,
  resolvePrepPlan,
  validateEffectivePack,
  type DocumentFacts,
  type FirmOverride,
  type JurisdictionPack,
  type PackManifest,
} from "../src/index";
import { validateJurisdictionPack } from "../src/packLoader";

const MB = 1_000_000;
const BY = "Jordan Testwell";
const ON = "2026-12-18";
const CITATION = "Firm setting (changed by Jordan Testwell on 2026-12-18)";

function change(pointer: string, value: unknown, changedAt = ON): FirmOverride {
  return { pointer, value, changedBy: BY, changedAt };
}

const facts: DocumentFacts = {
  filename: "Sample v Placeholder petition.pdf",
  fileBytes: 9 * MB,
  searchableText: false,
  pdfaClaimed: false,
  encryptionState: "none",
  activeContentSignals: { possiblyPresent: false, signals: [] },
  embeddedFileCount: 0,
  formFields: { count: 0, anyFilled: false },
  pages: [{ pageIndex: 0, size: { w: 8.5, h: 11, in: true }, orientation: "portrait" }],
};

describe("JSON pointers", () => {
  it("parses RFC 6901 pointers with escapes", () => {
    expect(parseJsonPointer("/ocr/stance")).toEqual(["ocr", "stance"]);
    expect(parseJsonPointer("/a~1b/c~0d")).toEqual(["a/b", "c~d"]);
  });

  it("rejects malformed pointers", () => {
    expect(() => parseJsonPointer("")).toThrow();
    expect(() => parseJsonPointer("ocr/stance")).toThrow(/start with/u);
    expect(() => parseJsonPointer("/ocr~2")).toThrow(/escape/u);
  });
});

describe("applyFirmOverrides", () => {
  const base = getPack("missouri-efiling");

  it("merges a firm value, keeps the bundled value on the mark, and cites the firm setting", () => {
    const result = applyFirmOverrides(base, [change("/maxFileBytes", 10 * MB), change("/recommendedMaxFileBytes", 8 * MB)]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const pack = result.pack;
    expect(pack.maxFileBytes).toBe(10 * MB);
    expect(isEffectivePack(pack)).toBe(true);
    expect(pack.firmSettings).toEqual([
      expect.objectContaining({ pointer: "/maxFileBytes", value: 10 * MB, bundledValue: 7 * MB, citation: CITATION }),
      expect.objectContaining({ pointer: "/recommendedMaxFileBytes", value: 8 * MB, bundledValue: 5 * MB }),
    ]);
    expect(firmSettingsForCheck(pack, "file-size")).toHaveLength(2);

    const fileSize = pack.constraints.find((constraint) => constraint.id === "file-size");
    expect(fileSize?.authority).toBe(`${base.constraints.find((c) => c.id === "file-size")!.authority}; ${CITATION}`);

    // The bundled pack is untouched.
    expect(base.maxFileBytes).toBe(7 * MB);
    expect(isEffectivePack(base)).toBe(false);
  });

  it("is accepted unchanged by preflight and resolvePrepPlan, which cite the firm setting", () => {
    const result = applyFirmOverrides(base, [change("/maxFileBytes", 10 * MB), change("/ocr/stance", "required")]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    const checks = preflight(facts, result.pack).checks;
    const fileSize = checks.find((check) => check.checkId === "file-size");
    expect(fileSize?.status).toBe("warn");
    expect(fileSize?.authority).toContain("Missouri eFiling Document and Attachment Help");
    expect(fileSize?.authority).toContain(CITATION);

    const searchable = checks.find((check) => check.checkId === "searchable-text");
    expect(searchable?.authority).toContain("Mo. Sup. Ct. R. 84.03(c)");
    expect(searchable?.authority).toContain(CITATION);

    const plan = resolvePrepPlan(result.pack, facts);
    expect(plan.find((step) => step.id === "make-searchable")?.authority).toContain(CITATION);
    expect(plan.find((step) => step.id === "make-searchable")?.stance).toBe("required");
    expect(plan.find((step) => step.id === "split-by-size")?.authority).toContain(CITATION);
    expect(plan.find((step) => step.id === "remove-encryption")?.authority).not.toContain("Firm setting");
  });

  it("cites a policy with no authority of its own through the constraint's authority", () => {
    const pack = getPack("federal-cmecf");
    const noAuthority = validateJurisdictionPack(
      { ...JSON.parse(JSON.stringify(pack)), flattenForms: { stance: "preferred", prepDefault: "on" } },
      "test pack",
    );
    const result = applyFirmOverrides(noAuthority, [change("/flattenForms/prepDefault", "off")]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.pack.flattenForms.authority).toBe(`PACER CM/ECF troubleshooting FAQ; ${CITATION}`);
    expect(resolvePrepPlan(result.pack, facts).find((step) => step.id === "flatten-forms")?.defaultChecked).toBe(false);
  });

  it("changes a constraint by id or by index and cites that constraint", () => {
    const byId = applyFirmOverrides(base, [change("/constraints/redaction/label", "Redact confidential information")]);
    expect(byId.ok).toBe(true);
    if (!byId.ok) return;
    const redaction = byId.pack.constraints.find((constraint) => constraint.id === "redaction");
    expect(redaction?.label).toBe("Redact confidential information");
    expect(redaction?.authority).toContain(CITATION);
    expect(byId.pack.firmSettings[0]?.checkIds).toEqual(["redaction"]);

    const index = base.constraints.findIndex((constraint) => constraint.id === "file-size");
    const byIndex = applyFirmOverrides(base, [change(`/constraints/${index}/authority`, "Testcounty Local Rule 1")]);
    expect(byIndex.ok).toBe(true);
    if (!byIndex.ok) return;
    expect(byIndex.pack.constraints[index]?.authority).toBe(`Testcounty Local Rule 1; ${CITATION}`);
  });

  it("adds a firm constraint with a check through the '-' pointer", () => {
    const result = applyFirmOverrides(base, [change("/constraints/-", {
      id: "testcounty-cover-sheet",
      label: "Testcounty cover sheet",
      kind: "rule",
      authority: "Testcounty Local Rule 9",
      lastVerified: "2026-12-18",
      applicability: { scope: "varies" },
    })]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack.constraints.at(-1)?.id).toBe("testcounty-cover-sheet");
    expect(result.pack.firmSettings[0]?.pointer).toBe("/constraints/testcounty-cover-sheet");
    expect(result.pack.firmSettings[0]?.checkIds).toEqual(["testcounty-cover-sheet"]);
    expect(result.pack.firmSettings[0]).not.toHaveProperty("bundledValue");
  });

  function firmConstraint(id: string, authority: string) {
    return {
      id,
      label: `Firm rule ${id}`,
      kind: "rule",
      authority,
      lastVerified: "2026-12-18",
      applicability: { scope: "varies" },
    };
  }

  it("marks, cites and resets each added constraint on its own", () => {
    const overrides = [
      change("/constraints/-", firmConstraint("testcounty-cover-sheet", "Testcounty Local Rule 9"), "2026-12-01"),
      change("/constraints/-", firmConstraint("testcounty-exhibit-tabs", "Testcounty Local Rule 10")),
    ];
    const result = applyFirmOverrides(base, overrides);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.pack.firmSettings.map((mark) => [mark.pointer, mark.checkIds])).toEqual([
      ["/constraints/testcounty-cover-sheet", ["testcounty-cover-sheet"]],
      ["/constraints/testcounty-exhibit-tabs", ["testcounty-exhibit-tabs"]],
    ]);
    const authorityOf = (id: string) => result.pack.constraints.find((constraint) => constraint.id === id)?.authority;
    expect(authorityOf("testcounty-cover-sheet")).toBe("Testcounty Local Rule 9; Firm setting (changed by Jordan Testwell on 2026-12-01)");
    expect(authorityOf("testcounty-exhibit-tabs")).toBe(`Testcounty Local Rule 10; ${CITATION}`);

    const reset = resetFirmValue(base, overrides, "/constraints/testcounty-cover-sheet");
    expect(reset.ok).toBe(true);
    if (!reset.ok) return;
    expect(reset.removed).toBe(true);
    expect(reset.overrides).toEqual([overrides[1]]);
    expect(reset.pack.constraints.some((constraint) => constraint.id === "testcounty-cover-sheet")).toBe(false);
    expect(reset.pack.constraints.some((constraint) => constraint.id === "testcounty-exhibit-tabs")).toBe(true);
  });

  it("refuses to add a constraint whose id the pack already has", () => {
    const twice = [
      change("/constraints/-", firmConstraint("testcounty-cover-sheet", "Testcounty Local Rule 9")),
      change("/constraints/-", firmConstraint("testcounty-cover-sheet", "Testcounty Local Rule 10")),
    ];
    expect(checkFirmOverrides(base, twice)).toEqual([
      expect.objectContaining({ index: 1, reason: expect.stringMatching(/already in this pack/u) }),
    ]);
    expect(checkFirmOverrides(base, [change("/constraints/-", firmConstraint("file-size", "Testcounty Local Rule 9"))])).toEqual([
      expect.objectContaining({ index: 0, reason: expect.stringMatching(/already in this pack/u) }),
    ]);
  });

  it("names a policy-backed check by the label the firm set on its constraint", () => {
    const moed = getPack("federal-moed-cmecf");
    const labels = {
      "active-content": "Scripts and actions",
      encryption: "Passwords",
      "embedded-files": "Attachments inside the PDF",
      "metadata-scrub": "Hidden metadata",
      "flatten-forms": "Form fields",
    } as const;
    const result = applyFirmOverrides(moed, Object.entries(labels).map(([id, label]) => change(`/constraints/${id}/label`, label)));
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    const firm = preflight(facts, result.pack);
    const bundled = preflight(facts, moed);
    for (const [id, label] of Object.entries(labels)) {
      expect(firm.checks.find((check) => check.checkId === id)?.label).toBe(label);
      // Failure path: with no firm label the check keeps its own wording.
      expect(bundled.checks.find((check) => check.checkId === id)?.label).not.toBe(label);
    }
    expect(bundled.checks.find((check) => check.checkId === "active-content")?.label).toBe("Active content");
  });

  it("uses a firm authority on a policy-backed constraint in preflight and Prepare for Filing", () => {
    const moed = getPack("federal-moed-cmecf");
    const index = moed.constraints.findIndex((constraint) => constraint.id === "encryption");
    const result = applyFirmOverrides(moed, [
      change("/constraints/active-content/authority", "Testcounty Local Rule 7"),
      change(`/constraints/${index}/authority`, "Testcounty Local Rule 8"),
    ]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;

    expect(result.pack.activeContent.authority).toBe(`Testcounty Local Rule 7; ${CITATION}`);
    expect(result.pack.encryption.authority).toBe(`Testcounty Local Rule 8; ${CITATION}`);
    expect(result.pack.firmSettings[0]?.checkIds).toEqual(["active-content", "sanitize-content"]);
    expect(result.pack.firmSettings[1]?.checkIds).toEqual(["encryption", "remove-encryption"]);

    const checks = preflight(facts, result.pack).checks;
    expect(checks.find((check) => check.checkId === "active-content")?.authority).toBe(`Testcounty Local Rule 7; ${CITATION}`);
    expect(checks.find((check) => check.checkId === "encryption")?.authority).toBe(`Testcounty Local Rule 8; ${CITATION}`);

    const plan = resolvePrepPlan(result.pack, facts);
    const sanitize = plan.find((step) => step.id === "sanitize-content")?.authority;
    expect(sanitize).toContain("Testcounty Local Rule 7");
    expect(sanitize).toContain(CITATION);
    expect(plan.find((step) => step.id === "remove-encryption")?.authority).toBe(`Testcounty Local Rule 8; ${CITATION}`);
  });

  it("gives a policy-backed constraint the firm authority set on its policy", () => {
    const moed = getPack("federal-moed-cmecf");
    const result = applyFirmOverrides(moed, [change("/encryption/authority", "Testcounty Local Rule 8")]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack.constraints.find((constraint) => constraint.id === "encryption")?.authority)
      .toBe(`Testcounty Local Rule 8; ${CITATION}`);
    expect(preflight(facts, result.pack).checks.find((check) => check.checkId === "encryption")?.authority)
      .toBe(`Testcounty Local Rule 8; ${CITATION}`);
  });

  it("leaves the policy's authority alone for other constraint changes, and keeps both when both are set", () => {
    const moed = getPack("federal-moed-cmecf");
    const label = applyFirmOverrides(moed, [change("/constraints/active-content/label", "No scripts")]);
    expect(label.ok).toBe(true);
    if (!label.ok) return;
    expect(label.pack.activeContent.authority).toBe(moed.activeContent.authority);
    expect(preflight(facts, label.pack).checks.find((check) => check.checkId === "active-content")?.authority)
      .toBe(moed.activeContent.authority);

    const both = applyFirmOverrides(moed, [
      change("/constraints/active-content/authority", "Testcounty Local Rule 7"),
      change("/activeContent/authority", "Testcounty Local Rule 70"),
    ]);
    expect(both.ok).toBe(true);
    if (!both.ok) return;
    expect(both.pack.activeContent.authority).toBe(`Testcounty Local Rule 70; ${CITATION}`);
    expect(both.pack.constraints.find((constraint) => constraint.id === "active-content")?.authority)
      .toBe(`Testcounty Local Rule 7; ${CITATION}`);
  });

  it("marks only the last value when one pointer is set twice", () => {
    const result = applyFirmOverrides(base, [
      change("/maxFileBytes", 6 * MB, "2026-12-01"),
      change("/maxFileBytes", 6.5 * MB, "2026-12-18T09:30:00-06:00"),
    ]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack.maxFileBytes).toBe(6.5 * MB);
    expect(result.pack.firmSettings).toHaveLength(1);
    expect(result.pack.firmSettings[0]?.citation).toBe(CITATION);
  });

  it("drops the marks of earlier values inside an object a later value replaces", () => {
    const result = applyFirmOverrides(base, [
      change("/ocr/stance", "required", "2026-12-01"),
      change("/maxFileBytes", 6 * MB, "2026-12-01"),
      change("/ocr", { ...base.ocr, stance: "accepted" }),
    ]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack.ocr.stance).toBe("accepted");
    expect(result.pack.firmSettings.map((mark) => mark.pointer)).toEqual(["/maxFileBytes", "/ocr"]);

    // Failure path: a later value inside an earlier one refines it, and both stay marked.
    const refined = applyFirmOverrides(base, [
      change("/ocr", { ...base.ocr, stance: "accepted" }, "2026-12-01"),
      change("/ocr/stance", "required"),
    ]);
    expect(refined.ok).toBe(true);
    if (!refined.ok) return;
    expect(refined.pack.ocr.stance).toBe("required");
    expect(refined.pack.firmSettings.map((mark) => mark.pointer)).toEqual(["/ocr", "/ocr/stance"]);
  });

  it.each([
    ["an empty pointer", change("", 1), /whole pack/u],
    ["a pointer without a leading slash", change("maxFileBytes", 1), /start with/u],
    ["a bad escape", change("/max~2", 1), /escape/u],
    ["the pack id", change("/id", "other"), /can't be changed/u],
    ["the schema version", change("/schemaVersion", 3), /can't be changed/u],
    ["a field no pack has", change("/notAField", 1), /not a field/u],
    ["a missing parent", change("/nothing/here", 1), /does not exist/u],
    ["an index past the end", change("/constraints/99/label", "x"), /past the end/u],
    ["an unknown constraint id", change("/constraints/no-such-rule/label", "x"), /not an index or constraint id/u],
    ["a prototype key", change("/__proto__", {}), /not a pack field/u],
  ])("refuses %s and applies nothing", (_name, override, reason) => {
    const result = applyFirmOverrides(base, [change("/maxFileBytes", 6 * MB), override]);
    expect(result.ok).toBe(false);
    if (result.ok) return;
    expect(result.errors.some((error) => reason.test(error.reason))).toBe(true);
    expect(getPack("missouri-efiling").maxFileBytes).toBe(7 * MB);
  });

  it.each([
    ["a negative file cap", [change("/maxFileBytes", -5)]],
    ["a fractional file cap", [change("/maxFileBytes", 1.5)]],
    ["a removed cap via null", [change("/maxFileBytes", null)]],
    ["a recommended size over the cap", [change("/recommendedMaxFileBytes", 8 * MB)]],
    ["an unknown stance", [change("/ocr/stance", "mandatory")]],
    ["an unknown prep default", [change("/encryption/prepDefault", "yes")]],
    ["a bad orientation", [change("/orientation", "sideways")]],
    ["an empty authority", [change("/constraints/file-size/authority", "  ")]],
    ["a bad date", [change("/constraints/file-size/lastVerified", "Dec 18")]],
    ["an empty constraint list", [change("/constraints", [])]],
    ["an invalid filename pattern", [change("/filenameCharset", "[")]],
    ["a non-JSON value", [change("/maxFileBytes", Number.NaN)]],
    ["no person", [{ pointer: "/maxFileBytes", value: 6 * MB, changedBy: " ", changedAt: ON }]],
    ["no date", [{ pointer: "/maxFileBytes", value: 6 * MB, changedBy: BY, changedAt: "yesterday" }]],
  ])("refuses %s that fails validation", (_name, overrides) => {
    const result = applyFirmOverrides(base, overrides as FirmOverride[]);
    expect(result.ok).toBe(false);
    if (result.ok) return;
    expect(result.errors.length).toBeGreaterThan(0);
    expect(checkFirmOverrides(base, overrides as FirmOverride[])).toEqual(result.errors);
  });

  it("refuses the merge if any one override is bad, naming its index", () => {
    const errors = checkFirmOverrides(base, [change("/maxFileBytes", 6 * MB), change("/nothing/here", 1)]);
    expect(errors).toEqual([expect.objectContaining({ index: 1, pointer: "/nothing/here" })]);
  });

  it("accepts an empty override list and returns a pack with no marks", () => {
    const result = applyFirmOverrides(base, []);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack.firmSettings).toEqual([]);
    const { firmSettings: _marks, ...plain } = result.pack;
    expect(plain).toEqual(base);
  });

  it("does not stack citations when an effective pack is used as the base", () => {
    const first = applyFirmOverrides(base, [change("/maxFileBytes", 6 * MB)]);
    expect(first.ok).toBe(true);
    if (!first.ok) return;
    const again = applyFirmOverrides(first.pack, [change("/maxFileBytes", 6 * MB)]);
    expect(again.ok).toBe(true);
    if (!again.ok) return;
    const authority = again.pack.constraints.find((constraint) => constraint.id === "file-size")!.authority;
    expect(authority.split(CITATION)).toHaveLength(2);
  });
});

describe("resetFirmValue", () => {
  const base = getPack("missouri-efiling");

  it("restores the bundled value for one pointer and keeps the others", () => {
    const overrides = [change("/maxFileBytes", 6 * MB), change("/ocr/stance", "required")];
    const result = resetFirmValue(base, overrides, "/maxFileBytes");
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.removed).toBe(true);
    expect(result.pack.maxFileBytes).toBe(7 * MB);
    expect(result.pack.ocr.stance).toBe("required");
    expect(result.overrides).toEqual([overrides[1]]);
    expect(result.pack.constraints.find((c) => c.id === "file-size")?.authority).not.toContain("Firm setting");
  });

  it("resets a constraint's value whether it was set by index or by id", () => {
    const bundled = base.constraints.find((constraint) => constraint.id === "page-size-orientation")!.authority;
    const overrides = [
      change("/constraints/0/authority", "Testcounty Rule 1", "2026-12-01"),
      change("/constraints/page-size-orientation/authority", "Testcounty Rule 2"),
      change("/constraints/file-size/authority", "Testcounty Rule 3"),
    ];
    const merged = applyFirmOverrides(base, overrides);
    expect(merged.ok).toBe(true);
    if (!merged.ok) return;
    // One field, one mark: the later value's.
    expect(merged.pack.firmSettings.map((mark) => mark.pointer)).toEqual([
      "/constraints/page-size-orientation/authority",
      "/constraints/file-size/authority",
    ]);

    for (const pointer of ["/constraints/page-size-orientation/authority", "/constraints/0/authority"]) {
      const result = resetFirmValue(base, overrides, pointer);
      expect(result.ok).toBe(true);
      if (!result.ok) return;
      expect(result.removed).toBe(true);
      expect(result.overrides).toEqual([overrides[2]]);
      expect(result.pack.constraints.find((constraint) => constraint.id === "page-size-orientation")!.authority).toBe(bundled);
      // Failure path: the other constraint's firm value stays.
      expect(result.pack.constraints.find((constraint) => constraint.id === "file-size")!.authority).toContain("Testcounty Rule 3");
    }
  });

  it("resets a field an earlier override of its whole object also set", () => {
    const overrides = [
      change("/ocr", { ...base.ocr, stance: "required", note: "Testcounty wants searchable text." }, "2026-12-01"),
      change("/ocr/stance", "accepted"),
    ];
    const result = resetFirmValue(base, overrides, "/ocr/stance");
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.removed).toBe(true);
    expect(result.pack.ocr.stance).toBe(base.ocr.stance);
    // Failure path: the object's other firm values stay.
    expect(result.pack.ocr.note).toBe("Testcounty wants searchable text.");
    expect(result.overrides).toEqual([{ ...overrides[0], value: { ...base.ocr, stance: base.ocr.stance, note: "Testcounty wants searchable text." } }]);

    // A parent override alone: resetting the field still restores it.
    const alone = resetFirmValue(base, [overrides[0]!], "/ocr/stance");
    expect(alone.ok).toBe(true);
    if (!alone.ok) return;
    expect(alone.removed).toBe(true);
    expect(alone.pack.ocr.stance).toBe(base.ocr.stance);
  });

  it("resets an object together with the firm values set inside it", () => {
    const overrides = [
      change("/ocr", { ...base.ocr, stance: "required" }, "2026-12-01"),
      change("/ocr/stance", "accepted"),
      change("/constraints/0/authority", "Testcounty Rule 1"),
      change("/maxFileBytes", 6 * MB),
    ];
    const ocr = resetFirmValue(base, overrides, "/ocr");
    expect(ocr.ok).toBe(true);
    if (!ocr.ok) return;
    expect(ocr.pack.ocr).toEqual(base.ocr);
    expect(ocr.overrides).toEqual([overrides[2], overrides[3]]);

    // A constraint named by its id takes the values set by its index with it.
    const constraint = resetFirmValue(base, overrides, "/constraints/page-size-orientation");
    expect(constraint.ok).toBe(true);
    if (!constraint.ok) return;
    expect(constraint.pack.constraints[0]!.authority).toBe(base.constraints[0]!.authority);
    // Failure path: values outside the reset object stay.
    expect(constraint.overrides).toEqual([overrides[0], overrides[1], overrides[3]]);
    expect(constraint.pack.maxFileBytes).toBe(6 * MB);
  });

  it("reports nothing removed for a pointer with no firm value", () => {
    const result = resetFirmValue(base, [], "/maxFileBytes");
    expect(result.ok && result.removed).toBe(false);
  });

  it("refuses a reset that would leave the pack invalid", () => {
    const overrides = [change("/maxFileBytes", 12 * MB), change("/recommendedMaxFileBytes", 10 * MB)];
    const result = resetFirmValue(base, overrides, "/maxFileBytes");
    expect(result.ok).toBe(false);
  });

  it("refuses a malformed pointer", () => {
    expect(resetFirmValue(base, [], "maxFileBytes").ok).toBe(false);
  });
});

describe("copyPackAsFirmPack", () => {
  const base = getPack("missouri-efiling");

  it("copies a pack with its firm values into a new firm pack with a new id and name", () => {
    const result = copyPackAsFirmPack(base, [change("/maxFileBytes", 6 * MB)], {
      id: "testcounty-circuit",
      name: "Testcounty Circuit Court",
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.pack).toMatchObject({ id: "testcounty-circuit", name: "Testcounty Circuit Court", maxFileBytes: 6 * MB });
    expect(isEffectivePack(result.pack)).toBe(false);
    expect(JSON.stringify(result.pack)).not.toContain("Firm setting");

    // A firm pack takes firm values of its own.
    const tuned = applyFirmOverrides(result.pack, [change("/maxFileBytes", 5.5 * MB)]);
    expect(tuned.ok && tuned.pack.maxFileBytes).toBe(5.5 * MB);
  });

  it("copies an effective pack without the firm-setting citations it carried", () => {
    const effective = applyFirmOverrides(base, [change("/maxFileBytes", 6 * MB), change("/ocr/stance", "required")]);
    expect(effective.ok).toBe(true);
    if (!effective.ok) return;
    expect(JSON.stringify(effective.pack)).toContain("Firm setting");

    const copy = copyPackAsFirmPack(effective.pack, [], { id: "testcounty-circuit", name: "Testcounty Circuit Court" });
    expect(copy.ok).toBe(true);
    if (!copy.ok) return;
    // The values come along; the citations and marks don't.
    expect(copy.pack).toMatchObject({ maxFileBytes: 6 * MB, ocr: { stance: "required" } });
    expect(JSON.stringify(copy.pack)).not.toContain("Firm setting");
    const authority = (pack: JurisdictionPack, id: string) => pack.constraints.find((constraint) => constraint.id === id)!.authority;
    expect(authority(copy.pack, "file-size")).toBe(authority(base, "file-size"));
    expect(copy.pack.ocr.authority).toBe(base.ocr.authority);
    // Failure path: preflight on the copy cites no firm setting.
    expect(JSON.stringify(preflight(facts, copy.pack))).not.toContain("Firm setting");
  });

  it.each([
    ["a bundled id", { id: "florida", name: "Copy" }, /already exists/u],
    ["the unknown id", { id: "unknown", name: "Copy" }, /already exists/u],
    ["a taken firm id", { id: "firm-one", name: "Copy", takenIds: ["firm-one"] }, /already exists/u],
    ["an id with capitals", { id: "Testcounty", name: "Copy" }, /lowercase/u],
    ["an id with a slash", { id: "test/county", name: "Copy" }, /lowercase/u],
    ["an empty name", { id: "testcounty-circuit", name: "  " }, /needs a name/u],
  ])("refuses %s", (_name, target, reason) => {
    const result = copyPackAsFirmPack(base, [], target);
    expect(result.ok).toBe(false);
    if (result.ok) return;
    expect(result.errors.some((error) => reason.test(error.reason))).toBe(true);
  });

  it("refuses when the firm values do not validate", () => {
    expect(copyPackAsFirmPack(base, [change("/maxFileBytes", -1)], { id: "testcounty-circuit", name: "Copy" }).ok).toBe(false);
  });
});

describe("integrity before merge", () => {
  it("loads a bundled pack through the registry and merges firm values", () => {
    const result = loadEffectiveBundledPack("missouri-efiling", [change("/maxFileBytes", 6 * MB)]);
    expect(result.ok && result.pack.maxFileBytes).toBe(6 * MB);
    expect(loadEffectiveBundledPack("no-such-pack", []).ok).toBe(false);
  });

  it("refuses bundled JSON that does not match the manifest", () => {
    expect(effectivePackFromBundledJson(missouriJson, []).ok).toBe(true);

    const tampered = { ...missouriJson, maxFileBytes: 99 * MB };
    const result = effectivePackFromBundledJson(tampered, [change("/maxFileBytes", 6 * MB)]);
    expect(result.ok).toBe(false);
    if (result.ok) return;
    expect(result.errors[0]?.reason).toMatch(/integrity/u);

    const empty: PackManifest = { version: 1, packs: {} };
    expect(effectivePackFromBundledJson(missouriJson, [], empty).ok).toBe(false);
  });
});

describe("validateEffectivePack", () => {
  it("round-trips an effective pack through JSON", () => {
    const result = applyFirmOverrides(getPack("missouri-efiling"), [change("/maxFileBytes", 6 * MB)]);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    const parsed = validateEffectivePack(JSON.parse(JSON.stringify(result.pack)), "server pack");
    expect(parsed).toEqual(result.pack);
  });

  it("accepts a plain pack and refuses bad marks", () => {
    expect(validateEffectivePack(JSON.parse(JSON.stringify(getPack("florida"))), "plain").firmSettings).toEqual([]);
    const pack = JSON.parse(JSON.stringify(getPack("florida")));
    expect(() => validateEffectivePack({ ...pack, firmSettings: {} }, "bad")).toThrow(/must be an array/u);
    expect(() => validateEffectivePack({ ...pack, firmSettings: [{ pointer: "x" }] }, "bad")).toThrow();
  });
});

describe("formatFirmSettingCitation", () => {
  it("uses the date as written", () => {
    expect(formatFirmSettingCitation({ changedBy: "Jordan Testwell", changedAt: "2026-12-18T23:59:00-06:00" }))
      .toBe("Firm setting (changed by Jordan Testwell on 2026-12-18)");
  });
});
