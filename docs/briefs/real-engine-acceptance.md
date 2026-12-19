# Real-engine acceptance tests (MOD-PDF-07, 08, 09, 10, 12, 18)

Branch: `claude/pdf-real-engine-acceptance`

## Goal

The Postgres acceptance suite covers MOD-PDF-01 to 06, 11, 13 to 16 against a fake raio-serverd. The criteria below need the real engine, so they are not tested yet. Add them to the container suite (`acceptance/containersmoke`, run by `scripts/ci/container-smoke.sh` in the Image job), which runs the real module image with the real Stirling engine, Node lane, OCRmyPDF and Typst.

## Work

1. MOD-PDF-07: OCR makes a scanned fixture searchable and reports verified, missing and garbled pages honestly. Build the scanned fixture in the test (no binary fixtures from outside).
2. MOD-PDF-08: verified redaction removes the text (re-extraction finds none) and writes no output when verification fails. Cover the failure case too.
3. MOD-PDF-09: a production set publishes Bates-numbered PDFs, index, DAT, draft privilege log and the package ZIP; production outputs are attorney-only by default.
4. MOD-PDF-10: Prepare for Filing with `missouri-efiling` runs preflight with citations and splits an oversized file under the pack's limit.
5. MOD-PDF-12: a formbook template for a Missouri court renders a caption page from caption fields.
6. MOD-PDF-18: the container runs as 65532 with `network: []`, starts the engine on demand and stops it after `engine_idle_minutes` (set the setting low in the test; do not add a timeout), and the Trivy rule in PRD section 10 holds.
7. Name each test with its MOD-PDF number so `grep MOD-PDF-` maps every criterion to a test.

## Done when

Every criterion above has a passing test in the container suite in CI, and the PR body maps each MOD-PDF number to its test.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
