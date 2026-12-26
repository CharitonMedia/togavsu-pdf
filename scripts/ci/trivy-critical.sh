#!/usr/bin/env bash
# Fails when the image has any CRITICAL vulnerability, whether or not a fixed version
# exists. The Togavsu marketplace rejects a module whose image has one, so a finding with
# no fix yet has to be removed some other way (PDF 1.0.2 was rejected for libxml2's
# CVE-2026-6653, which Debian's Tesseract brought in; docs/SCAN.md). TRIVY_IMAGE names the
# pinned Trivy image (ci.yml sets it).
#
# Trivy reads package databases and language lock files. It can't see a library linked
# into a binary, so the libraries inside Ghostscript, qpdf and Tesseract are checked by
# hand when their pins move (docs/SCAN.md).
#
#   scripts/ci/trivy-critical.sh <image>
set -euo pipefail

image=${1:?usage: trivy-critical.sh <image>}
trivy=${TRIVY_IMAGE:?TRIVY_IMAGE is not set}
out=$(mktemp)
trap 'rm -f "$out"' EXIT

docker run --rm --name "claude-pdf-trivy-$$-$RANDOM" -v /var/run/docker.sock:/var/run/docker.sock "$trivy" image --quiet \
  --scanners vuln --severity HIGH,CRITICAL --format json "$image" > "$out"
python3 - "$out" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
results = doc.get("Results")
if results is None:
    # A scan that found no package list at all is not a clean scan.
    print("::error::Trivy returned no results for the image; it could not be scanned.")
    sys.exit(1)
rows = [(r["Target"], v["PkgName"], v.get("InstalledVersion", ""), v["VulnerabilityID"], v["Severity"],
         v.get("FixedVersion") or "no fix yet")
        for r in results for v in (r.get("Vulnerabilities") or [])]
critical = [row for row in rows if row[4] == "CRITICAL"]
high = [row for row in rows if row[4] == "HIGH"]
print(f"HIGH findings: {len(high)} ({len([r for r in high if r[5] != 'no fix yet'])} with a fixed version)")
print(f"CRITICAL findings: {len(critical)}")
for row in critical:
    print("::error::" + " | ".join(row))
if critical:
    print(f"::error::{len(critical)} CRITICAL findings. The marketplace rejects the image; remove each one, fix or no fix.")
    sys.exit(1)
PY
