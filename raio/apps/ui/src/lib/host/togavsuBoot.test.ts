// @vitest-environment jsdom
// Togavsu: new file. Startup court data for the module build: the firm's
// effective packs and default pack load from the module API, and Case
// Caption's court templates go through it, with the context header.
import { afterEach, describe, expect, it, vi } from "vitest";
import { firmSettingsOf, getPack, listPacks } from "@raiopdf/rules";
import { defaultCourtPack, getCourtPacksSnapshot, resetCourtPacks } from "../courtPacks";
import {
  hostOffersCourtTemplates,
  listCourtTemplates,
  renderCourtTemplate,
  setCourtTemplateTransport,
} from "../courtTemplates";
import { createFakeFetch, errorResponse, jsonResponse, type Route } from "./fakeModuleApi";
import { effectivePackFromResponse, firmOverrideFrom, installModuleCourtData } from "./togavsuBoot";
import type { ModuleConfig } from "./togavsuConfig";
import { CONTEXT_HEADER, createTogavsuApi } from "./togavsuApi";

const TOKEN = "ctx-boot-token";
const MO_SUPREME = "eighth-circuit/missouri/state/supreme-court";

/** `GET /packs/{id}` for the bundled Missouri pack: the pack as shipped and one firm value. */
function missouriAnswer(): unknown {
  return {
    id: "missouri-efiling",
    source: "bundled",
    pack: JSON.parse(JSON.stringify(getPack("missouri-efiling"))) as unknown,
    firm_values: [
      { pointer: "/maxFileBytes", value: 6_000_000, changed_by: "user-jordan", changed_by_name: "Jordan Testwell", changed_at: "2026-12-18" },
    ],
  };
}

function firmPack(): unknown {
  return { ...(JSON.parse(JSON.stringify(getPack("missouri-efiling"))) as object), id: "testcounty-circuit", name: "Testcounty Circuit" };
}

function firmAnswer(pack: unknown = firmPack()): unknown {
  return { id: "testcounty-circuit", source: "firm", pack, firm_values: [] };
}

function setup(routes: Record<string, Route>) {
  const fake = createFakeFetch(routes);
  const api = createTogavsuApi({ contextToken: TOKEN, apiBase: "/m/pdf/api", fetch: fake.fetch });
  return { api, requests: fake.requests };
}

const PACK_ROUTES: Record<string, Route> = {
  "GET /m/pdf/api/packs": () => jsonResponse([{ id: "missouri-efiling" }, { id: "testcounty-circuit" }]),
  "GET /m/pdf/api/packs/missouri-efiling": () => jsonResponse(missouriAnswer()),
  "GET /m/pdf/api/packs/testcounty-circuit": () => jsonResponse(firmAnswer()),
};

afterEach(() => {
  resetCourtPacks();
  setCourtTemplateTransport(null);
  vi.restoreAllMocks();
});

describe("module startup: court packs", () => {
  it("installs the firm's effective packs and the module's default pack", async () => {
    const { api, requests } = setup({
      ...PACK_ROUTES,
      "GET /m/pdf/api/config": () => jsonResponse({
        default_pack: "testcounty-circuit",
        ocr_languages: ["eng", "spa"],
        large_doc_threshold_bytes: 41_943_040,
        node_lane_max_bytes: 209_715_200,
        max_input_bytes: 524_288_000,
      }),
    });

    let config: ModuleConfig | null = null;
    await installModuleCourtData(api, (next) => {
      config = next;
    });

    expect(config).toEqual({
      defaultPackId: "testcounty-circuit",
      ocrLanguages: ["eng", "spa"],
      largeDocThresholdBytes: 41_943_040,
      nodeLaneMaxBytes: 209_715_200,
      maxInputBytes: 524_288_000,
    });
    const state = getCourtPacksSnapshot();
    expect(state.source).toBe("host");
    expect(state.packs.map((pack) => pack.id)).toEqual(["missouri-efiling", "testcounty-circuit"]);
    expect(state.defaultPackId).toBe("testcounty-circuit");
    expect(defaultCourtPack().name).toBe("Testcounty Circuit");
    expect(state.packs[0]!.maxFileBytes).toBe(6_000_000);
    // The firm value is cited with the person's name, as the merge in @raiopdf/rules writes it.
    expect(firmSettingsOf(state.packs[0]!).map((mark) => mark.citation)).toEqual([
      "Firm setting (changed by Jordan Testwell on 2026-12-18)",
    ]);
    expect(requests.map((request) => `${request.method} ${request.url}`).sort()).toEqual([
      "GET /m/pdf/api/config",
      "GET /m/pdf/api/packs",
      "GET /m/pdf/api/packs/missouri-efiling",
      "GET /m/pdf/api/packs/testcounty-circuit",
    ]);
    for (const request of requests) {
      expect(request.headers.get(CONTEXT_HEADER)).toBe(TOKEN);
    }
  });

  it("keeps the bundled packs with the module's default when the packs can't load", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const { api } = setup({
      "GET /m/pdf/api/config": () => jsonResponse({ default_pack: "missouri-efiling" }),
      "GET /m/pdf/api/packs": () => errorResponse(500, "INTERNAL", "pack store offline"),
    });

    await installModuleCourtData(api);

    const state = getCourtPacksSnapshot();
    expect(state.source).toBe("bundled");
    expect(state.packs.map((pack) => pack.id)).toEqual(listPacks().map((pack) => pack.id));
    expect(state.defaultPackId).toBe("missouri-efiling");
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("pack store offline"));
    expect(warn.mock.calls.flat().join(" ")).not.toContain(TOKEN);
  });

  it("keeps the bundled packs when a host pack fails the pack loader", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const { api } = setup({
      ...PACK_ROUTES,
      "GET /m/pdf/api/packs/testcounty-circuit": () => jsonResponse(firmAnswer({ ...(firmPack() as object), maxFileBytes: -1 })),
      "GET /m/pdf/api/config": () => jsonResponse({ default_pack: "testcounty-circuit" }),
    });

    await installModuleCourtData(api);

    const state = getCourtPacksSnapshot();
    expect(state.source).toBe("bundled");
    expect(defaultCourtPack().id).toBe("florida");
  });

  it("loads the packs when the settings can't be read", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const { api } = setup({ ...PACK_ROUTES, "GET /m/pdf/api/config": () => errorResponse(503, "UNAVAILABLE") });

    await installModuleCourtData(api);

    const state = getCourtPacksSnapshot();
    expect(state.source).toBe("host");
    expect(state.packs).toHaveLength(2);
  });
});

