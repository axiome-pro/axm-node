#!/usr/bin/env bash
# build-next.sh: builds this checkout with a handler for one more upgrade (localnet.sh build-next) into
# bin/next/bin/axmd-next, for S28: the next upgrade in place of a network that runs v2.3.0. Needs Go 1.25 or later
# (`go` on PATH or GO) and a C toolchain; the build loads libwasmvm from the Go module cache. Without it the runs
# skip S28. Build it from the checkout of the release, so that only the upgrade handler differs.
. "$(dirname "$0")/env.sh"
LOCALNET_DIR=$KIT/bin/next exec "$HARNESS/localnet.sh" build-next
