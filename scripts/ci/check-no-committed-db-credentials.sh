#!/usr/bin/env bash
# Fails when a workflow or CI script commits a database password: a literal
# POSTGRES_PASSWORD value, or a URL with a literal password in it. AGENTS.md: credentials
# come only at runtime, never from code, tests or commits; CI makes its test Postgres
# password at run time (scripts/ci/start-postgres.sh).
#
#   scripts/ci/check-no-committed-db-credentials.sh [file or directory ...]
#
# With no arguments it checks .github/ and scripts/.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
if [ "$#" -eq 0 ]; then
  set -- "$root/.github" "$root/scripts"
fi

# A value that starts with $ comes from the environment or an expression at run time.
literal_env='POSTGRES_PASSWORD[[:space:]]*[:=][[:space:]]*["'"'"']?[^$"'"'"'[:space:]]'
literal_url='[a-z][a-z0-9+.-]*://[^/:@[:space:]]+:[^$@/[:space:]{][^@/[:space:]]*@'

if hits=$(grep -rnE -e "$literal_env" -e "$literal_url" "$@"); then
  echo "Committed database credentials (make them at run time instead):" >&2
  echo "$hits" >&2
  exit 1
fi
echo "No committed database credentials."
