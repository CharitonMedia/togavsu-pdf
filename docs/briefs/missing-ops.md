# Agent ops for PDF/A, replace text and table of authorities

Branch: `claude/pdf-missing-ops`

## Goal

PRD section 6 promises `POST /m/pdf/api/ops/{op}` for PDF/A conversion, replace text and the table of authorities page. They have no endpoint: raio-serverd has no op for them because the app runs them in the browser through the engine proxy (Stirling routes). Agents need them.

## Work

1. Add `pdfa_convert`, `replace_text` and `table_of_authorities` ops. Prefer adding them to raio-serverd (`raio/apps/serverd/src/ops.rs`, `op-args.json`) calling the same Stirling routes the UI calls, so the app and agents share one path. Match the UI's arguments and defaults (find them in `raio/apps/ui/src`).
2. Inputs are core file ids; outputs publish to the named matter like the other ops.
3. Update `op-args.json` (its drift tests must stay green), `docs/contracts/serverd.md`, `host-api.md`, `docs/openapi.json` and the Agents help page.
4. Tests: serverd unit tests, Go acceptance with the strict fake, and one container test per op against the real engine (PDF/A output validates as PDF/A; replaced text re-extracts; the TOA page lists the authorities in a fixture brief).

## Done when

All three ops run against the real image from the API, and MOD-PDF-06 covers them.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
