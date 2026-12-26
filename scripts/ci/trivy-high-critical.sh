#!/usr/bin/env bash
# Fails when the image has any HIGH or CRITICAL vulnerability, whether or not a fixed
# version exists. Nothing is filtered: no ignore file, no severity override and no
# "unfixed" filter. It also fails when Trivy finds no package list to read or when the
# image is not Ubuntu, since neither is a clean scan. TRIVY_IMAGE names the pinned Trivy
# image (ci.yml sets it); each run downloads the vulnerability database fresh.
#
# The scan is the one the Togavsu release check runs:
#   trivy image --scanners vuln --severity HIGH,CRITICAL --exit-code 1 <image>
#
# Trivy reads package databases and language lock files. It can't see a program compiled
# from source, so the image lists those in /usr/share/licenses/togavsu/source-built.txt
# with the date each was last checked by hand (scripts/ci/image-tools-check.sh checks the
# list is there).
#
#   scripts/ci/trivy-high-critical.sh <image>
set -euo pipefail

image=${1:?usage: trivy-high-critical.sh <image>}
trivy=${TRIVY_IMAGE:?TRIVY_IMAGE is not set}
out=$(mktemp)
trap 'rm -f "$out"' EXIT

status=0
docker run --rm --name "claude-pdf-trivy-$$-$RANDOM" -v /var/run/docker.sock:/var/run/docker.sock "$trivy" image --quiet \
  --scanners vuln --severity HIGH,CRITICAL --exit-code 1 --format json "$image" > "$out" || status=$?
# 0: no finding. 1: findings (listed below). Anything else: the scan itself failed.
if [ "$status" -ne 0 ] && [ "$status" -ne 1 ]; then
  echo "::error::Trivy could not scan $image (exit $status)." >&2
  exit 1
fi
python3 - "$out" "$image" "$status" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
image, status = sys.argv[2], int(sys.argv[3])
results = doc.get("Results")
if not results:
    # A scan that found no package list at all is not a clean scan.
    print("::error::Trivy returned no results for the image; it could not be scanned.")
    sys.exit(1)
os_info = (doc.get("Metadata") or {}).get("OS") or {}
family, release = os_info.get("Family", ""), os_info.get("Name", "")
if family != "ubuntu":
    print(f"::error::Trivy reads the image's base system as '{family or 'unknown'}', not Ubuntu.")
    sys.exit(1)
if not any(r.get("Class") == "os-pkgs" for r in results):
    print("::error::Trivy found no Ubuntu package list in the image.")
    sys.exit(1)
rows = [(r["Target"], v["PkgName"], v.get("InstalledVersion", ""), v["VulnerabilityID"], v["Severity"],
         v.get("FixedVersion") or "no fix yet")
        for r in results for v in (r.get("Vulnerabilities") or [])]
critical = [row for row in rows if row[4] == "CRITICAL"]
high = [row for row in rows if row[4] == "HIGH"]
for row in rows:
    print("::error::" + " | ".join(row))
scanned = (doc.get("CreatedAt") or "")[:10]
if rows or status != 0:
    print(f"::error::{image}: {len(high)} HIGH and {len(critical)} CRITICAL findings (ubuntu {release}, scanned {scanned}). Fix each one; none may be hidden.")
    sys.exit(1)
print(f"PASS: {image}: 0 HIGH, 0 CRITICAL (ubuntu {release}, scanned {scanned})")
PY
