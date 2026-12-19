# Autosave edge cases left from PR 5

Branch: `claude/pdf-autosave-edges`

## Goal

Two known gaps in unsaved-work recovery inside the sandboxed module frame:

1. For a very large streamed document, an unsaved page operation lives in a separate output document. Reopening the original does not take the person to that output (it stays in their document list). Reopening the original should open the output with the restore notice, the way in-memory documents work.
2. If the module is open in two browser tabs at once, both tabs reopen the same recovered documents at startup. Only one tab should take each recovered document; the other should show it as open elsewhere or leave it alone.

## Work

- Code is in `raio/apps/ui/src/lib/host/togavsuAutosave.ts`, `togavsuHost.ts`, `App.tsx`, and the Go workspace endpoints (`/documents/{id}/working`, `/documents/{id}/draft`).
- The frame is an opaque origin: no localStorage, no BroadcastChannel across tabs you can count on, no same-origin workers. Coordinate through the server (for example a short claim on the workspace document recorded server-side, released on pagehide and on close). Do not use a time limit to expire a claim; release it on events, and let a later open take over a claim whose tab is gone (for example by the claim carrying a tab id the server can see is no longer polling, or an explicit "open here" choice).
- Tests: Vitest for both cases, Go acceptance for any server change, and the togavsu browser smoke for the large-document case.

## Done when

Both cases behave as above in the browser smoke, with no time-based expiry.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
