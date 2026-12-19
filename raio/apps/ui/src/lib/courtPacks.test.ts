// Togavsu: tests for the court pack store (bundled on the desktop, host packs in the module).
import { afterEach, describe, expect, it, vi } from "vitest";
import { applyFirmOverrides, getPack, listPacks } from "@raiopdf/rules";
import {
  defaultCourtPack,
  findCourtPack,
  getCourtPacksSnapshot,
  installHostCourtPacks,
  loadHostCourtPacks,
  resetCourtPacks,
  setCourtPackDefault,
  subscribeCourtPacks,
} from "./courtPacks";

function effectiveMissouri() {
  const result = applyFirmOverrides(getPack("missouri-efiling"), [
    { pointer: "/maxFileBytes", value: 6_000_000, changedBy: "Jordan Testwell", changedAt: "2026-12-18" },
  ]);
  if (!result.ok) throw new Error("merge failed");
  return JSON.parse(JSON.stringify(result.pack)) as unknown;
}

describe("court pack store", () => {
  afterEach(() => resetCourtPacks());

  it("offers RaioPDF's bundled packs and Florida default on the desktop", () => {
    const state = getCourtPacksSnapshot();
    expect(state.source).toBe("bundled");
    expect(state.packs.map((pack) => pack.id)).toEqual(listPacks().map((pack) => pack.id));
    expect(defaultCourtPack().id).toBe("florida");
    expect(findCourtPack("no-such-pack").id).toBe("florida");
  });

  it("lets a host set the default pack at startup", () => {
    const listener = vi.fn();
    const unsubscribe = subscribeCourtPacks(listener);
    setCourtPackDefault("missouri-efiling");
    unsubscribe();

    expect(listener).toHaveBeenCalledTimes(1);
    expect(defaultCourtPack().id).toBe("missouri-efiling");
    expect(findCourtPack(null).id).toBe("missouri-efiling");
    expect(() => setCourtPackDefault("no-such-pack")).toThrow(/Unknown jurisdiction pack/u);
  });

  it("installs the host's effective packs with their firm marks", () => {
    const firmPack = { ...(JSON.parse(JSON.stringify(getPack("missouri-efiling"))) as object), id: "testcounty-circuit", name: "Testcounty Circuit" };
    const state = installHostCourtPacks({ packs: [effectiveMissouri(), firmPack], defaultPackId: "missouri-efiling" });

    expect(state.source).toBe("host");
    expect(state.packs.map((pack) => pack.id)).toEqual(["missouri-efiling", "testcounty-circuit"]);
    expect(defaultCourtPack().maxFileBytes).toBe(6_000_000);
    expect(findCourtPack("testcounty-circuit").name).toBe("Testcounty Circuit");
    expect((defaultCourtPack() as { firmSettings?: unknown[] }).firmSettings).toHaveLength(1);
  });

  it("refuses a bad host pack and keeps the current packs", () => {
    const before = getCourtPacksSnapshot();
    const bad = { ...(effectiveMissouri() as object), maxFileBytes: -1 };

    expect(() => installHostCourtPacks({ packs: [bad] })).toThrow();
    expect(() => installHostCourtPacks({ packs: [] })).toThrow(/no jurisdiction packs/u);
    expect(() => installHostCourtPacks({ packs: [effectiveMissouri(), effectiveMissouri()] })).toThrow(/twice/u);
    expect(getCourtPacksSnapshot()).toBe(before);
  });

  it("loads packs through the host's request function", async () => {
    const request = vi.fn(async (path: string) => {
      if (path === "packs") return [{ id: "missouri-efiling" }];
      if (path === "packs/missouri-efiling") return effectiveMissouri();
      throw new Error(`unexpected ${path}`);
    });

    const state = await loadHostCourtPacks(request, { defaultPackId: "missouri-efiling" });

    expect(request).toHaveBeenCalledWith("packs");
    expect(state.defaultPackId).toBe("missouri-efiling");
    expect(state.packs[0]?.maxFileBytes).toBe(6_000_000);
    await expect(loadHostCourtPacks(async () => ({ nope: true }))).rejects.toThrow(/not a list/u);
  });
});
