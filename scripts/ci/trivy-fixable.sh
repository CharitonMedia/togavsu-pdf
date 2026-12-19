#!/usr/bin/env bash
# Lists the image's HIGH and CRITICAL findings that have a fixed version (Trivy
# --ignore-unfixed) and warns with their count. PRD section 10: these must be zero before
# a release. TRIVY_IMAGE names the pinned Trivy image (ci.yml sets it).
#
#   scripts/ci/trivy-fixable.sh <image>
set -euo pipefail

image=${1:?usage: trivy-fixable.sh <image>}
trivy=${TRIVY_IMAGE:?TRIVY_IMAGE is not set}
out=$(mktemp)
trap 'rm -f "$out"' EXIT

docker run --rm --name "claude-pdf-trivy-$$-$RANDOM" -v /var/run/docker.sock:/var/run/docker.sock "$trivy" image --quiet \
  --scanners vuln --severity HIGH,CRITICAL --ignore-unfixed --format json "$image" > "$out"
python3 - "$out" <<'PY'
import json, sys
results = json.load(open(sys.argv[1])).get("Results") or []
rows = [(r["Target"], v["PkgName"], v.get("InstalledVersion", ""), v["VulnerabilityID"], v["Severity"], v.get("FixedVersion", ""))
        for r in results for v in (r.get("Vulnerabilities") or [])]
for row in rows:
    print(" | ".join(row))
if rows:
    print(f"::warning::{len(rows)} HIGH or CRITICAL findings have a fixed version; fix them before a release (docs/SCAN.md).")
else:
    print("No HIGH or CRITICAL finding has a fixed version.")
PY
