#!/usr/bin/env bash
# run.sh <run>: the whole matrix of one start configuration, in the background.
#   run.sh G3                      G1..G4, F1, F2 (what each one is: README.md)
#   BUILD=glibc2.31 run.sh F1      on the other release build (default | glibc2.31; fetch.sh --build all)
#   PORT_BASE=27000 run.sh F1-b    a second run of the same kind next to the first: its own directory and ports
# The log is <runs>/<run>/run.log; results.sh shows the outcome.
. "$(dirname "$0")/env.sh"
[ $# -eq 1 ] || { sed -n '2,6p' "$0"; exit 1; }
kit_env "$1" || exit 1
[ "$KIT_VARIANT" = DEV ] && { echo "$KIT_RUN is the developer network: devnet.sh" >&2; exit 1; }
if [ -f "$LOCALNET_DIR/run.pid" ] && kill -0 "$(cat "$LOCALNET_DIR/run.pid")" 2>/dev/null; then
	echo "$KIT_RUN is running (pid $(cat "$LOCALNET_DIR/run.pid")): stop.sh $KIT_RUN first" >&2
	exit 1
fi
case $KIT_VARIANT in G4 | F2)
	[ -n "$FORK_EXPORT" ] || { no_export "$KIT_VARIANT"; exit 1; }
	[ -f "$FORK_EXPORT" ] || { echo "$KIT_VARIANT: FORK_EXPORT=$FORK_EXPORT is not a file" >&2; exit 1; }
	;;
esac
mkdir -p "$LOCALNET_DIR"
# what the run was started with, and when: ln.sh and results.sh read it
printf 'BUILD=%s\nPORT_BASE=%s\nSTARTED=%s\n' "$KIT_BUILD" "$PORT_BASE" "$(date '+%F %T')" >"$LOCALNET_DIR/kit.env"
echo "$KIT_RUN: build $KIT_BUILD, ports $PORT_BASE-$((PORT_BASE + 409)), directory $LOCALNET_DIR"
exec "$KIT/ln.sh" "$KIT_RUN" detach run "$KIT_VARIANT"
