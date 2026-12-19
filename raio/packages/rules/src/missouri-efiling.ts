// Togavsu: new pack for the Togavsu PDF module (see data/SOURCES-missouri-federal.md).
import missouriEfilingJson from "../data/missouri-efiling.json" with { type: "json" };
import { validateJurisdictionPack } from "./packLoader.js";

export const missouriEfilingPack = validateJurisdictionPack(
  missouriEfilingJson,
  "Missouri eFiling jurisdiction pack",
);
