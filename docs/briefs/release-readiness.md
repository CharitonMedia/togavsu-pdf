# Release readiness: credits check, package check, 1.0.0-rc.1 metadata

Branch: `claude/pdf-release-readiness`

## Goal

Get the repo ready for the first release draft (`v1.0.0-rc.1`). Tagging, GitHub releases and the marketplace upload wait for Patrick's yes; this PR only makes the tree ready.

## Work

1. MOD-PDF-17 test: README, NOTICE, the help page and the About screen name RaioPDF (Macrify-LLC/raiopdf via CharitonMedia/raiopdf) and formbook (davidawad/formbook) with links; the image holds the notices and SOURCE.md. Make it a CI check (Go test over the tree plus a container check over the image).
2. MOD-PDF-19: confirm RaioPDF's own test suites all run in CI (list them in the PR body); add any that are skipped.
3. Run `togavsu-module check -installable -strict package` (built from the pinned core) in CI on the package, if it is not already a check.
4. Set the manifest and Go version strings to `1.0.0` where the release tooling expects them (grep for the current version in `package/togavsu-module.yaml`, Go source, `docs/openapi.json` and tests).
5. Check `.github/workflows/release.yml` (core `module-release.yml` pinned) produces the signed-ready artifacts for a tag, with a dry run that does not push a tag.

## Done when

All checks are green and a dry run of the release workflow on the head builds the package and image without tagging.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
