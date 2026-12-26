#!/usr/bin/env bash
# Starts the CI job's test Postgres with a password generated for this run, waits until it
# takes TCP connections, and exports TOGAVSU_TEST_DATABASE_URL for the job's later steps.
# AGENTS.md: credentials come only at runtime, never from code, tests or commits, so the
# password is made here, masked in the log and never written to the repository.
#
#   scripts/ci/start-postgres.sh [container name]
#
# POSTGRES_IMAGE names the image (default mirror.gcr.io/library/postgres:17-alpine, PRD
# section 12). It only runs tests; no Debian-based image is used anywhere.
# The superuser URL is exported: unit suites make their own scratch schema, and the
# coretest acceptance suite makes and drops its own databases and roles.
set -euo pipefail

name=${1:-claude-pdf-ci-postgres}
image=${POSTGRES_IMAGE:-mirror.gcr.io/library/postgres:17-alpine}
: "${GITHUB_ENV:?GITHUB_ENV is not set; this script runs inside a GitHub Actions job}"

# Hex only, so the password needs no escaping in the URL.
POSTGRES_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD
echo "::add-mask::$POSTGRES_PASSWORD"

# -e POSTGRES_PASSWORD with no value passes it from this environment, so it isn't on the
# docker command line. The core's install keeps modules apart with prepared transactions,
# a setting that takes a server start (it refuses an install until it's on), and the
# acceptance suite opens many connections at once.
docker run -d --name "$name" -e POSTGRES_PASSWORD -p 5432:5432 "$image" \
  postgres -c max_prepared_transactions=100 -c max_connections=200 >/dev/null

# The image's first-start setup runs a server on the Unix socket only, so a TCP check
# answers only once the real server is up. Stop if the container exits.
until docker exec "$name" pg_isready -q -h 127.0.0.1 -U postgres; do
  if [ "$(docker inspect -f '{{.State.Running}}' "$name")" != true ]; then
    echo "the test Postgres container stopped before it was ready:" >&2
    docker logs "$name" >&2 || true
    exit 1
  fi
  sleep 2
done

echo "TOGAVSU_TEST_DATABASE_URL=postgres://postgres:${POSTGRES_PASSWORD}@127.0.0.1:5432/postgres?sslmode=disable" >> "$GITHUB_ENV"
echo "Test Postgres is ready on 127.0.0.1:5432 with a password made for this run."
