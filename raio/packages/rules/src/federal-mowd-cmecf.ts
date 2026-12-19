// Togavsu: new pack for the Togavsu PDF module (see data/SOURCES-missouri-federal.md).
import federalMowdCmecfJson from "../data/federal-mowd-cmecf.json" with { type: "json" };
import { validateJurisdictionPack } from "./packLoader.js";

export const federalMowdCmecfPack = validateJurisdictionPack(
  federalMowdCmecfJson,
  "W.D. Mo. CM/ECF jurisdiction pack",
);