describe("module startup: effective packs", () => {
  it("names the person by changed_by when the directory has no name", () => {
    expect(firmOverrideFrom({ pointer: "/maxFileBytes", value: 1, changed_by: "user-7", changed_by_name: "", changed_at: "2026-12-18" }))
      .toEqual({ pointer: "/maxFileBytes", value: 1, changedBy: "user-7", changedAt: "2026-12-18" });
  });

  it("refuses a bundled pack that fails its integrity check", () => {
    const tampered = { ...(missouriAnswer() as { pack: object }), firm_values: [] } as { pack: Record<string, unknown> };
    tampered.pack = { ...tampered.pack, name: "Changed on the way" };
    expect(() => effectivePackFromResponse(tampered as never)).toThrow(/integrity/u);
  });

  it("refuses a firm value the pack can't take", () => {
    const answer = missouriAnswer() as { firm_values: unknown[] };
    answer.firm_values = [{ pointer: "/noSuchField/deep", value: 1, changed_by: "u", changed_at: "2026-12-18" }];
    expect(() => effectivePackFromResponse(answer as never)).toThrow(/firm's values/u);
  });

  it("merges a firm pack's own firm values", () => {
    const answer = firmAnswer() as { firm_values: unknown[] };
    answer.firm_values = [{ pointer: "/maxFileBytes", value: 5_000_000, changed_by: "u", changed_by_name: "Jordan Testwell", changed_at: "2026-12-18" }];
    const pack = effectivePackFromResponse(answer as never) as { id: string; maxFileBytes: number };
    expect(pack.id).toBe("testcounty-circuit");
    expect(pack.maxFileBytes).toBe(5_000_000);
  });
});

describe("module startup: court templates", () => {
  it("offers formbook templates through the module API with the context header", async () => {
    const { api, requests } = setup({
      ...PACK_ROUTES,
      "GET /m/pdf/api/config": () => jsonResponse({ default_pack: "missouri-efiling" }),
      "GET /m/pdf/api/templates": () => jsonResponse([
        { court: MO_SUPREME, name: "Supreme Court of Missouri", doctypes: ["motion-brief"], fields: ["title"] },
      ]),
      "POST /m/pdf/api/templates/render": () => jsonResponse({ id: "doc-render", name: "2026-0001 Caption.pdf" }),
      "GET /m/pdf/api/documents/doc-render/content": () => new Response(new Uint8Array([37, 80, 68, 70])),
    });

    expect(hostOffersCourtTemplates()).toBe(false);
    await installModuleCourtData(api);
    expect(hostOffersCourtTemplates()).toBe(true);

    await expect(listCourtTemplates()).resolves.toHaveLength(1);
    await expect(renderCourtTemplate({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: { title: "Motion" } }))
      .resolves.toEqual({ documentId: "doc-render", name: "2026-0001 Caption.pdf", bytes: new Uint8Array([37, 80, 68, 70]) });

    const templateCalls = requests.filter((request) => /templates|documents/u.test(request.url));
    expect(templateCalls.map((request) => `${request.method} ${request.url}`)).toEqual([
      "GET /m/pdf/api/templates",
      "POST /m/pdf/api/templates/render",
      "GET /m/pdf/api/documents/doc-render/content",
    ]);
    for (const request of templateCalls) {
      expect(request.headers.get(CONTEXT_HEADER)).toBe(TOKEN);
    }
  });

  it("shows the module's render error message", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    const { api } = setup({
      "POST /m/pdf/api/templates/render": () => errorResponse(422, "OP_FAILED", "error: unknown variable: case_number"),
    });

    await installModuleCourtData(api);

    await expect(renderCourtTemplate({ court: MO_SUPREME, doctype: "motion-brief", part: "caption", fields: {} }))
      .rejects.toThrow("error: unknown variable: case_number");
  });
});
