export {
  DEFAULT_PACK_ID,
  // Togavsu: host-set default pack id and one-shot effective pack registration.
  getDefaultPackId,
  setDefaultPackId,
  registerEffectivePack,
  getPack,
  getPackIntegrityBanner,
  getPackIntegrityIssues,
  listPacks,
  UNKNOWN_PACK_ID,
  unknownPack,
} from "./registry.js";
export {
  canonicalPackJson,
  packJsonSha256,
  verifyAppDataPackIntegrity,
  verifyBundledPackIntegrity,
} from "./packIntegrity.js";
export { preflight, shouldConvertToPdfA } from "./preflight.js";
// Togavsu: the module host validates a firm pack before merging its firm values.
export { validateJurisdictionPack } from "./packLoader.js";
// Togavsu: firm settings over packs (Togavsu PDF module).
export {
  applyFirmOverrides,
  checkFirmOverrides,
  copyPackAsFirmPack,
  effectivePackFromBundledJson,
  FIRM_PACK_ID_PATTERN,
  firmCitationsIn,
  firmSettingsForCheck,
  firmSettingsForField,
  firmSettingsOf,
  formatFirmSettingCitation,
  formatJsonPointer,
  isEffectivePack,
  loadEffectiveBundledPack,
  parseJsonPointer,
  PROTECTED_POINTERS,
  resetFirmValue,
  validateEffectivePack,
} from "./firmSettings.js";
export type {
  EffectivePack,
  FirmOverride,
  FirmOverrideError,
  FirmOverridesResult,
  FirmPackResult,
  FirmResetResult,
  FirmSettingMark,
} from "./firmSettings.js";
export {
  buildDocumentFacts,
  detectEncryptionState,
  detectSignatureFacts,
  hasEmbeddedSignatureMarkers,
} from "./documentFacts.js";
export { resolvePrepPlan } from "./prepPlan.js";
export {
  GARBLE_ALPHA_RATIO_THRESHOLD,
  GARBLE_MIN_NON_WHITESPACE_CHARS,
  GARBLE_PUNCT_OR_SYMBOL_RATIO_THRESHOLD,
  GARBLE_VOWELLESS_TOKEN_RATIO_THRESHOLD,
  scoreGarbledPage,
} from "./garbleScore.js";
export type {
  ActiveContentSignals,
  BuildDocumentFactsOptions,
  ConstraintApplicability,
  ConstraintEntry,
  ConstraintKind,
  ConstraintStance,
  DocumentFactError,
  DocumentFactName,
  DocumentFacts,
  DocumentFactsTextExtractor,
  EncryptionState,
  FormFieldFacts,
  GarbledPageInfo,
  GarbleReason,
  JurisdictionPack,
  JurisdictionPackId,
  PageFacts,
  PageTextByPage,
  PageOrientation,
  PageSizeInches,
  PdfARequirement,
  PdfAStance,
  PolicyConstraint,
  PossibleUnappliedRedactions,
  PrepDefault,
  PrepPlanStance,
  PrepPlanStep,
  PrepPlanStepId,
  PreflightCheck,
  PreflightReport,
  PreflightStatus,
  RectInches,
  RequiredPhraseConstraint,
  SelectionFacts,
  SelectionFileFacts,
  SignatureDetectionFacts,
  TextLayerCoverage,
  TextLayerQuality,
  TrivialTextImagePageInfo,
} from "./types.js";
export { deriveTextLayerQuality } from "./types.js";
export {
  lookupReporter,
  normalizeReporterAbbreviation,
  reporterTable,
} from "./authorities/reporters.js";
export {
  buildCaseReporterCitationPattern,
  buildCitationPatterns,
  federalConstitutionalPattern,
  federalRulePattern,
  federalStatutePattern,
  floridaRulePattern,
  floridaStatutePattern,
  georgiaStatutePattern,
  indianaStatutePattern,
  stateConstitutionalPattern,
  stateRulePattern,
} from "./authorities/citationPatterns.js";
export { detectAuthorities } from "./authorities/detectAuthorities.js";
export { authoritiesGarbleGate } from "./authorities/garbleGate.js";
export type {
  ReporterEntry,
  ReporterKind,
  ReporterTable,
} from "./authorities/reporters.js";
export type {
  CitationPattern,
  CitationPatternName,
} from "./authorities/citationPatterns.js";
export type {
  AuthoritiesGarbleGateResult,
} from "./authorities/garbleGate.js";
export type {
  AuthorityHit,
  AuthorityKind,
  DetectedAuthority,
} from "./authorities/types.js";
export type {
  AppDataPackIntegrityResult,
  PackAcknowledgmentStore,
  PackIntegrityIssue,
  PackManifest,
  PackManifestEntry,
} from "./packIntegrity.js";
