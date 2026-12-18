# Build rules for this repository

This repository is one Togavsu marketplace module, PDF (`pdf`). docs/PRD.md is the approved scope and wins over every other source on what it states. Where it is silent, follow RaioPDF's own behavior.

## Ground rules

- **Credit stays intact.** Never remove or edit a copyright, license or credit notice in `raio/` or `formbook/`. Every PR that changes a file in `raio/` or `formbook/` adds a line to NOTICE under "What we changed" and marks the changed block in code with a `Togavsu:` comment.
- **Import, don't rewrite.** Reuse RaioPDF's code (crates, packages, apps) as libraries or with small marked edits. Don't copy RaioPDF code into a second place, and don't rewrite a working RaioPDF feature.
- **Desktop build keeps working.** Changes in `raio/` keep RaioPDF's desktop build and its tests passing; module behavior goes behind the web host and the `togavsu` build mode.
- **Public kit only** on the Togavsu side: github.com/CharitonMedia/togavsu's pkg/modulekit, cmd/togavsu-module and pkg/modulekit/coretest, its public API and its module docs, at the version go.mod pins. Never import the core's internal packages and never copy core code. List kit or API gaps in the PR body under "Contributor gaps" and hold that part back in package/pending.yaml.
- **Self-contained.** Own schema `mod_pdf`, links to core records by id, no copied core records, firm files only through the core's Files API, the work folder only for working copies.
- **Agent endpoints.** Every screen action is also a JSON endpoint under /m/pdf/api/, listed in /m/pdf/api/openapi.json with an operationId and in the help guide.
- **Settings.** Every value a firm might change is a module setting checked by settings.CheckModule. Every legal rule in a court pack is a firm setting an admin can change (PRD section 7). Never hard-code a legal rule.
- **Credentials** come only at runtime from settings or the core, never from code, tests, fixtures, logs or commits. Passwords for PDF protection travel in request bodies only and are never logged or stored.
- **No network.** The module reaches no outside service (`network: []`). Tests use fixtures and local servers only.
- **Synthetic data only:** the core's fixture firm (Example Law LLC, attorney Jordan Testwell, matter 2026-0001 Sample v. Placeholder, client Avery Sample, opposing party Riley Placeholder, county Testcounty). Never a real client name or document.
- **Writing.** User-facing copy (help pages, screen text, notices) is plain and short, with no em dashes.

## Done

Done means every acceptance criterion in docs/PRD.md section 13 passes in the acceptance suite, the container smoke test or the browser smoke test, failure paths included, and RaioPDF's own tests still pass. Never skip, disable or weaken a test to get green, and set no time limit or timeout the PRD doesn't state. A fix that fails three times for the same issue goes to Patrick.

## Hygiene

Scratch files, containers, images and volumes you create on any machine are named with the `claude-pdf-` prefix and removed when you're done. Heavy builds run on LawLab or GitHub-hosted runners, never on Render-1.
