# Firm court pack values in the tool and op lanes

Branch: `claude/pdf-firm-pack-lanes`

## Goal

In the app, firm pack values work: the togavsu host merges them in TypeScript with `effectivePackFromBundledJson` / `applyFirmOverrides` from `@raiopdf/rules`. The agent API's tool lane (`/m/pdf/api/tools/{tool}`) and op lane (`/m/pdf/api/ops/{op}`) cannot: RaioPDF's Node one-shot lane reads only the shipped packs, so `prepare_for_filing`, `build_filing_packet` and `batch_cleanup` answer 409 `FIRM_PACK_VALUES` for a firm pack or a shipped pack with firm values. Agents must get the same rules a person gets.

## Work

1. Build the effective pack for those calls with the same TypeScript merge (no Go re-implementation; the contract in `docs/contracts/host-api.md` says the server never re-implements it). One way: a one-shot entry in `raio/apps/mcp` (or `raio/packages/rules`) that takes the bundled pack, the firm values and the call, merges with `@raiopdf/rules`, and runs the tool on the merged pack. Pass the firm values from the Go server as JSON.
2. Remove the `FIRM_PACK_VALUES` refusal from both lanes; keep `default_pack` as the default.
3. Preflight results through the API must cite the firm setting exactly as the app does (`Firm setting (changed by <name> on <date>)`).
4. Update the Agents help page, the contract and `docs/openapi.json`.
5. Tests: acceptance (fake lane gets the merged pack) and a container test against the real Node lane showing a changed firm value changes the preflight answer.

## Done when

An agent call with a firm value set gets the same preflight result and citation the app shows, in the real image.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
