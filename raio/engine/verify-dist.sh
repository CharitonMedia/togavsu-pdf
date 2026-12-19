#!/usr/bin/env bash
# Togavsu: verify the built Stirling JAR and the inputs recorded beside it.
set -euo pipefail

engine_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
jar=$1
platform=$2
manifest=$jar.source
overrides=$engine_dir/dependency-overrides.gradle

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum < "$1" | awk '{print $1}'
  else
    shasum -a 256 < "$1" | awk '{print $1}'
  fi
}

[[ -f "$jar" && -f "$manifest" && -s "$overrides" ]] || exit 1
tag=$(<"$engine_dir/PINNED_TAG")
commit=$(<"$engine_dir/PINNED_COMMIT")
jar_sha=$(sha256_file "$jar")
overrides_sha=$(sha256_file "$overrides")

grep -Fxq "tag=$tag" "$manifest" &&
  grep -Fxq "commit=$commit" "$manifest" &&
  grep -Fxq "platform=$platform" "$manifest" &&
  grep -Fxq "sha256=$jar_sha" "$manifest" &&
  grep -Fxq "dependency_overrides_sha256=$overrides_sha" "$manifest"
