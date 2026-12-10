#!/usr/bin/env bash
# ln.sh <run> <command> [args]: a command of the harness (../localnet.sh) on the network of one run.
#   ln.sh G3 status | ln.sh G3 scenario S36 S37 | ln.sh G3 results | ln.sh G3 down | ln.sh G3 clean | ln.sh G3 help
. "$(dirname "$0")/env.sh"
[ $# -ge 2 ] || { sed -n '2,3p' "$0"; exit 1; }
kit_env "$1" || exit 1
shift
cd "$HARNESS" && exec ./localnet.sh "$@"
