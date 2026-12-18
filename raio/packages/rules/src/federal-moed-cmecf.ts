// Togavsu: new pack for the Togavsu PDF module (see data/SOURCES-missouri-federal.md).
import federalMoedCmecfJson from "../data/federal-moed-cmecf.json" with { type: "json" };
import { validateJurisdictionPack } from "./packLoader.js";

export const federalMoedCmecfPack = validateJurisdictionPack(
  federalMoedCmecfJson,
  "E.D. Mo. CM/ECF jurisdiction pack",
);
