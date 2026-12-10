#!/usr/bin/env bash
# stop.sh <run>...: stops a run that is going on and every process of its network (nodes, load, relayers).
# The directory of the run stays; `ln.sh <run> clean` removes the network, `rm -rf` of the directory everything.
. "$(dirname "$0")/env.sh"
[ $# -ge 1 ] || { sed -n '2,3p' "$0"; exit 1; }
for run in "$@"; do
	dir=$(run_dir "$run")
	[ -d "$dir" ] || { echo "$run: no directory $dir"; continue; }
	p=$(cat "$dir/run.pid" 2>/dev/null)
	# the run is the leader of its own session (setsid): the group is the matrix and the scenario in progress
	[ -n "$p" ] && kill -0 "$p" 2>/dev/null && { kill -TERM -- "-$p" 2>/dev/null; sleep 1; kill -KILL -- "-$p" 2>/dev/null; }
	"$KIT/ln.sh" "$run" down >/dev/null 2>&1
	echo "$run: stopped"
done
