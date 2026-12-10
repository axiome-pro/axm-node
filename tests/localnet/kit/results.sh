#!/usr/bin/env bash
# results.sh [run...]: the outcome of the runs since each one was started (all runs in RUNS_DIR by default).
# Exit code 1 if a run has an unexpected result. `ln.sh <run> results` prints every row.
. "$(dirname "$0")/env.sh"
runs=("$@")
if [ ${#runs[@]} -eq 0 ]; then
	for d in "$RUNS_DIR"/*/; do
		[ -f "$d/kit.env" ] && [ "$(run_variant_of "$(basename "$d")")" != DEV ] && runs+=("$(basename "$d")")
	done
fi
[ ${#runs[@]} -gt 0 ] || { echo "no runs in $RUNS_DIR"; exit 0; }
rc=0
for run in "${runs[@]}"; do
	dir=$(run_dir "$run")
	[ -f "$dir/kit.env" ] || { echo "$run: not started from the kit"; continue; }
	t=$(saved "$dir" STARTED)
	p=$(cat "$dir/run.pid" 2>/dev/null)
	if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then state=running
	elif tail -n 1 "$dir/run.log" 2>/dev/null | grep -q '^=== finished'; then state=finished
	else state=stopped; fi
	[ -f "$dir/results.tsv" ] || { printf '%-6s %-9s no results yet (build %s, started %s)\n' "$run" "$state" "$(saved "$dir" BUILD)" "$t"; continue; }
	awk -F'\t' -v t="$t" -v run="$run" -v state="$state" -v build="$(saved "$dir" BUILD)" '
		$1 >= t { n++; if ($6 == "as-expected") { if ($5 == "PASS") pass++; else fail++ } else { bad++; rows = rows sprintf("       %s %s %s (%s): %s\n", $3, $4, $5, $6, substr($7, 1, 200)) } }
		END { printf "%-6s %-9s %d results: %d PASS, %d FAIL as expected, %d UNEXPECTED (build %s, started %s)\n%s", run, state, n, pass, fail, bad, build, t, rows; exit bad > 0 }' "$dir/results.tsv" || rc=1
done
exit $rc
