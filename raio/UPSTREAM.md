# RaioPDF upstream

This folder is RaioPDF, imported whole for the Togavsu PDF module.

- Upstream: https://github.com/Macrify-LLC/raiopdf (Copyright (c) 2026 Macrify LLC, GPL-3.0-only)
- Imported from the fork https://github.com/CharitonMedia/raiopdf at commit
  `005c3d8dcacfc6a905a93d4754f84561c2a10871` (main, Dec 16 2026), with `git archive`.
- Every change made here for Togavsu is listed in the repository's NOTICE file and marked in
  code with a `Togavsu:` comment on the changed block, so a later sync from upstream can find them.
- The Stirling-PDF engine stays pinned at RaioPDF's tag (`raio/engine/PINNED_TAG`, v2.14.0, commit
  `41f1cb2c22b8b117eb07f4cc0cf88c8a782c4a50`). Togavsu adds `raio/engine/dependency-overrides.gradle`,
  which `engine/build.sh` passes to the Gradle build to raise bundled Java libraries with fixable
  HIGH or CRITICAL CVEs to fixed releases (togavsu-pdf `docs/SCAN.md`). Drop a line there once the
  pinned Stirling tag ships that version; the build stops if Stirling's Spring Boot release changes.
