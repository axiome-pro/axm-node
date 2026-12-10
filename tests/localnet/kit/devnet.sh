#!/usr/bin/env bash
# devnet.sh [fork]: a local network on the release build of v2.3.0 that stays up, for developers
# (localnet.sh devnet). `fork`: with the state of a mainnet export (FORK_EXPORT).
#   devnet.sh info                 endpoints, chain-id, test keys, example commands
#   devnet.sh status | down | up   heights; stop the nodes; start them again with their state
#   devnet.sh clean                remove the network
# The network lives in <runs>/dev, its ports begin at 31000 (PORT_BASE for others).
. "$(dirname "$0")/env.sh"
# `info` ends with how to stop the network: through this script
export LOCALNET_CMD=$KIT/devnet.sh
case ${1:-} in
"" | fork)
	[ "${1:-}" = fork ] && [ -z "$FORK_EXPORT" ] && { no_export "devnet.sh fork"; exit 1; }
	[ "${1:-}" = fork ] && [ ! -f "$FORK_EXPORT" ] && { echo "FORK_EXPORT=$FORK_EXPORT is not a file" >&2; exit 1; }
	kit_env dev || exit 1
	mkdir -p "$LOCALNET_DIR"
	printf 'BUILD=%s\nPORT_BASE=%s\nSTARTED=%s\n' "$KIT_BUILD" "$PORT_BASE" "$(date '+%F %T')" >"$LOCALNET_DIR/kit.env"
	exec "$KIT/ln.sh" dev devnet "$@"
	;;
info | up | down | status | clean) exec "$KIT/ln.sh" dev "$1" ;;
*) sed -n '2,7p' "$0"; exit 1 ;;
esac
