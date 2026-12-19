# Rebuild the desktop engine when the Stirling overrides change

Branch: `claude/pdf-desktop-engine-rebuild`

## Goal

PR 7 rebuilt the Stirling v2.14.0 JAR with patched libraries through `raio/engine/dependency-overrides.gradle`, passed by `raio/engine/build.sh`, and records the script's SHA-256 in the JAR's `.source` file. The module image always rebuilds the engine, so it is fine. RaioPDF's desktop installer scripts and their CI caches decide whether to rebuild the engine from the Stirling tag and the JAR hash only, so a change to the overrides file alone would not rebuild the desktop engine.

## Work

1. Find every place under `raio/` (installer scripts, `raio/engine/*.sh`, workflow cache keys copied from RaioPDF) that keys an engine rebuild or cache on the tag or JAR hash, and add the overrides file's hash to the key.
2. Add a check that fails if the overrides file changes and the recorded hash in the built JAR's `.source` does not match.
3. Keep changes marked `Togavsu:` and add a NOTICE line.

## Done when

Changing only `dependency-overrides.gradle` forces an engine rebuild everywhere an engine is built or cached, and a test or CI step proves it.

## Rules for this PR

- Delete this brief file (`docs/briefs/` entry) in the last commit before merge.
- CI runs on GitHub. Every check must be green on the head commit, and the PR body lists the CI results for that head (the Codex checkpoint reads them).
- Codex reviews the PR (`@codex review`). Fix its findings; if the same issue fails three passes, stop and raise it with Patrick.
- No new timeouts or time limits anywhere, in code, tests or CI.
- Keep `NOTICE` "What we changed" current for anything changed under `raio/` or `formbook/`, and mark changed RaioPDF blocks `Togavsu:`.
- Synthetic test data only. User-facing copy: plain words, no em dashes, never "actually", no "your own firm" style phrasing.
- Contracts in `docs/contracts/` change in their own commit before the code that follows them.
