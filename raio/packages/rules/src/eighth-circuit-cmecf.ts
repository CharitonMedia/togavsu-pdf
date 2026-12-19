// Togavsu: new pack for the Togavsu PDF module (see data/SOURCES-missouri-federal.md).
import eighthCircuitCmecfJson from "../data/eighth-circuit-cmecf.json" with { type: "json" };
import { validateJurisdictionPack } from "./packLoader.js";

export const eighthCircuitCmecfPack = validateJurisdictionPack(
  eighthCircuitCmecfJson,
  "Eighth Circuit CM/ECF jurisdiction pack",
);
