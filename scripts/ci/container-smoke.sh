#!/usr/bin/env bash
# Container smoke test (docs/PRD.md section 12): checks the image's runtime contents (Ubuntu
# 26.04, Python 3.14, the source-built OCR tools and the source-built list), then starts the
# module image against the kit's coretest core, waits for /healthz, opens a fixture PDF
# through the module API and runs OCR, Bates numbering and verified redaction on it
# (acceptance/containersmoke). Needs Docker, Go and TOGAVSU_TEST_DATABASE_URL. With
# TRIVY_IMAGE set (CI sets it) the suite also scans the image and fails on any HIGH or
# CRITICAL finding (scripts/ci/trivy-high-critical.sh).
#
#   scripts/ci/container-smoke.sh <image>
#
# PDF_SMOKE_NAME names the container and its data volume (default claude-pdf-smoke:
# AGENTS.md names scratch Docker resources claude-pdf-*); the test removes both when it ends.
set -euo pipefail

image=${1:?usage: container-smoke.sh <image>}
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$root"

missing=()
[[ -f go.mod && -d cmd/pdf ]] || missing+=("the Go server (go.mod, cmd/pdf; slice 1)")
[[ -f package/togavsu-module.yaml ]] || missing+=("the module package (package/togavsu-module.yaml; slice 1)")
[[ -f raio/apps/serverd/Cargo.toml ]] || missing+=("raio-serverd (raio/apps/serverd; slice 2)")
[[ -d raio/apps/ui/src/lib/host ]] || missing+=("the web host adapter (raio/apps/ui/src/lib/host; slice 3)")
[[ -f internal/server/agent.go ]] || missing+=("the agent API the smoke runs its tools through (internal/server/agent.go; slice 6)")
if ((${#missing[@]} > 0)); then
  echo "container smoke: can't run yet; missing:" >&2
  printf '  %s\n' "${missing[@]}" >&2
  exit 1
fi
: "${TOGAVSU_TEST_DATABASE_URL:?TOGAVSU_TEST_DATABASE_URL must point at the test Postgres}"

if [[ -n "${CI:-}" && -z "${TRIVY_IMAGE:-}" ]]; then
  echo "container smoke: TRIVY_IMAGE is not set in CI, so the image scan can't run." >&2
  exit 1
fi

bash scripts/ci/image-tools-check.sh "$image"

# -timeout 0 turns off go test's default limit.
PDF_SMOKE_IMAGE=$image go test -tags containersmoke -count=1 -timeout 0 -v ./acceptance/containersmoke/
