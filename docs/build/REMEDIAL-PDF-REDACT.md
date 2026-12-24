# Proposed module assignment: PDF redaction provider

Task ID: `b3-remedial-pdf-redact`.

Planning only. No product code until the exact task contract is locked and approved.

## Scope

Expose the existing PDF redaction engine as the real `pdf.redact.v1` module provider consumed by Discovery. Preserve the source PDF; return a redacted derivative and operation result.

## Acceptance

1. PDF declares and serves `pdf.redact.v1` with a versioned schema and manifest/provider registration.
2. The provider accepts an authorized source file/version and bounded redaction instructions, validates them, and returns a derivative PDF plus operation metadata; it never overwrites or changes original bytes.
3. Provider calls enforce the existing module/core access contract, record actor and outcome, and fail closed for missing source, invalid geometry or denied access.
4. Synthetic tests verify redacted content is removed from the derivative, original hash/bytes remain unchanged, and repeated calls are deterministic or explicitly idempotent.

## Non-goals

No matter-folder persistence (Discovery owns filing the derivative), no new PDF editor, no live documents, release publication or deployment.
