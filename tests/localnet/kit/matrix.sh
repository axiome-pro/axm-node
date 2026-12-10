#!/usr/bin/env bash
# matrix.sh [run...]: starts the runs (G3 F1, and F2 when FORK_EXPORT is set, by default), JOBS (2) at a time,
# waits for them and prints the outcome. Takes one to two hours; start it under nohup or in a terminal that stays open:
#   nohup ./matrix.sh >matrix.log 2>&1 &
. "$(dirname "$0")/env.sh"
runs=("$@")
if [ ${#runs[@]} -eq 0 ]; then
	# the move through an export, as axiome-1 moves to axiome-3; G1, G2 and G4 (the upgrade in place) only by name
	runs=(F1 G3)
	[ -n "$FORK_EXPORT" ] && runs=(F2 F1 G3)
fi
alive() {
	local r p n=0
	for r in "${started[@]}"; do
		p=$(cat "$(run_dir "$r")/run.pid" 2>/dev/null)
		[ -n "$p" ] && kill -0 "$p" 2>/dev/null && n=$((n + 1))
	done
	echo $n
}
started=()
for r in "${runs[@]}"; do
	while [ "$(alive)" -ge "$JOBS" ]; do sleep 15; done
	"$KIT/run.sh" "$r" || exit 1
	started+=("$r")
done
while [ "$(alive)" -gt 0 ]; do sleep 15; done
echo "=== $(date '+%F %T') all runs ended"
"$KIT/results.sh" "${runs[@]}"
