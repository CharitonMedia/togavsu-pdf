// Togavsu: one place the UI reads jurisdiction packs from.
//
// The desktop build reads RaioPDF's bundled packs and default, exactly as before.
// A host (the Togavsu module) replaces them at startup with the firm's effective
// packs (bundled values merged with firm settings, each firm value marked) and
// its own default pack, before the app renders. Screens read the store through
// useCourtPacks(), so a later install (for example after an admin change)
// shows up without a reload.

import { useSyncExternalStore } from "react";
import {
  getDefaultPackId,
  getPack,
  listPacks,
  validateEffectivePack,
  type JurisdictionPack,
  type JurisdictionPackId,
} from "@raiopdf/rules";

export type CourtPacksState = {
  packs: readonly JurisdictionPack[];
  defaultPackId: JurisdictionPackId;
  source: "bundled" | "host";
};

/** What a host hands over: the effective packs as JSON, and its default pack id. */
export type HostCourtPacks = {
  packs: readonly unknown[];
  defaultPackId?: JurisdictionPackId | undefined;
};

/** How the host fetches JSON from the module API (path relative to /m/pdf/api/). */
export type CourtPacksRequest = (path: string) => Promise<unknown>;

const listeners = new Set<() => void>();
let state: CourtPacksState = bundledState();

function bundledState(defaultPackId: JurisdictionPackId = getDefaultPackId()): CourtPacksState {
  return { packs: listPacks(), defaultPackId, source: "bundled" };
}

function publish(next: CourtPacksState): void {
  state = next;
  for (const listener of listeners) {
    listener();
  }
}

export function getCourtPacksSnapshot(): CourtPacksState {
  return state;
}

export function subscribeCourtPacks(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** React hook: the packs and default the UI should offer. */
export function useCourtPacks(): CourtPacksState {
  return useSyncExternalStore(subscribeCourtPacks, getCourtPacksSnapshot, getCourtPacksSnapshot);
}

/** The pack with this id, or the default pack when the id is not offered. */
export function findCourtPack(
  id: JurisdictionPackId | null | undefined,
  current: CourtPacksState = state,
): JurisdictionPack {
  const match = id ? current.packs.find((pack) => pack.id === id) : undefined;
  return match ?? defaultCourtPack(current);
}

/** The default pack (falls back to RaioPDF's integrity-aware getPack()). */
export function defaultCourtPack(current: CourtPacksState = state): JurisdictionPack {
  return current.packs.find((pack) => pack.id === current.defaultPackId) ??
    (current.source === "bundled" ? getPack() : current.packs[0] ?? getPack());
}

/**
 * Set the default pack without replacing the packs (for a host that keeps the
 * bundled packs, or sets the default before it loads firm packs). Refused for
 * an id no offered pack has.
 */
export function setCourtPackDefault(defaultPackId: JurisdictionPackId): void {
  if (!state.packs.some((pack) => pack.id === defaultPackId)) {
    throw new Error(`Unknown jurisdiction pack: ${defaultPackId}`);
  }

  publish({ ...state, defaultPackId });
}

/**
 * Replace the offered packs with the host's effective packs. Every pack is
 * validated with the rules package's own loader; one bad pack refuses the
 * whole install and leaves the current packs in place.
 */
export function installHostCourtPacks(input: HostCourtPacks): CourtPacksState {
  if (!Array.isArray(input.packs) || input.packs.length === 0) {
    throw new Error("The host offered no jurisdiction packs.");
  }

  const packs = input.packs.map((raw, index) => validateEffectivePack(raw, `host pack ${index + 1}`));
  const ids = new Set<string>();
  for (const pack of packs) {
    if (ids.has(pack.id)) {
      throw new Error(`The host offered the pack ${pack.id} twice.`);
    }
    ids.add(pack.id);
  }

  const defaultPackId = input.defaultPackId && ids.has(input.defaultPackId)
    ? input.defaultPackId
    : ids.has(state.defaultPackId) ? state.defaultPackId : packs[0]!.id;

  const next: CourtPacksState = { packs, defaultPackId, source: "host" };
  publish(next);
  return next;
}

/**
 * Load the effective packs from the module API: GET packs (summaries), then
 * GET packs/{id} for each. The host passes its own request function, which
 * adds the context token.
 */
export async function loadHostCourtPacks(
  request: CourtPacksRequest,
  options: { defaultPackId?: JurisdictionPackId | undefined } = {},
): Promise<CourtPacksState> {
  const summaries = await request("packs");
  const list = Array.isArray(summaries)
    ? summaries
    : (summaries as { packs?: unknown } | null)?.packs;

  if (!Array.isArray(list)) {
    throw new Error("The host's pack list was not a list.");
  }

  const ids = list.map((entry) => (typeof entry === "string" ? entry : (entry as { id?: unknown } | null)?.id))
    .filter((id): id is string => typeof id === "string" && id.length > 0);
  const packs = await Promise.all(ids.map((id) => request(`packs/${encodeURIComponent(id)}`)));

  return installHostCourtPacks({ packs, defaultPackId: options.defaultPackId });
}

/** Go back to RaioPDF's bundled packs and default (desktop behavior). */
export function resetCourtPacks(): void {
  publish(bundledState());
}
