#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/claude-pdf-engine-dist.XXXXXXXX")
trap 'rm -rf -- "$fixture"' EXIT

cp "$root/raio/engine/verify-dist.sh" "$fixture/"
printf '%s\n' 'v0.0.0' > "$fixture/PINNED_TAG"
printf '%s\n' 'synthetic-commit' > "$fixture/PINNED_COMMIT"
jar=$fixture/stirling.jar
overrides=$fixture/dependency-overrides.gradle
printf '%s\n' 'synthetic JAR bytes' > "$jar"
printf '%s\n' '// original overrides' > "$overrides"

write_manifest() {
  cat > "$jar.source" <<EOF
tag=v0.0.0
commit=synthetic-commit
platform=linux-x64
sha256=$(sha256sum < "$jar" | cut -d' ' -f1)
dependency_overrides_sha256=$(sha256sum < "$overrides" | cut -d' ' -f1)
EOF
}

write_manifest
bash "$fixture/verify-dist.sh" "$jar" linux-x64
printf '%s\n' '// updated overrides' > "$overrides"
if bash "$fixture/verify-dist.sh" "$jar" linux-x64; then
  echo "The verifier accepted a JAR built with stale overrides." >&2
  exit 1
fi
sed -i '/^dependency_overrides_sha256=/d' "$jar.source"
if bash "$fixture/verify-dist.sh" "$jar" linux-x64; then
  echo "The verifier accepted a JAR with no overrides hash." >&2
  exit 1
fi
write_manifest
bash "$fixture/verify-dist.sh" "$jar" linux-x64
