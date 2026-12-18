#!/usr/bin/env bash
# Fails when CI or its scripts name a scratch Docker resource (an image tag it builds, a
# container or a volume) without the claude-pdf- prefix AGENTS.md gives scratch
# resources. It reads literal names: `-t <tag>` on a build, `--name <name>`, a script's
# default name (`name=${1:-<name>}`) and the container smoke test's default name.
#
#   scripts/ci/check-scratch-names.sh [file or directory ...]
#
# With no arguments it checks .github/, scripts/, acceptance/containersmoke/ and docs/.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
if [ "$#" -eq 0 ]; then
  set -- "$root/.github" "$root/scripts" "$root/acceptance/containersmoke" "$root/docs"
fi

names=$(
  {
    grep -rhoE -- '(buildx build|docker build)[^#]*[[:space:]]-t[[:space:]]+[A-Za-z0-9_.:/-]+' "$@" | sed -E 's/.*-t[[:space:]]+//'
    grep -rhoE -- '--name[[:space:]]+"?[A-Za-z0-9_.-]+' "$@" | sed -E 's/--name[[:space:]]+"?//'
    grep -rhoE -- 'name=\$\{1:-[A-Za-z0-9_.-]+\}' "$@" | sed -E 's/name=\$\{1:-(.*)\}/\1/'
    grep -rhoE -- 'name = "[A-Za-z0-9_.-]+"' "$@" | sed -E 's/name = "(.*)"/\1/'
  } || true
)
bad=$(printf '%s\n' "$names" | grep -v '^$' | grep -v '^claude-pdf-' || true)
if [ -n "$bad" ]; then
  echo "Scratch Docker names without the claude-pdf- prefix (AGENTS.md, Hygiene):" >&2
  printf '%s\n' "$bad" | sort -u >&2
  exit 1
fi
echo "Scratch Docker names use the claude-pdf- prefix."
