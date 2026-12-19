#!/usr/bin/env bash
# Runs raio-serverd's tests inside the serverd-test image (Dockerfile target serverd-test):
# the runtime base with its real payload, as the module user, every capability dropped,
# no-new-privileges, and no network. The image sets RAIO_SERVERD_TEST_STRICT=1 and the
# payload variables, so a test whose prerequisite is missing fails here.
#
#   scripts/ci/serverd-payload-tests.sh <image>
set -euo pipefail

image=${1:?usage: serverd-payload-tests.sh <image>}

docker run --rm --name "claude-pdf-serverd-test-$$-$RANDOM" --network none --user 65532:65532 --cap-drop ALL \
  --security-opt no-new-privileges:true "$image"
