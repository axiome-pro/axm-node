# Scenarios, the load generator and the full matrix run. Sourced by localnet.sh.
# shellcheck shell=bash

# expected_result <variant> <phase> <scenario>: what the network should do, see README.md
expected_result() {
	case $3 in
	S3)
		# IAVL <= 1.1.3 with an initial height above 1: a node that restarts computes a different
		# app hash than the nodes running since InitChain, until the whole network has restarted
		case "$1/$2" in G2/A | G4/A) echo FAIL ;; *) echo PASS ;; esac
		;;
	S6 | S7 | S8)
		case "$1/$2" in
		# v2.2.1 does not put contract code into snapshots
		G1/A) echo FAIL ;;
		# started from an initial height above 1 on IAVL <= 1.1.3 (IAVL #943)
		G2/A | G2/B | G4/A | G4/B) echo FAIL ;;
		*) echo PASS ;;
		esac
		;;
	*) echo PASS ;;
	esac
}

# ---------- validators by power

# power_table: "<node> <tokens>" of the bonded validators run by local nodes, largest first
power_table() {
	local vals n pk t
	vals=$(q "$(api_node)" staking validators)
	for n in $(validators); do
		pk=$(jq -r .pub_key.value "$(node_home "$n")/config/priv_validator_key.json")
		# v2.2.1 prints amino JSON (value, numeric status), v2.3.0 proto JSON (key, enum name)
		t=$(echo "$vals" | jq -r --arg pk "$pk" '.validators[] | select((.consensus_pubkey.key // .consensus_pubkey.value) == $pk and (.status == "BOND_STATUS_BONDED" or .status == 3)) | .tokens')
		[ -n "$t" ] && echo "$n $t"
	done | sort -k2 -nr
}
total_power() { power_table | awk '{s += $2} END {print s}'; }
# smallest_validators <max share %>: the smallest validators whose combined power stays below the share
smallest_validators() {
	local total
	total=$(total_power)
	power_table | sort -k2 -n | awk -v t="$total" -v max="$1" '{ if ((s + $2) * 100 < t * max) { s += $2; print $1 } }'
}
# halting_set: the largest validators that together hold more than a third of the power
halting_set() {
	local total
	total=$(total_power)
	power_table | awk -v t="$total" '{ if (s * 3 <= t) { s += $2; print $1 } }'
}

# ---------- contract and load

setup_contract() {
	local wasm code contract
	# the hackatom of wasmd in go.mod: the same file as in wasmd v0.50.0 of v2.2.1, so it runs on both networks
	wasm=${HACKATOM:-$(test_wasm wasmd hackatom.wasm)}
	[ -f "$wasm" ] || die "hackatom.wasm not found at $wasm (run: localnet.sh build, or set HACKATOM)"
	TX_FEES="--fees 400000uaxm --gas 4000000" tx_wait user2 wasm store "$wasm" >/dev/null || die "store hackatom: $TX_JSON"
	code=$(echo "$TX_JSON" | jq -r '[.events[] | select(.type == "store_code") | .attributes[] | select(.key == "code_id") | .value][0]')
	TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait user2 wasm instantiate "$code" \
		"{\"verifier\":\"$(addr_of user2)\",\"beneficiary\":\"$(addr_of user1)\"}" --label hackatom --no-admin >/dev/null || die "instantiate: $TX_JSON"
	contract=$(echo "$TX_JSON" | jq -r '[.events[] | select(.type == "instantiate") | .attributes[] | select(.key == "_contract_address") | .value][0]')
	state_set CONTRACT "$contract"
	state_set CONTRACT_HEIGHT "$(echo "$TX_JSON" | jq -r .height)"
	state_set LOAD_VALOPER "$(q "$(api_node)" staking validators | jq -r '[.validators[] | select(.status == "BOND_STATUS_BONDED" or .status == 3)][0].operator_address')"
	say "hackatom code $code, contract $contract at height $(state_get CONTRACT_HEIGHT)"
}

contract_answers() { # contract_answers <node>
	q "$1" wasm contract-state smart "$(state_get CONTRACT)" '{"verifier":{}}' | jqe '.data.verifier' >/dev/null
}

load_loop() {
	local i=0 c valoper u2
	valoper=$(state_get LOAD_VALOPER)
	u2=$(addr_of user2)
	while :; do
		i=$((i + 1))
		c=$(state_get CONTRACT)
		tx user1 bank send user1 "$u2" 1uaxm >/dev/null 2>&1
		# a contract call in every other block: a node without the contract code diverges here
		[ -n "$c" ] && tx user2 wasm execute "$c" '{"release":{}}' --amount 1uaxm >/dev/null 2>&1
		case $((i % 10)) in
		0) tx user3 staking delegate "$valoper" 1000000uaxm >/dev/null 2>&1 ;;
		5) tx user3 staking unbond "$valoper" 1000000uaxm >/dev/null 2>&1 ;;
		esac
		sleep 2
	done
}
load_start() {
	load_stop
	spawn "$LN_DIR/load.pid" "$LN_DIR/load.log" bash "$HERE/localnet.sh" _load
	say "load started"
}
load_stop() {
	local p
	p=$(cat "$LN_DIR/load.pid" 2>/dev/null) || return 0
	kill "$p" 2>/dev/null
	rm -f "$LN_DIR/load.pid"
}

up() {
	local n
	for n in $(all_nodes); do node_start "$n"; done
	for n in $(all_nodes); do wait_synced "$n" 600 || say "$n is not synced"; done
}
down() {
	load_stop
	ibc_stop
	# shellcheck disable=SC2046
	stop_nodes $(running_nodes)
}

# finish <scenario> <start height> [allowed nodes...]: consensus, logs and jail checks after a scenario
finish() {
	local sc=$1 h0=$2 errs jailed info
	wait_blocks 5 120
	if ! info=$(check_consensus $(($(network_height) - h0 + 1))); then
		result "$sc" FAIL "app hash mismatch ($info)"
		return 1
	fi
	errs=$(log_failures)
	if [ -n "$errs" ]; then
		result "$sc" FAIL "$errs"
		return 1
	fi
	jailed=$(jailed_validators | tr '\n' ' ')
	if [ -n "$jailed" ]; then
		result "$sc" FAIL "jailed: $jailed"
		return 1
	fi
	result "$sc" PASS "$info"
}

# ---------- scenarios

# wait_rejoin <node> [timeout]: waits until a restarted node catches up; fails at once and
# prints the reason if it diverges from the network
wait_rejoin() {
	local i t=${2:-300}
	for ((i = 0; i < t; i += 2)); do
		new_log "$1" | grep -qE 'CONSENSUS FAILURE|wrong Block.Header' &&
			{ echo "$1 diverged after the restart: $(new_log "$1" | grep -m1 -oE 'wrong Block.Header.[A-Za-z]+')"; return 1; }
		wait_synced "$1" 2 && return 0
	done
	echo "$1 did not catch up in $t s"
	return 1
}

s1() { # consensus under load
	local h0
	mark_logs
	h0=$(network_height)
	wait_blocks 20 120 || { result S1 FAIL "the network does not produce blocks"; return; }
	finish S1 "$h0"
}

s2() { # rolling restarts: one validator at a time, then two together within a third of the power
	local h0 v pair err
	mark_logs
	h0=$(network_height)
	for v in $(validators); do
		node_stop "$v"
		sleep 3
		node_start "$v"
		err=$(wait_rejoin "$v") || { result S2 FAIL "$err"; return; }
	done
	read -r -a pair <<<"$(smallest_validators 33 | head -2 | tr '\n' ' ')"
	if [ ${#pair[@]} -eq 2 ]; then
		stop_nodes "${pair[@]}"
		sleep 5
		node_start "${pair[0]}"
		node_start "${pair[1]}"
		for v in "${pair[@]}"; do err=$(wait_rejoin "$v") || { result S2 FAIL "$err"; return; }; done
	fi
	finish S2 "$h0"
}

s3() { # kill -9 of a validator
	local h0 v i err
	mark_logs
	h0=$(network_height)
	v=$(smallest_validators 33 | head -1)
	node_stop "$v" KILL
	sleep 2
	node_start "$v"
	err=$(wait_rejoin "$v") || { result S3 FAIL "$err"; return; }
	for ((i = 0; i < 30; i++)); do signs "$v" && break; sleep 1; done
	signs "$v" || { result S3 FAIL "$v does not sign after kill -9"; return; }
	finish S3 "$h0"
}

s4() { # more than a third of the power stops: the network halts and resumes
	local h0 set h1 h2 v
	mark_logs
	h0=$(network_height)
	read -r -a set <<<"$(halting_set | tr '\n' ' ')"
	stop_nodes "${set[@]}"
	sleep 5
	h1=$(network_height)
	sleep 15
	h2=$(network_height)
	for v in "${set[@]}"; do node_start "$v"; done
	[ "$h2" -gt $((h1 + 1)) ] && { result S4 FAIL "the network kept going without ${set[*]} ($h1 -> $h2)"; return; }
	for v in "${set[@]}"; do wait_synced "$v" 300 || { result S4 FAIL "$v did not catch up"; return; }; done
	wait_blocks 10 180 || { result S4 FAIL "the network did not resume"; return; }
	finish S4 "$h0"
}

# resync_from <src> <dst>: copies the chain data of a stopped node to another stopped node,
# keeping the destination's priv_validator_state (what an operator does with a lost node)
resync_from() {
	local src dst
	src=$(node_home "$1")
	dst=$(node_home "$2")
	rsync -a --delete --exclude priv_validator_state.json "$src/data/" "$dst/data/"
	rsync -a --delete "$src/wasm/" "$dst/wasm/"
}

s5() { # full stop and start in reverse order; nodes that fell behind get a copy of rpc2's data
	local h0 h1 n nodes lagging=()
	mark_logs
	h0=$(network_height)
	# a node that diverged in the scenario before stands still, but right after that it is a block or two behind,
	# as any node may be: some blocks later it is behind for sure
	wait_blocks 5 60
	h1=$(network_height)
	for n in $(validators); do
		[ "$(height "$n")" -lt $((h1 - 2)) ] && lagging+=("$n")
	done
	down
	for n in "${lagging[@]}"; do
		say "$n is behind: copying the data of rpc2"
		resync_from rpc2 "$n"
	done
	# errors a diverged node logged before the stop are not this scenario's result
	mark_logs
	sleep 5
	nodes=$(all_nodes | tac)
	for n in $nodes; do
		node_start "$n"
		sleep 1
	done
	for n in $nodes; do wait_synced "$n" 600 || { result S5 FAIL "$n did not catch up after a full restart"; return; }; done
	load_start
	finish S5 "$h0"
}

# snapshot_floor: a usable snapshot must contain the contract and come after the upgrade
snapshot_floor() {
	local c u
	c=$(state_get CONTRACT_HEIGHT)
	u=$(state_get UPGRADE_HEIGHT)
	c=${c:-0}
	u=${u:-0}
	[ "$c" -gt "$u" ] && echo "$c" || echo "$u"
}

# wait_snapshot <height>: waits until rpc1 has taken a snapshot above the height
wait_snapshot() {
	local i last
	for ((i = 0; i < 600; i++)); do
		last=$(sed 's/\x1b\[[0-9;]*m//g' "$(node_home rpc1)/node.log" | grep 'completed state snapshot' | tail -1 | grep -oE 'height=[0-9]+' | cut -d= -f2)
		[ -n "$last" ] && [ "$last" -gt "$1" ] && echo "$last" && return 0
		sleep 1
	done
	return 1
}

# statesync_wait <node> <scenario>: waits for the restore and the catch-up; returns the failure
statesync_wait() {
	local i log
	for ((i = 0; i < 180; i++)); do
		log=$(new_log "$1")
		echo "$log" | grep -qE 'appHash verification failed|State sync failed' && { echo "state sync failed: $(echo "$log" | grep -m1 -oE 'appHash verification failed.*|State sync failed.*' | cut -c1-160)"; return 1; }
		# a node that restored a wrong state halts in consensus or keeps rejecting blocks in block sync
		echo "$log" | grep -qE 'CONSENSUS FAILURE|wrong Block.Header' && { echo "diverged after the restore: $(echo "$log" | grep -m1 -oE 'wrong Block.Header.[A-Za-z]+')"; return 1; }
		running "$1" || { echo "the node exited"; return 1; }
		wait_synced "$1" 5 && return 0
	done
	echo "not synced in 15 minutes"
	return 1
}

# code_checksums: the checksums of the stored codes, one per line (list-code returns at most 100 per page)
code_checksums() {
	local out key=""
	while :; do
		out=$(q "$(api_node)" wasm list-code --limit 100 ${key:+--page-key "$key"}) || return 1
		echo "$out" | jq -r '.code_infos[].data_hash | ascii_downcase'
		key=$(echo "$out" | jq -r '.pagination.next_key // empty')
		[ -z "$key" ] && break
	done
}

# missing_code_files <node>: the checksums of stored codes without a file on the node. A node may have more
# files than codes: wasmvm writes the file of a code that is then rejected (one with IBC entry points).
missing_code_files() {
	local dir c
	dir=$(node_home "$1")/wasm/state/wasm
	for c in $(code_checksums | sort -u); do
		[ -f "$dir/$c" ] || [ -f "$dir/$c.wasm" ] || echo "$c"
	done
}

# after_restore_checks <node>: contract code present, contract answers, survives contract calls
after_restore_checks() {
	local n=$1 codes missing i
	codes=$(code_checksums | sort -u | wc -l)
	missing=$(missing_code_files "$n" | wc -l)
	[ "$missing" -gt 0 ] && echo "$missing of $codes contract codes not restored" && return 1
	contract_answers "$n" || { echo "the contract does not answer"; return 1; }
	for ((i = 0; i < 40; i++)); do
		new_log "$n" | grep -qE 'CONSENSUS FAILURE|wrong Block.Header' && { echo "diverged on a contract call: $(new_log "$n" | grep -m1 -oE 'wrong Block.Header.[A-Za-z]+')"; return 1; }
		sleep 1
	done
	wait_synced "$n" 30 || { echo "fell behind after the restore"; return 1; }
	echo "$codes codes restored, the contract answers"
}

s6() { # a new node joins through state sync
	local sc=${1:-S6} h0 j=join1 h bin snap err info
	h=$(node_home $j)
	bin=$(bin_of rpc1)
	node_stop $j
	rm -rf "$h"
	init_node $j "$bin" "$(state_get CHAIN_ID)"
	cp "$(node_home rpc1)/config/genesis.json" "$h/config/"
	configure_node $j
	snap=$(wait_snapshot "$(snapshot_floor)") ||
		{ result "$sc" FAIL "no snapshot on rpc1"; return; }
	statesync_config $j true
	mark_logs
	h0=$(network_height)
	node_start $j
	err=$(statesync_wait $j) || { result "$sc" FAIL "$err (snapshot $snap)"; node_stop $j; return; }
	info=$(after_restore_checks $j) || { result "$sc" FAIL "$info (snapshot $snap)"; node_stop $j; return; }
	finish "$sc" "$h0" && say "$sc: $info"
	node_stop $j
}

s7() { # a validator wipes its data and comes back through state sync
	local sc=S7 v h h0 err info i
	v=$(smallest_validators 33 | head -1)
	h=$(node_home "$v")
	wait_snapshot "$(snapshot_floor)" >/dev/null || { result $sc FAIL "no snapshot on rpc1"; return; }
	node_stop "$v"
	rm -rf "$h.bak" && cp -a "$h" "$h.bak"
	find "$h/data" -mindepth 1 ! -name priv_validator_state.json -exec rm -rf {} +
	rm -rf "$h/wasm"
	statesync_config "$v" true
	mark_logs
	h0=$(network_height)
	node_start "$v"
	err=$(statesync_wait "$v") || info=$err
	[ -z "$info" ] && { info=$(after_restore_checks "$v") || true; }
	if [ -z "$err" ] && [ -n "$info" ] && ! echo "$info" | grep -q 'codes restored'; then err=$info; fi
	if [ -z "$err" ]; then
		for ((i = 0; i < 60; i++)); do signs "$v" && break; sleep 1; done
		signs "$v" || err="$v does not sign after the restore"
	fi
	if [ -n "$err" ]; then
		result $sc FAIL "$v: $err"
		# put the validator back as it was, so that the next scenarios have the full set
		node_stop "$v"
		rm -rf "$h" && mv "$h.bak" "$h"
		node_start "$v"
		wait_synced "$v" 600 || say "$v did not recover from the backup"
		mark_logs
		return
	fi
	statesync_config "$v" false
	rm -rf "$h.bak"
	finish $sc "$h0"
}

# stake_move_voting <delegator> <valoper>: a stake move of the pair is being voted on
stake_move_voting() {
	q "$(api_node)" staking stake-move-voting "$1" "$2" | jqe '.in_progress == true' >/dev/null
}

s9() { # software upgrade through x/vote, with an early, a stale and a late validator; s9 [name of the results]
	local sc=${1:-S9} h0 uh prop plan early stale late v n i ok smv smv_del smv_val
	mark_logs
	h0=$(network_height)
	# a stake move requested before the upgrade and still voted on after it: v2.3.0 keeps its
	# flag under another prefix, and the upgrade has to move it (S9-stake-move)
	smv_val=$(state_get LOAD_VALOPER)
	smv_del=$(addr_of user5)
	smv=set
	# user5 has no account in a fresh genesis (it gets one in S17); the load does not use it
	q "$(api_node)" auth account "$smv_del" >/dev/null ||
		tx_wait gov bank send gov "$smv_del" 100000000uaxm >/dev/null ||
		say "funding user5 failed: $(echo "$TX_JSON" | jq -c '{code, raw_log}')"
	if ! stake_move_voting "$smv_del" "$smv_val" &&
		! tx_wait user5 staking request-stake-move "$smv_val" "$(addr_of user4)" >/dev/null; then
		result $sc-stake-move FAIL "request rejected: $(echo "$TX_JSON" | jq -c '{code, raw_log}')"
		smv=
	elif ! stake_move_voting "$smv_del" "$smv_val"; then
		result $sc-stake-move FAIL "no flag after the request"
		smv=
	fi
	# the vote takes ~60 blocks, the early-binary check ~30 more
	uh=$((h0 + 200))
	prop=$LN_DIR/upgrade-proposal.json
	jq -n --arg a "$VOTE_ADDR" --arg name "$UPGRADE_NAME" --arg h "$uh" \
		'{messages: [{"@type": "/cosmos.upgrade.v1beta1.MsgSoftwareUpgrade", authority: $a, plan: {name: $name, height: $h, info: ""}}], name: "Software upgrade \($name)"}' >"$prop"
	tx_wait gov vote submit-proposal "$prop" >/dev/null || { result $sc FAIL "proposal rejected: $TX_JSON"; return; }
	for ((i = 0; i < 120; i++)); do
		plan=$(q "$(api_node)" upgrade plan | jq -r '.plan.height // empty')
		[ "$plan" = "$uh" ] && break
		sleep 2
	done
	[ "$plan" = "$uh" ] || { result $sc FAIL "no upgrade plan after the vote"; return; }
	state_set UPGRADE_HEIGHT "$uh"
	read -r -a small <<<"$(smallest_validators 33 | head -2 | tr '\n' ' ')"
	early=${small[0]}
	stale=${small[0]}
	late=${small[1]:-${small[0]}}

	# the new binary refuses to run before the upgrade height
	node_stop "$early"
	use_bin "$early" new
	mark_logs
	node_start "$early"
	for ((i = 0; i < 60; i++)); do running "$early" || break; sleep 1; done
	# v2.3.0 stops either at load (the new stores exist only after the store loader at the
	# upgrade height) or, if it got that far, in the upgrade module's pre-blocker
	if new_log "$early" | grep -qE 'BINARY UPDATED BEFORE TRIGGER|new stores should be added using StoreUpgrades'; then
		result $sc-early PASS "$early refused to start the new binary before height $uh: $(new_log "$early" | grep -m1 -oE 'BINARY UPDATED BEFORE TRIGGER|version of store [a-z]+ mismatch')"
	else
		result $sc-early FAIL "$early did not refuse the new binary before the upgrade height"
	fi
	node_stop "$early"
	use_bin "$early" old
	node_start "$early"
	wait_synced "$early" 300

	# every node halts at the upgrade height
	mark_logs
	for ((i = 0; i < 900; i++)); do
		ok=1
		for n in $(all_nodes); do new_log "$n" | grep -q "UPGRADE \"$UPGRADE_NAME\" NEEDED" || ok=0; done
		[ $ok = 1 ] && break
		sleep 1
	done
	[ $ok = 1 ] || { result $sc FAIL "not every node halted at $uh"; return; }
	load_stop
	down

	# all but the late one switch; the stale one restarts on the old binary
	for n in $(all_nodes); do
		[ "$n" = "$late" ] && continue
		[ "$n" = "$stale" ] && continue
		use_bin "$n" new
	done
	mark_logs
	for n in $(all_nodes); do [ "$n" != "$late" ] && node_start "$n"; done
	state_set PHASE B
	wait_height "$(api_node)" $((uh + 10)) 600 || { result $sc FAIL "the network did not resume after the upgrade"; return; }
	new_log val1 | grep -q "applying upgrade \"$UPGRADE_NAME\"" || new_log rpc1 | grep -q "applying upgrade" ||
		{ result $sc FAIL "no 'applying upgrade' in the logs"; return; }
	result $sc PASS "upgrade applied at $uh, the network resumed"
	if [ -n "$smv" ]; then
		if ! stake_move_voting "$smv_del" "$smv_val"; then
			result $sc-stake-move FAIL "the flag of the request made before $uh is gone"
		elif tx_wait user5 staking unbond "$smv_val" 1uaxm >/dev/null ||
			! echo "$TX_JSON" | grep -q "stake move voting is in progress"; then
			result $sc-stake-move FAIL "the flag does not block the undelegation: $(echo "$TX_JSON" | jq -c '{code, raw_log}')"
		else
			result $sc-stake-move PASS "the flag of the request made before $uh is kept and blocks the undelegation"
		fi
	fi

	# the old binary halts (or exits on the handshake replay) at the upgrade height, never past it
	if [ "$(height "$stale")" -lt "$uh" ] && new_log "$stale" | grep -q "UPGRADE \"$UPGRADE_NAME\" NEEDED"; then
		result $sc-stale PASS "$stale on the old binary stops before $uh ($(running "$stale" && echo "halted at $(height "$stale")" || echo "exited"))"
	else
		result $sc-stale FAIL "$stale on the old binary is at $(height "$stale")"
	fi
	sleep 60
	for v in "$stale" "$late"; do
		node_stop "$v"
		use_bin "$v" new
		node_start "$v"
	done
	mark_logs
	for v in "$stale" "$late"; do wait_synced "$v" 600 || { result $sc-late FAIL "$v did not catch up"; return; }; done
	load_start
	finish $sc-late "$h0"
}

s10() { # restarts right after the upgrade must not apply it or its store loader again
	local h0 n
	mark_logs
	h0=$(network_height)
	for n in $(all_nodes); do
		node_stop "$n"
		node_start "$n"
		wait_synced "$n" 300 || { result S10 FAIL "$n did not catch up"; return; }
	done
	for n in $(all_nodes); do
		new_log "$n" | grep -qE 'applying upgrade|adding a new|StoreUpgrades' && { result S10 FAIL "$n applied the upgrade again"; return; }
	done
	# the modules the upgrade added answer from their new stores
	for n in $(all_nodes); do
		[ "$(q "$n" ibc-transfer params | jq -r '(.params // .).send_enabled')" = true ] &&
			[ "$(q "$n" ratelimit list-rate-limits | jq -r '.rate_limits | type')" = array ] ||
			{ result S10 FAIL "$n: ibc transfer or the rate limits do not answer"; return; }
	done
	finish S10 "$h0"
}

s11() { # export after the upgrade and start a new network from it
	local g h0 n newchain
	g=$LN_DIR/export.json
	node_stop rpc2
	"$(bin_of rpc2)" export --home "$(node_home rpc2)" --output-document "$g" >/dev/null 2>&1 || { result S11 FAIL "export failed"; return; }
	newchain="$(state_get CHAIN_ID)-x"
	jq --arg c "$newchain" '.chain_id = $c' "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	if "$(bin_of rpc2)" genesis validate "$g" --home "$(node_home rpc2)" >/dev/null 2>&1; then
		result S11-validate PASS "export at height $(jq -r .initial_height "$g") validates"
	else
		result S11-validate FAIL "$("$(bin_of rpc2)" genesis validate "$g" --home "$(node_home rpc2)" 2>&1 | tail -1 | cut -c1-200)"
	fi
	down
	for n in $(all_nodes); do
		h=$(node_home "$n")
		find "$h/data" -mindepth 1 -delete
		echo '{"height":"0","round":0,"step":0}' >"$h/data/priv_validator_state.json"
		rm -rf "$h/wasm"
		cp "$g" "$h/config/genesis.json"
	done
	state_set CHAIN_ID "$newchain"
	state_set PHASE X
	state_set UPGRADE_HEIGHT 0
	state_set CONTRACT_HEIGHT "$(jq -r .initial_height "$g")"
	mark_logs
	h0=$(jq -r .initial_height "$g")
	up
	load_start
	wait_blocks 20 300 || { result S11 FAIL "the network from the export does not produce blocks"; return; }
	finish S11 "$h0"
}

# ---------- migration through an export (variants F1, F2)

# fork_chain_id <chain-id>: the chain-id of the network started from the export (axiome-1 -> axiome-3)
fork_chain_id() {
	case $1 in
	*-[0-9] | *-[0-9][0-9]) echo "${1%-*}-$((${1##*-} + 1))" ;;
	*) echo "$1-2" ;;
	esac
}

# halt_by_plan <scenario> <height>: an x/vote plan without a handler in any binary stops every
# node at the height
halt_by_plan() {
	local sc=$1 fh=$2 prop plan i ok n
	prop=$LN_DIR/fork-proposal.json
	jq -n --arg a "$VOTE_ADDR" --arg name "$FORK_PLAN" --arg h "$fh" \
		'{messages: [{"@type": "/cosmos.upgrade.v1beta1.MsgSoftwareUpgrade", authority: $a, plan: {name: $name, height: $h, info: "migration to v2.3.0 through an export"}}], name: "Halt for \($name)"}' >"$prop"
	tx_wait gov vote submit-proposal "$prop" >/dev/null || { result "$sc" FAIL "proposal rejected: $TX_JSON"; return 1; }
	for ((i = 0; i < 120; i++)); do
		plan=$(q "$(api_node)" upgrade plan | jq -r '.plan.height // empty')
		[ "$plan" = "$fh" ] && break
		sleep 2
	done
	[ "$plan" = "$fh" ] || { result "$sc" FAIL "no halt plan after the vote"; return 1; }
	for ((i = 0; i < 900; i++)); do
		ok=1
		for n in $(all_nodes); do new_log "$n" | grep -q "UPGRADE \"$FORK_PLAN\" NEEDED" || ok=0; done
		[ $ok = 1 ] && return 0
		sleep 1
	done
	result "$sc" FAIL "not every node halted at $fh"
	return 1
}

# migration_diff <export> <genesis>: the differences that the migration must not make
migration_diff() {
	python3 -I "$HERE/genesis_diff.py" "$1" "$2" | awk '{print $3}' | grep -vxE \
		'\.chain_id|\.genesis_time|\.app_state\.(ibc|transfer|ratelimit)|\.app_state\.bank\.denom_metadata|\.app_state\.distribution\.params\.(burn_rate|validator_commission_rate)|\.app_state\.staking\.params\.min_commission_rate|\.app_state\.staking\.validators\[\*\]\.commission|\.consensus\.params\.block\.max_gas'
}

# code_count <node>: the number of stored codes (list-code returns at most 100 per page)
code_count() {
	local out key="" total=0
	while :; do
		out=$(q "$1" wasm list-code --limit 100 ${key:+--page-key "$key"}) || return 1
		total=$((total + $(echo "$out" | jq '.code_infos | length')))
		key=$(echo "$out" | jq -r '.pagination.next_key // empty')
		[ -z "$key" ] && break
	done
	echo "$total"
}

# migrated_state_checks: what the migration must have written, read back from the new network
migrated_state_checks() {
	local n bad
	n=$(api_node)
	[ "$(q "$n" distribution params | jq -r '(.params // .).burn_rate')" = 0.300000000000000000 ] || echo "burn_rate is not 0.3"
	[ "$(q "$n" staking params | jq -r '(.params // .).min_commission_rate')" = 0.050000000000000000 ] || echo "min_commission_rate is not 0.05"
	bad=$(q "$n" staking validators | jq '[.validators[] | select(.commission.commission_rates.rate != "0.300000000000000000" or .commission.commission_rates.max_rate != "0.700000000000000000")] | length')
	[ "$bad" = 0 ] || echo "$bad validators without the 30/70% commission"
	[ "$(q "$n" ibc-transfer params | jq -r '(.params // .).send_enabled')" = true ] || echo "ibc transfer params are not set"
	[ "$(q "$n" ratelimit list-rate-limits | jq -c '.rate_limits')" = '[]' ] || echo "the rate limits are not an empty list: $(q "$n" ratelimit list-rate-limits 2>&1 | cut -c1-200)"
	[ "$(block_max_gas)" = 75000000 ] || echo "block max_gas is $(block_max_gas), not 75000000"
	[ "$(q "$n" bank denoms-metadata | jq -c '[.metadatas[] | [.base, .display, .symbol, (.denom_units | map(.exponent) | max)]]')" = '[["uaxm","axm","AXM",6],["uret","ret","RET",6]]' ] ||
		echo "the metadata of uaxm and uret: $(q "$n" bank denoms-metadata | jq -c '.metadatas' | cut -c1-200)"
	contract_answers "$n" || echo "the contract does not answer"
}

s12() { # migration through an export: halt, export on three nodes, migrate, start v2.3.0 at the next height
	local sc=S12 old=$LN_DIR/old-network h0 fh n h e g ex t0 t1 sums diff errs ih gt oldchain newchain codes
	mark_logs
	h0=$(network_height)
	fh=$((h0 + 100))
	halt_by_plan $sc "$fh" || return
	load_stop
	down

	# validators compare the genesis built from their own exports, so the exports must be identical
	sums=""
	for n in rpc1 rpc2 val1; do
		e=$LN_DIR/export-$n.json
		t0=$(date +%s)
		"$(bin_of "$n")" export --home "$(node_home "$n")" --output-document "$e" >/dev/null 2>&1 || { result $sc FAIL "export on $n failed"; return; }
		t1=$(date +%s)
		sums="$sums $(sha256sum "$e" | cut -c1-64)"
	done
	ex=$LN_DIR/export-rpc1.json
	if [ "$(echo "$sums" | tr ' ' '\n' | sort -u | grep -c .)" = 1 ]; then
		result $sc-export PASS "exports of rpc1, rpc2, val1 at height $(jq -r .initial_height "$ex") are identical ($(du -h "$ex" | cut -f1), $((t1 - t0)) s per export)"
	else
		result $sc-export FAIL "exports differ: $(python3 -I "$HERE/genesis_diff.py" "$ex" "$LN_DIR/export-rpc2.json" | head -5)"
	fi

	oldchain=$(state_get CHAIN_ID)
	newchain=$(fork_chain_id "$oldchain")
	g=$LN_DIR/genesis-fork.json
	gt=$(date -u -d "+$FORK_DELAY seconds" +%Y-%m-%dT%H:%M:%SZ)
	python3 -I "$REPO/scripts/migrate-genesis-axiome-3.py" "$ex" --genesis-time "$gt" --source-chain-id "$oldchain" \
		--chain-id "$newchain" --output "$g" 2>"$LN_DIR/migrate.log" || { result $sc FAIL "migration: $(tail -1 "$LN_DIR/migrate.log")"; return; }
	diff=$(migration_diff "$ex" "$g")
	if ! errs=$("$NEW_BIN" genesis validate "$g" 2>&1) || [ -n "$diff" ]; then
		result $sc-migrate FAIL "unexpected differences: ${diff:-none}; validate: $(echo "$errs" | tail -1)"
		return
	fi
	result $sc-migrate PASS "only the expected fields differ from the export, genesis validates ($(grep sha256 "$LN_DIR/migrate.log" | awk '{print $2}' | cut -c1-16))"

	# new homes: config and keys of the old ones, empty data; the old homes are the fallback
	rm -rf "$old"
	mkdir -p "$old"
	for n in $(all_nodes); do
		h=$(node_home "$n")
		mv "$h" "$old/$n"
		mkdir -p "$h/data"
		cp -a "$old/$n/config" "$old/$n/node_id" "$h/"
		cp "$g" "$h/config/genesis.json"
		echo '{"height":"0","round":0,"step":0}' >"$h/data/priv_validator_state.json"
		ln -sfn "$NEW_BIN" "$h/axmd"
		"$NEW_BIN" config set client chain-id "$newchain" --home "$h" >/dev/null 2>&1
	done
	ih=$(jq -r .initial_height "$g")
	state_set OLD_CHAIN_ID "$oldchain"
	state_set FORK_HEIGHT "$fh"
	state_set CHAIN_ID "$newchain"
	state_set PHASE F
	state_set UPGRADE_HEIGHT "$ih"
	state_set CONTRACT_HEIGHT "$ih"
	mark_logs
	for n in $(all_nodes); do node_start "$n"; done
	wait_height "$(api_node)" $((ih + 5)) $((FORK_DELAY + 900)) || { result $sc FAIL "the new network does not produce blocks: $(log_failures | head -2)"; return; }
	errs=""
	[ "$(status_of rpc1 | jq -r .result.sync_info.earliest_block_height)" = "$ih" ] || errs="first block is not $ih;"
	[ "$(status_of rpc1 | jq -r .result.node_info.network)" = "$newchain" ] || errs="$errs network is not $newchain;"
	for n in $(validators); do signs_within "$n" 30 || errs="$errs $n does not sign;"; done
	errs="$errs $(migrated_state_checks | tr '\n' ';')"
	codes=$(jq '.app_state.wasm.codes | length' "$ex")
	[ "$(code_count "$(api_node)")" = "$codes" ] || errs="$errs not all $codes codes are listed;"
	errs=$(echo "$errs" | sed 's/^ *//; s/ *$//')
	[ -n "$errs" ] && { result $sc FAIL "$errs"; return; }
	say "$newchain started at $ih (old network halted at $fh), $codes codes, every validator signs"
	load_start
	finish $sc "$ih"
}

s13() { # right after the start from the export: kill -9 a validator, restart another and an rpc node
	local h0 small n err i
	mark_logs
	h0=$(network_height)
	read -r -a small <<<"$(smallest_validators 33 | head -2 | tr '\n' ' ')"
	node_stop "${small[0]}" KILL
	stop_nodes "${small[1]:-${small[0]}}" rpc2
	sleep 2
	for n in "${small[@]}" rpc2; do node_start "$n"; done
	for n in "${small[@]}" rpc2; do err=$(wait_rejoin "$n") || { result S13 FAIL "$err"; return; }; done
	for n in "${small[@]}"; do
		for ((i = 0; i < 30; i++)); do signs "$n" && break; sleep 1; done
		signs "$n" || { result S13 FAIL "$n does not sign after the restart"; return; }
	done
	finish S13 "$h0"
}

s14() { # fallback: the old network resumes on v2.2.1 from the kept homes, past the halt height (and keeps running)
	local old=$LN_DIR/old-network new=$LN_DIR/new-network fh n h
	fh=$(state_get FORK_HEIGHT)
	[ -d "$old" ] || { result S14 FAIL "no old network kept (run S12 first)"; return; }
	down
	rm -rf "$new"
	mkdir -p "$new"
	for n in $(all_nodes); do
		h=$(node_home "$n")
		mv "$h" "$new/$n"
		mv "$old/$n" "$h"
		echo "--unsafe-skip-upgrades $fh" >"$h/start-flags"
	done
	state_set CHAIN_ID "$(state_get OLD_CHAIN_ID)"
	state_set PHASE R
	mark_logs
	up
	if wait_height "$(api_node)" $((fh + 10)) 600; then
		load_start
		finish S14 $((fh - 1))
	else
		result S14 FAIL "the old network did not resume past $fh: $(log_failures | head -2)"
	fi
}

# ---------- contracts across the migration (S15–S19)

CC() { python3 -I "$HERE/contract_check.py" "$@"; }

# mainnet contracts the transactions of contract_exec use when the network has them (variant F2)
MAINNET_BYA_STAKING=axm1qpn4as6yhmgrx9xnltkeptwm2yp74jalsun3yrzjw0xydwujgf2svpmmsv # BYA Staking, code 287
MAINNET_RIP_STAKING=axm1kyh3u2hmkhql90ma9tr532yzgyq9ghy0whtgm9vdxf28umvnzw7qpdd4m4 # RIP Candle Score Staking, code 294
MAINNET_NFT_MINTER=axm1usudjd3c0wep0q3ft60a8syvk9lxfk0lrhexs02az9x2w2zt3gqspzy23j  # Gas Probe minter, code 278

b64() { printf '%s' "$1" | base64 -w0; }

# contract_exec <out.jsonl>: the same contract transactions on either network, from the same state: a swap
# through the largest mainnet pool both ways, a new token of a mainnet cw20 code, staking in two mainnet staking
# contracts and an NFT of a mainnet collection minted, approved, revoked, transferred and burned. Records the code
# and the wasm events of each step and the final answers; returns 1 on the first failed step.
contract_exec() {
	local out=$1 pool tok code gov u4 u5 c st stok spool minter col price tid
	pool=$(state_get POOL)
	tok=$(state_get POOL_TOKEN)
	code=$(state_get CW20_CODE)
	gov=$(addr_of gov)
	u4=$(addr_of user4)
	u5=$(addr_of user5)
	: >"$out"
	exec_step "$out" fund gov bank send gov "$u4" 50000000uaxm || return 1
	if [ -n "$pool" ]; then
		exec_step "$out" swap-buy user4 wasm execute "$pool" \
			'{"swap":{"input_token":"Token1","input_amount":"1000000","min_output":"0"}}' --amount 1000000uaxm || return 1
		exec_step "$out" allow-pool user4 wasm execute "$tok" "{\"increase_allowance\":{\"spender\":\"$pool\",\"amount\":\"400000\"}}" || return 1
		exec_step "$out" swap-sell user4 wasm execute "$pool" \
			'{"swap":{"input_token":"Token2","input_amount":"400000","min_output":"0"}}' || return 1
		exec_query "$out" "$pool" '{"info":{}}'
		exec_query "$out" "$tok" "{\"balance\":{\"address\":\"$u4\"}}"
	fi
	if [ -n "$code" ]; then
		exec_step "$out" instantiate gov wasm instantiate "$code" \
			"{\"name\":\"Fork Check\",\"symbol\":\"FORKC\",\"decimals\":6,\"initial_balances\":[{\"address\":\"$gov\",\"amount\":\"1000000000\"}],\"mint\":{\"minter\":\"$gov\"}}" \
			--label fork-check --no-admin || return 1
		c=$(echo "$TX_JSON" | jq -r '[.events[] | select(.type == "instantiate") | .attributes[] | select(.key == "_contract_address") | .value][0]')
		state_set CW20_CONTRACT "$c"
		exec_step "$out" transfer gov wasm execute "$c" "{\"transfer\":{\"recipient\":\"$u4\",\"amount\":\"1000\"}}" || return 1
		exec_step "$out" allowance gov wasm execute "$c" "{\"increase_allowance\":{\"spender\":\"$u4\",\"amount\":\"500\"}}" || return 1
		exec_step "$out" transfer-from user4 wasm execute "$c" "{\"transfer_from\":{\"owner\":\"$gov\",\"recipient\":\"$u5\",\"amount\":\"200\"}}" || return 1
		exec_step "$out" burn gov wasm execute "$c" '{"burn":{"amount":"100"}}' || return 1
		exec_step "$out" mint gov wasm execute "$c" "{\"mint\":{\"recipient\":\"$u5\",\"amount\":\"50\"}}" || return 1
		exec_query "$out" "$c" '{"token_info":{}}'
		exec_query "$out" "$c" '{"all_accounts":{}}'
		for a in "$gov" "$u4" "$u5"; do exec_query "$out" "$c" "{\"balance\":{\"address\":\"$a\"}}"; done
		exec_query "$out" "$c" "{\"allowance\":{\"owner\":\"$gov\",\"spender\":\"$u4\"}}"
	fi
	# staking with the RIP bought above: 10% of an unstake is burned
	st=$(state_get RIP_STAKING)
	if [ -n "$st" ] && [ -n "$pool" ]; then
		exec_step "$out" rip-stake user4 wasm execute "$tok" "{\"send\":{\"contract\":\"$st\",\"amount\":\"1000000\",\"msg\":\"$(b64 '{"stake":{}}')\"}}" || return 1
		exec_step "$out" rip-unstake user4 wasm execute "$st" '{"unstake":{"amount":"400000"}}' || return 1
		exec_query "$out" "$st" "{\"staker\":{\"address\":\"$u4\"}}"
		exec_query "$out" "$st" '{"total_staked":{}}'
	fi
	# BYA staking (rewards and unbonding depend on the block time)
	st=$(state_get BYA_STAKING)
	stok=$(state_get BYA_TOKEN)
	spool=$(state_get BYA_POOL)
	if [ -n "$st" ] && [ -n "$spool" ]; then
		exec_step "$out" bya-buy user4 wasm execute "$spool" \
			'{"swap":{"input_token":"Token1","input_amount":"10000000","min_output":"0"}}' --amount 10000000uaxm || return 1
		exec_step "$out" bya-stake user4 wasm execute "$stok" "{\"send\":{\"contract\":\"$st\",\"amount\":\"300000\",\"msg\":\"$(b64 '{"stake":{}}')\"}}" || return 1
		VOLATILE="release_at" exec_step "$out" bya-request-unstake user4 wasm execute "$st" '{"request_unstake":{"amount":"100000"}}' || return 1
		VOLATILE="pending_rewards release_at seconds_remaining" exec_query "$out" "$st" "{\"staker_info\":{\"address\":\"$u4\"}}"
		exec_query "$out" "$stok" "{\"balance\":{\"address\":\"$u4\"}}"
	fi
	# an NFT of a mainnet collection: the minter picks the token and its tier at random
	minter=$(state_get NFT_MINTER)
	col=$(state_get NFT_COLLECTION)
	price=$(state_get NFT_PRICE)
	if [ -n "$minter" ] && [ -n "$col" ]; then
		VOLATILE="tiers" exec_step "$out" nft-mint user4 wasm execute "$minter" '{"mint":{}}' --amount "$price" || return 1
		tid=$(echo "$TX_JSON" | jq -r --arg c "$col" '[.events[] | select(.type == "wasm") | select(any(.attributes[]; .key == "_contract_address" and .value == $c)) | .attributes[] | select(.key == "token_id") | .value][0] // empty')
		[ -n "$tid" ] || { say "no token id in the mint"; return 1; }
		jq -nc --arg v "$tid" '{alias: "<minted token>", value: $v}' >>"$out"
		VOLATILE="extension token_uri" exec_query "$out" "$col" "{\"owner_of\":{\"token_id\":\"$tid\"}}"
		exec_step "$out" nft-approve user4 wasm execute "$col" "{\"approve\":{\"spender\":\"$u5\",\"token_id\":\"$tid\"}}" || return 1
		exec_query "$out" "$col" "{\"approvals\":{\"token_id\":\"$tid\"}}"
		exec_step "$out" nft-revoke user4 wasm execute "$col" "{\"revoke\":{\"spender\":\"$u5\",\"token_id\":\"$tid\"}}" || return 1
		exec_step "$out" nft-transfer user4 wasm execute "$col" "{\"transfer_nft\":{\"recipient\":\"$gov\",\"token_id\":\"$tid\"}}" || return 1
		exec_query "$out" "$col" "{\"tokens\":{\"owner\":\"$gov\"}}"
		exec_step "$out" nft-burn gov wasm execute "$col" "{\"burn\":{\"token_id\":\"$tid\"}}" || return 1
		exec_query "$out" "$col" '{"num_tokens":{}}'
		exec_query "$out" "$minter" '{"mintable_num_tokens":{}}'
	fi
	q "$(api_node)" bank balances "$u4" | jq -c '{step: "bank balances of user4", balances}' >>"$out"
}
# exec_step <out> <name> <key> <tx args...>: VOLATILE lists the event attributes that may differ between networks,
# STEP_FEES overrides the fee and gas
exec_step() {
	local out=$1 name=$2 rc
	shift 2
	TX_FEES=${STEP_FEES:-"--fees 300000uaxm --gas 3000000"} tx_wait "$@" >/dev/null
	rc=$?
	echo "$TX_JSON" | jq -c --arg s "$name" --arg v "${VOLATILE:-}" '{step: $s, code,
		events: [.events[]? | select(.type | test("^(wasm|instantiate|execute|reply)")) | {type, attributes: [.attributes[] | {key, value}]}],
		log: (if .code == 0 then null else .raw_log end), volatile: ($v | split(" ") | map(select(. != "")))}' >>"$out"
	[ $rc = 0 ] || say "$name failed: $(echo "$TX_JSON" | jq -r .raw_log | cut -c1-200)"
	return $rc
}
# exec_query <out> <contract> <query>: VOLATILE lists the fields of the answer that may differ
exec_query() {
	q "$(api_node)" wasm contract-state smart "$2" "$3" |
		jq -c --arg s "query $3" --arg v "${VOLATILE:-}" '{step: $s, data, volatile: ($v | split(" ") | map(select(. != "")))}' >>"$1"
}
# recorded <contract> <query>: the answer recorded in S15
recorded() {
	jq -r --arg k "$1 $2" '.[$k].answer // empty' "$LN_DIR/contracts/before-2.json"
}
# pool_of <cw20>: the uaxm pool of a token, from the answers recorded in S15
pool_of() {
	jq -r --arg t "$1" 'to_entries | map(select(.key | endswith(" {\"info\":{}}")) | {addr: (.key | split(" ")[0]), info: (.value.answer | fromjson? // {})}
		| select(.info.token1_denom.native == "uaxm" and .info.token2_denom.cw20 == $t)) | sort_by(.info.token1_reserve | tonumber) | last | .addr // empty' \
		"$LN_DIR/contracts/before-2.json"
}

s15() { # before the migration: the queries of every contract, answered twice some blocks apart
	local dir=$LN_DIR/contracts rpc h info
	rm -rf "$dir"
	mkdir -p "$dir"
	rpc=$(rpc_url "$(api_node)")
	h=$(height "$(api_node)")
	info=$(CC discover "$rpc" "$(node_home rpc1)/config/genesis.json" "$dir/queries.json" --height "$h" --extra "$(state_get CONTRACT)") ||
		{ result S15 FAIL "discovery failed"; return; }
	CC query "$rpc" "$dir/queries.json" "$dir/before-1.json" --height "$(height "$(api_node)")" >/dev/null || { result S15 FAIL "queries failed"; return; }
	wait_blocks 15 120
	CC query "$rpc" "$dir/queries.json" "$dir/before-2.json" --height "$(height "$(api_node)")" >/dev/null || { result S15 FAIL "queries failed"; return; }
	# the largest pool between uaxm and a cw20, and the most common cw20 code
	read -r pool tok <<<"$(jq -r 'to_entries | map(select(.key | endswith(" {\"info\":{}}")) | {addr: (.key | split(" ")[0]), info: (.value.answer | fromjson? // {})}
		| select(.info.token1_denom.native == "uaxm" and .info.token2_denom.cw20 != null)) | sort_by(.info.token1_reserve | tonumber) | last // empty
		| "\(.addr) \(.info.token2_denom.cw20)"' "$dir/before-2.json")"
	state_set POOL "$pool"
	state_set POOL_TOKEN "$tok"
	state_set CW20_CODE "$(jq -r 'group_by(.contract) | map(select(([.[].variant] as $v | ["token_info", "balance", "minter", "allowance"] - $v) == []))
		| map(.[0].code_id) | map(select(. != "")) | group_by(.) | max_by(length) | .[0] // empty' "$dir/queries.json")"
	# the mainnet staking contracts and NFT minter, if the network has them
	local cfg
	cfg=$(recorded "$MAINNET_RIP_STAKING" '{"config":{}}')
	state_set RIP_STAKING "$([ -n "$cfg" ] && [ "$(echo "$cfg" | jq -r .rip_cw20)" = "$tok" ] && echo "$MAINNET_RIP_STAKING")"
	cfg=$(recorded "$MAINNET_BYA_STAKING" '{"config":{}}')
	state_set BYA_STAKING "$([ -n "$cfg" ] && echo "$MAINNET_BYA_STAKING")"
	state_set BYA_TOKEN "$(echo "$cfg" | jq -r '.bya_cw20 // empty' 2>/dev/null)"
	state_set BYA_POOL "$([ -n "$(state_get BYA_TOKEN)" ] && pool_of "$(state_get BYA_TOKEN)")"
	cfg=$(recorded "$MAINNET_NFT_MINTER" '{"config":{}}')
	state_set NFT_MINTER "$([ -n "$cfg" ] && echo "$MAINNET_NFT_MINTER")"
	state_set NFT_COLLECTION "$(echo "$cfg" | jq -r '.collection // empty' 2>/dev/null)"
	state_set NFT_PRICE "$(recorded "$MAINNET_NFT_MINTER" '{"current_mint_price":{}}' | jq -r '"\(.price.amount)\(.price.denom)"' 2>/dev/null)"
	result S15 PASS "$info; pool ${pool:-none}, cw20 code $(state_get CW20_CODE), staking $(state_get RIP_STAKING | cut -c1-12) $(state_get BYA_STAKING | cut -c1-12), NFT minter $(state_get NFT_MINTER | cut -c1-12) ($(state_get NFT_PRICE))"
}

s16() { # right after the migration: every answer that does not change with the block is the same
	local dir=$LN_DIR/contracts out
	CC query "$(rpc_url "$(api_node)")" "$dir/queries.json" "$dir/after.json" --height "$(height "$(api_node)")" >/dev/null ||
		{ result S16 FAIL "queries failed"; return; }
	if out=$(CC compare "$dir/before-1.json" "$dir/before-2.json" "$dir/after.json"); then
		result S16 PASS "$(echo "$out" | head -1)"
	else
		result S16 FAIL "$(echo "$out" | head -4)"
	fi
	echo "$out" >"$dir/compare.txt"
}

s17() { # contract transactions on the new network
	local h0
	mark_logs
	h0=$(network_height)
	contract_exec "$LN_DIR/contracts/exec-new.jsonl" || { result S17 FAIL "$(tail -1 "$LN_DIR/contracts/exec-new.jsonl" | jq -r '"\(.step): \(.log)"' | cut -c1-300)"; return; }
	say "S17: $(grep -c '"code":0' "$LN_DIR/contracts/exec-new.jsonl") transactions, contract $(state_get CW20_CONTRACT)"
	finish S17 "$h0"
}

s18() { # the stored state of every contract equals the export, except the contracts contract_exec touched
	local dir=$LN_DIR/contracts ex=$LN_DIR/export-rpc1.json d touched unexpected
	node_stop rpc2
	"$(bin_of rpc2)" export --home "$(node_home rpc2)" --output-document "$dir/export-after.json" >/dev/null 2>&1 || { result S18 FAIL "export failed"; node_start rpc2; return; }
	node_start rpc2
	d=$(CC wasm-diff "$ex" "$dir/export-after.json")
	echo "$d" >"$dir/wasm-diff.txt"
	touched=$(for c in CONTRACT POOL POOL_TOKEN CW20_CONTRACT RIP_STAKING BYA_STAKING BYA_TOKEN BYA_POOL NFT_MINTER NFT_COLLECTION; do
		state_get $c
	done | grep . | paste -sd'|')
	unexpected=$(echo "$d" | grep . | grep -vE "^(state|added) +($touched)( |$)")
	wait_rejoin rpc2 >/dev/null || { result S18 FAIL "rpc2 did not catch up after the export"; return; }
	if [ -n "$unexpected" ]; then
		result S18 FAIL "$(echo "$unexpected" | head -3)"
	else
		result S18 PASS "$(jq '.app_state.wasm.contracts | length' "$dir/export-after.json") contracts; only the touched ones differ: $(echo "$d" | grep -c .)"
	fi
}

s19() { # the old network gives the same contract results as the new one, from the same state
	local dir=$LN_DIR/contracts h0
	mark_logs
	h0=$(network_height)
	contract_exec "$dir/exec-old.jsonl" || { result S19 FAIL "$(tail -1 "$dir/exec-old.jsonl" | jq -r '"\(.step): \(.log)"' | cut -c1-300)"; return; }
	if CC exec-compare "$dir/exec-new.jsonl" "$dir/exec-old.jsonl" >"$dir/exec-diff.txt"; then
		finish S19 "$h0" && say "S19: $(head -1 "$dir/exec-diff.txt")"
	else
		result S19 FAIL "$(head -3 "$dir/exec-diff.txt")"
	fi
}

# ---------- test contracts

# test_wasm <wasmvm|wasmd> <file>: a test contract of the wasmvm (CosmWasm 2.x) or wasmd module in go.mod, or of
# WASM_TESTDATA/<wasmvm|wasmd>, a copy of the two testdata directories for a machine without Go
test_wasm() {
	local mod
	[ -n "${WASM_TESTDATA:-}" ] && { echo "$WASM_TESTDATA/$1/$2"; return; }
	case $1 in
	wasmvm) mod=$(cd "$REPO" && "$GO" list -m -f '{{.Dir}}' github.com/CosmWasm/wasmvm/v2)/testdata ;;
	wasmd) mod=$(cd "$REPO" && "$GO" list -m -f '{{.Dir}}' github.com/CosmWasm/wasmd)/x/wasm/keeper/testdata ;;
	esac
	echo "$mod/$2"
}

# tx_value <event type> <attribute>: the first value of the attribute in the last transaction
tx_value() {
	echo "$TX_JSON" | jq -r --arg t "$1" --arg k "$2" '[.events[]? | select(.type == $t) | .attributes[] | select(.key == $k) | .value][0] // empty'
}

# ---------- S22: builds with and without the query gas reporting in one network

# api_config <node> <query gas limit>: REST on the api port of the node, and its query-gas-limit (0: none)
api_config() {
	python3 - "$(node_home "$1")/config/app.toml" "$(port "$1" api)" "$2" <<'PY'
import re, sys
path, port, limit = sys.argv[1:4]
s = open(path).read()
s = re.sub(r'(?m)^query-gas-limit = .*$', f'query-gas-limit = "{limit}"', s, count=1)
head, sep, rest = s.partition('\n[api]\n')
body, nxt, tail = rest.partition('\n[')
body = re.sub(r'(?m)^enable = .*$', 'enable = true', body, count=1)
body = re.sub(r'(?m)^address = .*$', f'address = "tcp://127.0.0.1:{port}"', body, count=1)
open(path, 'w').write(head + sep + body + nxt + tail)
PY
}

# s22_bin <node>: every other validator and rpc2 run MIXED_BIN, the rest NEW_BIN
s22_bin() {
	case $1 in
	rpc2) echo "$MIXED_BIN" ;;
	val*) [ $((${1#val} % 2)) = 1 ] && echo "$MIXED_BIN" || echo "$NEW_BIN" ;;
	*) echo "$NEW_BIN" ;;
	esac
}
# s22_limit <node>: a query gas limit on one node of each build, below the heavy smart query of querycheck
s22_limit() { case $1 in val2 | val3) echo "${S22_QUERY_GAS_LIMIT:-150000}" ;; *) echo 0 ;; esac; }

# s22_switch <node> <binary> <query gas limit>: restarts the node on that build and limit
s22_switch() {
	node_stop "$1"
	use_bin "$1" "$2"
	api_config "$1" "$3"
	node_start "$1"
	wait_rejoin "$1"
}

# s22_specs: the nodes for querycheck
s22_specs() {
	local n gas limited
	for n in $(all_nodes); do
		gas=0
		[ "$(bin_of "$n")" = "$(readlink -f "$NEW_BIN")" ] && gas=1
		limited=0
		[ "$(s22_limit "$n")" != 0 ] && limited=1
		printf -- '--node name=%s,rpc=%s,grpc=127.0.0.1:%s,api=%s,gas=%s,limited=%s\n' \
			"$n" "$(rpc_url "$n")" "$(port "$n" grpc)" "$(api_url "$n")" $gas $limited
	done
}

# s22_sign <account number> <sequence> <tx args...>: a transaction of user4, signed offline, in base64
s22_sign() {
	local acc=$1 seq=$2 f=$S22_DIR/tx
	shift 2
	# shellcheck disable=SC2086
	"$NEW_BIN" tx "$@" --from user4 --keyring-backend test --keyring-dir "$KEYS" --chain-id "$(state_get CHAIN_ID)" \
		--generate-only $FEES -o json >"$f.unsigned.json" 2>"$f.err" &&
		"$NEW_BIN" tx sign "$f.unsigned.json" --from user4 --offline --account-number "$acc" --sequence "$seq" \
			--keyring-backend test --keyring-dir "$KEYS" --chain-id "$(state_get CHAIN_ID)" -o json >"$f.signed.json" 2>"$f.err" &&
		"$NEW_BIN" tx encode "$f.signed.json" 2>"$f.err"
}

# s22_simulate <node> <tx>: the gas the node simulates through REST for the transaction; waits for
# a node a block behind to see the previous transaction
s22_simulate() {
	local i res
	for ((i = 0; i < 10; i++)); do
		res=$(curl -s -m 10 -X POST "$(api_url "$1")/cosmos/tx/v1beta1/simulate" -H 'Content-Type: application/json' -d "{\"tx_bytes\":\"$2\"}")
		echo "$res" | jqe .gas_info.gas_used >/dev/null 2>&1 && { echo "$res" | jq -r .gas_info.gas_used; return; }
		echo "$res" | grep -q 'sequence mismatch' || break
		sleep 1
	done
	echo "$res" | head -c 200
	return 1
}

# s22_txs <rounds> <out>: transactions of user4, a bank send and a contract call in turn; each is
# simulated on every node, broadcast through REST to the next node in turn and read back
# through REST from the node after it. The simulations need not agree on the gas: a node
# simulates on its check state, with the transactions of its mempool applied
s22_txs() {
	local rounds=$1 out=$2 nodes to c acc seq i n k tx gas sims res code hash w
	read -r -a nodes <<<"$(all_nodes | tr '\n' ' ')"
	to=$(addr_of user1)
	c=$(state_get CONTRACT)
	res=$(q "$(api_node)" auth account "$(addr_of user4)")
	acc=$(echo "$res" | jq -r '[.. | objects | select(has("account_number"))][0].account_number')
	seq=$(echo "$res" | jq -r '[.. | objects | select(has("account_number"))][0].sequence // 0')
	for ((i = 0; i < rounds; i++)); do
		if [ $((i % 2)) = 0 ]; then
			set -- bank send user4 "$to" 1uaxm
		else
			set -- wasm execute "$c" '{"user_errors_in_api_calls":{}}'
		fi
		tx=$(s22_sign "$acc" "$seq" "$@") || { echo "FAIL round $i: signing: $(head -c 200 "$S22_DIR/tx.err")"; return 1; }
		sims=""
		for n in "${nodes[@]}"; do
			gas=$(s22_simulate "$n" "$tx") || { echo "FAIL round $i: simulation on $n: $gas"; continue; }
			sims="$sims $n=$gas"
		done
		n=${nodes[$((i % ${#nodes[@]}))]}
		k=${nodes[$(((i + 1) % ${#nodes[@]}))]}
		res=$(curl -s -m 10 -X POST "$(api_url "$n")/cosmos/tx/v1beta1/txs" -H 'Content-Type: application/json' \
			-d "{\"tx_bytes\":\"$tx\",\"mode\":\"BROADCAST_MODE_SYNC\"}")
		code=$(echo "$res" | jq -r '.tx_response.code // empty')
		hash=$(echo "$res" | jq -r '.tx_response.txhash // empty')
		[ "$code" = 0 ] || { echo "FAIL round $i: broadcast through $n: $(echo "$res" | head -c 200)"; continue; }
		code=""
		for ((w = 0; w < 30; w++)); do
			res=$(curl -s -m 5 "$(api_url "$k")/cosmos/tx/v1beta1/txs/$hash")
			code=$(echo "$res" | jq -r '.tx_response.code // empty' 2>/dev/null)
			[ -n "$code" ] && break
			sleep 1
		done
		jq -nc --argjson i "$i" --arg msg "$1 $2" --arg to "$n" --arg from "$k" --arg hash "$hash" --arg code "$code" \
			--arg sim "${sims# }" --arg used "$(echo "$res" | jq -r '.tx_response.gas_used // empty' 2>/dev/null)" \
			'{round: $i, msg: $msg, broadcast_to: $to, read_from: $from, hash: $hash, code: $code, simulated: $sim, gas_used: $used}' >>"$out"
		[ "$code" = 0 ] || echo "FAIL round $i: $hash read from $k: code '$code'"
		seq=$((seq + 1))
	done
}

s22() { # builds with and without the query gas reporting in one network, under queries over abci_query, gRPC and REST
	local sc=S22 h0 h n fails qc spec=() pid mixed total
	S22_DIR=$LN_DIR/s22
	rm -rf "$S22_DIR"
	mkdir -p "$S22_DIR"
	fails=$S22_DIR/failures.txt
	: >"$fails"
	[ -x "${MIXED_BIN:-}" ] || { result $sc FAIL "MIXED_BIN, the build without the query gas reporting, is not set"; return; }
	qc=$LN_DIR/bin/querycheck
	[ -x "$qc" ] || { result $sc FAIL "$qc not found (localnet.sh build)"; return; }
	mark_logs
	h0=$(network_height)

	for n in $(all_nodes); do
		s22_switch "$n" "$(s22_bin "$n")" "$(s22_limit "$n")" >>"$fails" || echo "FAIL switching $n to $(s22_bin "$n")" >>"$fails"
	done
	read -r mixed total < <(power_table | while read -r n t; do
		[ "$(s22_bin "$n")" = "$MIXED_BIN" ] && echo "m $t" || echo "n $t"
	done | awk '$1 == "m" {m += $2} {t += $2} END {printf "%d %d\n", m, t}')
	say "S22: on MIXED_BIN $(all_nodes | while read -r n; do [ "$(s22_bin "$n")" = "$MIXED_BIN" ] && printf '%s ' "$n"; done)($((mixed * 100 / total))% of the power)"

	tx_wait gov bank send gov "$(addr_of user4)" 100000000uaxm >/dev/null || echo "FAIL funding user4: $TX_JSON" >>"$fails"
	readarray -t spec < <(s22_specs | tr ' ' '\n')
	spec+=(--addr "$(addr_of user1)" --contract "$(state_get CONTRACT)" --tx "$(echo "$TX_JSON" | jq -r .txhash)"
		--block "$(echo "$TX_JSON" | jq -r .height)")
	"$qc" load --seconds "${S22_SECONDS:-120}" --workers 8 "${spec[@]}" >"$S22_DIR/load.txt" 2>&1 &
	pid=$!
	s22_txs "${S22_ROUNDS:-20}" "$S22_DIR/txs.jsonl" >>"$fails"
	wait $pid || grep -v '^[a-z]' "$S22_DIR/load.txt" | head -20 >>"$fails"
	h=$(($(network_height) - 2))
	"$qc" compare --height "$h" "${spec[@]}" >"$S22_DIR/compare.txt" 2>&1 || grep -v '^[a-z]' "$S22_DIR/compare.txt" | head -20 >>"$fails"
	# F1, F2: the queries of every contract from S15, on a node of each build at the same height
	if [ -f "$LN_DIR/contracts/queries.json" ]; then
		for n in rpc1 rpc2; do
			CC query "$(rpc_url "$n")" "$LN_DIR/contracts/queries.json" "$S22_DIR/contracts-$n.json" --height "$h" >/dev/null ||
				echo "FAIL the contract queries failed on $n" >>"$fails"
		done
		cmp -s "$S22_DIR/contracts-rpc1.json" "$S22_DIR/contracts-rpc2.json" ||
			echo "FAIL the contracts answer differently on rpc1 and rpc2 at $h" >>"$fails"
	fi
	# wallets and registries read the staking params at the path of the Cosmos SDK; the other paths of that service
	# have no route, as before
	for n in $(all_nodes); do
		[ "$(curl -s -m 5 "$(api_url "$n")/cosmos/staking/v1beta1/params" | jq -c '.params | [.bond_denom, .unbonding_time, .historical_entries]')" = \
			"$(curl -s -m 5 "$(api_url "$n")/axiome/staking/v1beta1/params" | jq -c '.params | [.bond_denom, .unbonding_time, .historical_entries]')" ] &&
			[ "$(curl -s -m 5 "$(api_url "$n")/cosmos/staking/v1beta1/params" | jq -r .params.bond_denom)" = uaxm ] ||
			echo "FAIL $n: /cosmos/staking/v1beta1/params: $(curl -s -m 5 "$(api_url "$n")/cosmos/staking/v1beta1/params" | head -c 200)" >>"$fails"
		[ "$(curl -s -m 5 "$(api_url "$n")/cosmos/staking/v1beta1/validators" | jq -r .message)" = "Not Implemented" ] ||
			echo "FAIL $n: /cosmos/staking/v1beta1/validators answers" >>"$fails"
	done
	grep -E '^(abci|grpc|rest) ' "$S22_DIR/load.txt" | while read -r l; do say "S22 load: $l"; done

	# back to NEW_BIN without limits, node by node; REST stays on
	for n in $(all_nodes); do
		s22_switch "$n" "$NEW_BIN" 0 >>"$fails" || echo "FAIL switching $n back" >>"$fails"
	done
	[ -s "$fails" ] && { result $sc FAIL "$(head -3 "$fails" | tr '\n' ' ')"; return; }
	say "S22: $(wc -l <"$S22_DIR/txs.jsonl") transactions through REST, $(grep -c ' ok ' "$S22_DIR/compare.txt") queries agree at height $h"
	finish $sc "$h0"
}

# ---------- the day of the launch and the government (S23–S25)

# until_ok <seconds> <command...>: polls until the command succeeds
until_ok() {
	local t=$1 w
	shift
	for ((w = 0; w < t; w++)); do
		"$@" && return 0
		sleep 1
	done
	return 1
}
tx_error() { echo "$TX_JSON" | jq -c '{code, raw_log: (.raw_log | .[0:200])}' 2>/dev/null || echo "$TX_JSON" | head -c 200; }

# propose <key> <name> <file with a JSON array of messages>: a proposal of x/vote by a member of the government
propose() {
	local f=$LN_DIR/proposal.json
	jq -n --arg n "$2" --slurpfile m "$3" '{messages: $m[0], name: $n}' >"$f"
	TX_FEES="--fees 1000000uaxm --gas 10000000" tx_wait "$1" vote submit-proposal "$f" >/dev/null
}
# vote_as <key> <agree|disagree>
vote_as() { tx_wait "$1" vote vote "$2" "$1" >/dev/null; }
gov_members() { q "$(api_node)" vote government | jq -r '.members[]?'; }
proposal_name() { q "$(api_node)" vote current | jq -r '.proposal.name // empty'; }
no_proposal() { [ -z "$(proposal_name)" ]; }

# valoper_of <node>: the operator of the validator the node signs for
valoper_of() {
	local pk
	pk=$(jq -r .pub_key.value "$(node_home "$1")/config/priv_validator_key.json")
	q "$(api_node)" staking validators | jq -r --arg pk "$pk" '.validators[] | select((.consensus_pubkey.key // .consensus_pubkey.value) == $pk) | .operator_address'
}
# validator_set_size: validators of the last block, as CometBFT has them
validator_set_size() { curl -s -m 5 "$(rpc_url "$(api_node)")/validators" | jq -r .result.total; }

slashing_param() { q "$(api_node)" slashing params | jq -r --arg k "$1" '.params[$k]'; }
# set_slashing <window> <min signed> <jail seconds>: the slashing params through x/vote, the slash fractions as they are
set_slashing() {
	local m=$LN_DIR/slashing-msgs.json
	q "$(api_node)" slashing params | jq --arg a "$VOTE_ADDR" --arg w "$1" --arg s "$2" --arg j "$3s" '[{
		"@type": "/axiome.slashing.v1beta1.MsgUpdateParams", authority: $a,
		params: (.params | .signed_blocks_window = $w | .min_signed_per_window = $s | .downtime_jail_duration = $j)}]' >"$m"
	propose gov "slashing params" "$m"
}
# seconds_of <duration as the CLI prints it: 1m0s, 10m0s, 1h0m0s>
seconds_of() {
	python3 -I -c 'import re, sys
print(int(sum(float(n) * {"h": 3600, "m": 60, "s": 1}[u] for n, u in re.findall(r"([0-9.]+)([hms])", sys.argv[1]))))' "$1"
}

s23_restore() { # s23_restore <window> <min signed> <jail seconds> <nodes...>
	local w=$1 s=$2 j=$3 n
	shift 3
	for n in "$@"; do node_start "$n"; done
	set_slashing "$w" "$s" "$j" || say "S23: the slashing params are not restored: $(tx_error)"
}

s23() { # downtime under the slashing window of mainnet: validators with less than a third of the power are jailed and unjail
	local sc=S23 h0 hs hj n v i c ok early="" err heights="" total window signed jail small=()
	mark_logs
	h0=$(network_height)
	[ -n "$(addr_of val1)" ] || { result $sc FAIL "no operator keys of the validators (a fork of mainnet): run it on G1, G3 or F1"; return; }
	window=$(slashing_param signed_blocks_window)
	signed=$(slashing_param min_signed_per_window)
	jail=$(seconds_of "$(slashing_param downtime_jail_duration)")
	total=$(validator_set_size)
	read -r -a small <<<"$(smallest_validators 33 | tr '\n' ' ')"
	[ ${#small[@]} -ge 2 ] || { result $sc FAIL "fewer than two validators within a third of the power"; return; }
	# mainnet: 100 blocks, half of them signed, 10 minutes of jail (a minute here)
	set_slashing 100 0.500000000000000000 60 || { result $sc FAIL "slashing params proposal: $(tx_error)"; return; }
	s23_window() { [ "$(slashing_param signed_blocks_window)" = 100 ]; }
	until_ok 30 s23_window || { result $sc FAIL "the slashing params did not change: $(q "$(api_node)" slashing params | jq -c .params)"; return; }

	stop_nodes "${small[@]}"
	hs=$(network_height)
	s23_jailed() { [ "$(jailed_validators | grep -c .)" = "${#small[@]}" ]; }
	if ! until_ok 900 s23_jailed; then
		result $sc-jail FAIL "after $(($(network_height) - hs)) blocks jailed: $(jailed_validators | tr '\n' ' ')"
		s23_restore "$window" "$signed" "$jail" "${small[@]}"
		return
	fi
	hj=$(network_height)
	for ((i = hs; i <= hj; i++)); do
		c=$(curl -s -m 5 "$(rpc_url rpc1)/block_results?height=$i" | jq '[.result.finalize_block_events[]? | select(.type == "slash") | .attributes[] | select(.key == "jailed")] | length')
		[ "${c:-0}" -gt 0 ] && heights="$heights $c at $i,"
	done
	wait_blocks 3 120
	if [ "$(validator_set_size)" = $((total - ${#small[@]})) ]; then
		result $sc-jail PASS "${small[*]} stopped at $hs and were jailed:${heights%,}; $(validator_set_size) of $total validators are left in the set"
	else
		result $sc-jail FAIL "$(validator_set_size) validators in the set, expected $((total - ${#small[@]}))"
	fi

	# a delegator of a jailed validator still delegates to it, withdraws its rewards and undelegates
	v=$(valoper_of "${small[0]}")
	if tx_wait gov staking delegate "$v" 2000000uaxm >/dev/null && tx_wait gov distribution withdraw-rewards "$v" >/dev/null &&
		tx_wait gov staking unbond "$v" 1000000uaxm >/dev/null; then
		result $sc-delegator PASS "delegation to the jailed $v, its rewards and an undelegation"
	else
		result $sc-delegator FAIL "$(tx_error)"
	fi

	for n in "${small[@]}"; do node_start "$n"; done
	for n in "${small[@]}"; do
		err=$(wait_rejoin "$n") || { result $sc FAIL "$err"; s23_restore "$window" "$signed" "$jail"; return; }
	done
	# before the jail time is over the chain refuses; then every operator unjails its validator
	for n in "${small[@]}"; do
		ok=""
		for ((i = 0; i < 40; i++)); do
			tx_wait "$n" slashing unjail >/dev/null && { ok=1; break; }
			echo "$TX_JSON" | grep -q 'still jailed' || break
			early=1
			sleep 5
		done
		[ -n "$ok" ] || { result $sc FAIL "unjail of $n: $(tx_error)"; s23_restore "$window" "$signed" "$jail"; return; }
	done
	s23_free() { [ -z "$(jailed_validators)" ] && [ "$(validator_set_size)" = "$total" ]; }
	until_ok 60 s23_free || { result $sc FAIL "after the unjail: jailed $(jailed_validators | tr '\n' ' '), $(validator_set_size) of $total in the set"; s23_restore "$window" "$signed" "$jail"; return; }
	for n in "${small[@]}"; do
		signs_within "$n" 30 || { result $sc FAIL "$n does not sign after the unjail"; s23_restore "$window" "$signed" "$jail"; return; }
	done
	set_slashing "$window" "$signed" "$jail" || { result $sc FAIL "the slashing params are not restored: $(tx_error)"; return; }
	say "$sc: ${small[*]} unjailed${early:+ (refused while the jail time ran)} and sign, $total validators in the set"
	finish $sc "$h0"
}

# gov_change <add|remove> <key of the member> <voters...>: a proposal of gov that the voters agree to
gov_change() {
	local kind=$1 who=$2 m=$LN_DIR/gov-msgs.json k type
	shift 2
	case $kind in add) type=MsgAddGovernor ;; remove) type=MsgRemoveGovernor ;; esac
	jq -n --arg a "$VOTE_ADDR" --arg g "$(addr_of "$who")" --arg t "/axiome.vote.v1beta1.$type" '[{"@type": $t, authority: $a, governor: $g}]' >"$m"
	propose gov "$kind $who" "$m" || return 1
	for k in "$@"; do vote_as "$k" agree || return 1; done
}
poll_period() { q "$(api_node)" vote params | jq -r .params.poll_period; }
# poll_period_msgs <period> <file>: the proposals of S24 change the poll period of x/vote
poll_period_msgs() {
	q "$(api_node)" vote params | jq --arg a "$VOTE_ADDR" --argjson p "$1" \
		'[{"@type": "/axiome.vote.v1beta1.MsgUpdateParams", authority: $a, params: (.params | .poll_period = $p)}]' >"$2"
}
# s24_reset: back to the government of gov alone, whatever is left of the four
s24_reset() {
	local k others o
	until_ok 90 no_proposal
	for k in gov4 gov3 gov2; do
		gov_members | grep -qx "$(addr_of "$k")" || continue
		others=()
		for o in gov2 gov3 gov4; do gov_members | grep -qx "$(addr_of "$o")" && others+=("$o"); done
		gov_change remove "$k" "${others[@]}" || say "S24: $k is not removed from the government: $(tx_error)"
	done
	[ "$(gov_members | tr '\n' ' ')" = "$(addr_of gov) " ]
}

s24() { # a government of four: votes, a rejection, a missing vote, a stake move, and back to one member
	local sc=S24 h0 k m=$LN_DIR/s24-msgs.json p0 v history0 fail=""
	mark_logs
	h0=$(network_height)
	p0=$(poll_period)
	history0=$(q "$(api_node)" vote history --limit 1000 | jq '.history | length')
	for k in gov2 gov3 gov4; do
		[ -n "$(addr_of "$k")" ] || make_keys "$OLD_BIN" "$k"
		q "$(api_node)" auth account "$(addr_of "$k")" >/dev/null || tx_wait gov bank send gov "$(addr_of "$k")" 100000000uaxm >/dev/null ||
			{ result $sc FAIL "funding $k: $(tx_error)"; return; }
	done
	# every proposal needs the votes of all members there are
	gov_change add gov2 && gov_change add gov3 gov2 && gov_change add gov4 gov2 gov3 || fail="adding members: $(tx_error)"
	[ -z "$fail" ] && [ "$(gov_members | grep -c .)" != 4 ] && fail="the government has $(gov_members | grep -c .) members, not 4"

	if [ -z "$fail" ]; then # three agree, the proposal waits for the fourth; the fourth disagrees and it passes
		poll_period_msgs $((p0 + 1)) "$m"
		if ! { propose gov2 "three of four" "$m" && vote_as gov agree && vote_as gov3 agree; }; then
			fail="three of four: $(tx_error)"
		elif [ "$(proposal_name)" != "three of four" ] || [ "$(poll_period)" != "$p0" ]; then
			fail="with a vote missing the proposal is '$(proposal_name)' and the period $(poll_period)"
		elif vote_as gov3 disagree || ! echo "$TX_JSON" | grep -q 'already voted'; then
			fail="a second vote of a member: $(tx_error)"
		elif ! vote_as gov4 disagree || ! until_ok 20 no_proposal || [ "$(poll_period)" != $((p0 + 1)) ]; then
			fail="three of four did not pass: period $(poll_period), proposal '$(proposal_name)', $(tx_error)"
		fi
	fi
	if [ -z "$fail" ]; then # two of four: rejected
		poll_period_msgs $((p0 + 2)) "$m"
		if ! { propose gov "two of four" "$m" && vote_as gov2 agree && vote_as gov3 disagree && vote_as gov4 disagree; }; then
			fail="two of four: $(tx_error)"
		elif ! until_ok 20 no_proposal || [ "$(poll_period)" != $((p0 + 1)) ]; then
			fail="two of four: period $(poll_period), proposal '$(proposal_name)'"
		fi
	fi
	if [ -z "$fail" ]; then # three agree and the fourth does not vote: rejected when the vote period ends
		poll_period_msgs $((p0 + 3)) "$m"
		if ! { propose gov3 "a vote missing" "$m" && vote_as gov agree && vote_as gov2 agree; }; then
			fail="a vote missing: $(tx_error)"
		elif propose gov "a second proposal" "$m" || ! echo "$TX_JSON" | grep -q 'other proposal is active'; then
			fail="a second proposal while one is voted on: $(tx_error)"
		elif ! until_ok 120 no_proposal || [ "$(poll_period)" != $((p0 + 1)) ]; then
			fail="a vote missing: period $(poll_period), proposal '$(proposal_name)'"
		fi
	fi
	if [ -z "$fail" ]; then # a stake move: gov asks, the four confirm, the delegation is gov4's
		v=$(state_get LOAD_VALOPER)
		jq -n --arg a "$VOTE_ADDR" --arg d "$(addr_of gov)" --arg v "$v" --arg t "$(addr_of gov4)" '[{
			"@type": "/axiome.staking.v1beta1.MsgConfirmRequestStakeMove", authority: $a,
			delegator_address: $d, validator_address: $v, dst_delegator_address: $t}]' >"$m"
		s24_moved() {
			q "$(api_node)" staking delegation "$(addr_of gov4)" "$v" | jqe '(.delegation_response.delegation.shares // "0" | tonumber) > 0' >/dev/null &&
				! q "$(api_node)" staking delegation "$(addr_of gov)" "$v" | jqe '.delegation_response.delegation.shares' >/dev/null 2>&1 &&
				! stake_move_voting "$(addr_of gov)" "$v"
		}
		if ! { tx_wait gov4 referral register-referral "$(addr_of gov)" >/dev/null && tx_wait gov staking delegate "$v" 5000000uaxm >/dev/null &&
			tx_wait gov staking request-stake-move "$v" "$(addr_of gov4)" >/dev/null; }; then
			fail="the stake move request: $(tx_error)"
		elif ! { propose gov4 "stake move" "$m" && vote_as gov agree && vote_as gov2 agree && vote_as gov3 agree; }; then
			fail="the stake move proposal: $(tx_error)"
		elif ! until_ok 20 s24_moved; then
			fail="the stake of gov at $v did not move to gov4"
		fi
	fi

	if ! s24_reset; then
		result $sc FAIL "${fail:+$fail; }the government is left with: $(gov_members | tr '\n' ' ')"
		return
	fi
	poll_period_msgs "$p0" "$m"
	propose gov "the poll period as it was" "$m" || fail="${fail:-restoring the poll period: $(tx_error)}"
	[ -n "$fail" ] && { result $sc FAIL "$fail"; return; }
	say "$sc: $(($(q "$(api_node)" vote history --limit 1000 | jq '.history | length') - history0)) proposals of a government of four"
	finish $sc "$h0"
}

# ---------- authz grants across the migration (S25)

S25_DIR=$LN_DIR/s25
# grants_json <query args...>: the grants in one form for both versions. v2.2.1 prints an Any as amino JSON
# ({type: "wasm/MaxFundsLimit", value: {...}}), v2.3.0 as proto JSON ({"@type": "/cosmwasm.wasm.v1.MaxFundsLimit", ...})
grants_json() {
	q "$(api_node)" authz "$@" --page-limit 1000 | jq -S -c '.grants // [] | walk(
		if type == "object" and (keys == ["type", "value"]) and (.value | type == "object") then
			.value + {"@type": (.type | sub("^wasm/"; "/cosmwasm.wasm.v1.") | sub("^cosmos-sdk/"; "/cosmos.authz.v1beta1."))}
		elif type == "object" then with_entries(select(.value != null and .value != [] and .value != ""))
		else . end)'
}
# authz_exec <funds> <message>: grantee calls the contract of S25 for gov
authz_exec() {
	local n f=$S25_DIR/exec.json
	n=$(api_node)
	"$(bin_of "$n")" tx wasm execute "$(state_get AUTHZ_CONTRACT)" "$2" --amount "$1" --from "$(addr_of gov)" --generate-only \
		--chain-id "$(state_get CHAIN_ID)" --node "tcp://127.0.0.1:$(port "$n" rpc)" --fees 100000uaxm --gas 1000000 >"$f" 2>/dev/null || return 1
	TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait grantee authz exec "$f" >/dev/null
}

s25_grant() { # on the old network: a contract of gov, a grant to grantee to call it, one call
	local sc=S25-grant h0 code c g granters
	mark_logs
	h0=$(network_height)
	rm -rf "$S25_DIR"
	mkdir -p "$S25_DIR"
	# a key of its own: S17 and S19 compare the balances of the users on the two networks
	[ -n "$(addr_of grantee)" ] || make_keys "$OLD_BIN" grantee
	q "$(api_node)" auth account "$(addr_of grantee)" >/dev/null || tx_wait gov bank send gov "$(addr_of grantee)" 100000000uaxm >/dev/null ||
		{ result $sc FAIL "funding grantee: $(tx_error)"; return; }
	code=$(q "$(api_node)" wasm contract "$(state_get CONTRACT)" | jq -r .contract_info.code_id)
	TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov wasm instantiate "$code" \
		"{\"verifier\":\"$(addr_of gov)\",\"beneficiary\":\"$(addr_of grantee)\"}" --label authz --no-admin >/dev/null ||
		{ result $sc FAIL "instantiate: $(tx_error)"; return; }
	c=$(tx_value instantiate _contract_address)
	state_set AUTHZ_CONTRACT "$c"
	# as the grants of mainnet: one message key and a limit of funds
	tx_wait gov wasm grant contract "$(addr_of grantee)" execution "$c" --allow-msg-keys release --max-funds 5uaxm \
		--expiration $(($(date +%s) + 30 * 86400)) >/dev/null || { result $sc FAIL "grant: $(tx_error)"; return; }
	authz_exec 1uaxm '{"release":{}}' || { result $sc FAIL "the call under the grant: $(tx_error)"; return; }
	grants_json grants "$(addr_of gov)" "$(addr_of grantee)" >"$S25_DIR/grant.json"
	jqe 'length == 1' "$S25_DIR/grant.json" >/dev/null || { result $sc FAIL "the grant is not listed: $(cat "$S25_DIR/grant.json")"; return; }
	# the grants the state came with (a fork of mainnet)
	granters=$(jq -r '[.app_state.authz.authorization[]?.granter] | unique[]' "$(node_home rpc1)/config/genesis.json")
	echo "$granters" >"$S25_DIR/granters"
	for g in $granters; do grants_json grants-by-granter "$g" >"$S25_DIR/granter-$g.json"; done
	say "$sc: contract $c, grant of gov to grantee (4uaxm left), $(echo "$granters" | grep -c .) granters of the genesis recorded"
	finish $sc "$h0"
}

s25() { # on the new network: the grants are the same, the limit and the filter hold, the spent grant is gone
	local sc=S25 h0 g i bad=""
	[ "$(state_get PHASE)" = A ] && { s25_grant; return; }
	mark_logs
	h0=$(network_height)
	[ -s "$S25_DIR/grant.json" ] || { result $sc FAIL "no grant recorded before the move (S25 in phase A)"; return; }
	[ "$(grants_json grants "$(addr_of gov)" "$(addr_of grantee)")" = "$(cat "$S25_DIR/grant.json")" ] ||
		{ result $sc FAIL "the grant changed: $(grants_json grants "$(addr_of gov)" "$(addr_of grantee)" | cut -c1-300)"; return; }
	for g in $(cat "$S25_DIR/granters"); do
		[ "$(grants_json grants-by-granter "$g")" = "$(cat "$S25_DIR/granter-$g.json")" ] || bad="$bad $g"
	done
	[ -n "$bad" ] && { result $sc FAIL "the grants of$bad differ from the old network"; return; }

	if authz_exec 1uaxm '{"panic":{}}' || ! echo "$TX_JSON" | grep -q unauthorized; then
		result $sc FAIL "a message the filter does not name: $(tx_error)"
		return
	fi
	if authz_exec 5uaxm '{"release":{}}' || ! echo "$TX_JSON" | grep -q unauthorized; then
		result $sc FAIL "funds above what is left of the limit: $(tx_error)"
		return
	fi
	for i in 1 2 3 4; do
		authz_exec 1uaxm '{"release":{}}' || { result $sc FAIL "call $i of 4 under the grant: $(tx_error)"; return; }
	done
	[ "$(grants_json grants "$(addr_of gov)" "$(addr_of grantee)" 2>/dev/null | jq 'length' 2>/dev/null || echo 0)" = 0 ] ||
		{ result $sc FAIL "the grant is still there after its funds are spent"; return; }
	if authz_exec 1uaxm '{"release":{}}' || ! echo "$TX_JSON" | grep -q 'authorization not found'; then
		result $sc FAIL "a call after the grant is spent: $(tx_error)"
		return
	fi
	say "$sc: the grant of gov and $(grep -c . "$S25_DIR/granters") granters of the genesis are as on the old network; filter, limit and the end of the grant hold"
	finish $sc "$h0"
}

# ---------- the next upgrade in place (S28)

# log_marks <file> / since_mark <file> <node>: the logs of the nodes after a point of their own, whatever mark_logs does later
log_marks() {
	local n
	: >"$1"
	for n in $(all_nodes); do echo "$n $(stat -c %s "$(node_home "$n")/node.log" 2>/dev/null || echo 0)" >>"$1"; done
}
since_mark() {
	local m
	m=$(awk -v n="$2" '$1 == n {print $2}' "$1")
	tail -c +$((${m:-0} + 1)) "$(node_home "$2")/node.log" | sed 's/\x1b\[[0-9;]*m//g'
}

s28() { # a network on v2.3.0 upgrades in place to the next version: no module starts over, IBC keeps its state
	local sc=S28 next=${NEXT_BIN:-$LN_DIR/bin/axmd-next} phase before after marks=$LN_DIR/s28-marks n bad=""
	[ -x "$next" ] || { result $sc FAIL "no binary of the next version: run localnet.sh build-next or set NEXT_BIN"; return; }
	phase=$(state_get PHASE)
	before=$(q "$(api_node)" upgrade module-versions | jq -S -c .)
	log_marks "$marks"
	# for s9 the old binary is the one the network runs now
	OLD_BIN=$(bin_of "$(api_node)") NEW_BIN=$next UPGRADE_NAME=${NEXT_UPGRADE:-v2.3.1-test} s9 $sc
	state_set PHASE "$phase"
	tail -1 "$RESULTS" | grep -q "	$sc-late	PASS" || return
	after=$(q "$(api_node)" upgrade module-versions | jq -S -c .)
	[ "$before" = "$after" ] || bad="the module versions changed: $before -> $after;"
	# RunMigrations logs "adding a new module" for a module the version map does not know and runs its InitGenesis
	for n in $(all_nodes); do
		since_mark "$marks" "$n" | grep -q 'adding a new module' && bad="$bad $n initialized $(since_mark "$marks" "$n" | grep -m1 -o 'adding a new module: [a-z0-9-]*');"
	done
	[ "$(q "$(api_node)" ibc-transfer params | jq -r '(.params // .).send_enabled')" = true ] || bad="$bad ibc transfer params are gone;"
	contract_answers "$(api_node)" || bad="$bad the contract does not answer;"
	if [ -n "$(state_get IBC_CH_A)" ]; then
		ibc_resume && ibc_send_a 1000000 >/dev/null || bad="$bad a transfer over the channel opened before the upgrade fails: $(tx_error);"
	fi
	if [ -n "$bad" ]; then
		result $sc-state FAIL "$bad"
	else
		result $sc-state PASS "the module versions are the same, no module was initialized again$([ -n "$(state_get IBC_CH_A)" ] && echo ", the IBC channel of before the upgrade carries a transfer")"
	fi
}

# ---------- IBC with a second chain and the Go relayer (S29)

IBC_DIR=$LN_DIR/ibc
# the chain-id of the other chain: a new one for every run of S29, so that the clients of an earlier run do not match
IBC_B_CHAIN=$(state_get IBC_B)
rly() { "$RLY" --home "$IBC_DIR/rly" "$@"; }
bq() { "$(bin_of ibcb)" q "$@" --node "tcp://127.0.0.1:$(port ibcb rpc)" -o json 2>/dev/null; }
aq() { q "$(api_node)" "$@"; } # the same for this network
# btx <key> <args...>: a transaction on the other chain; TX_JSON as tx_wait
btx() {
	local key=$1 out h i
	shift
	# shellcheck disable=SC2086
	out=$("$(bin_of ibcb)" tx "$@" --from "$key" --keyring-backend test --keyring-dir "$KEYS" --chain-id "$IBC_B_CHAIN" \
		--node "tcp://127.0.0.1:$(port ibcb rpc)" -y -o json ${TX_FEES:-$FEES} 2>&1)
	h=$(echo "$out" | jq -r .txhash 2>/dev/null)
	if [ -z "$h" ] || [ "$h" = null ] || [ "$(echo "$out" | jq -r '.code // 0')" != 0 ]; then
		TX_JSON=$(echo "$out" | jq -c . 2>/dev/null || jq -n --arg l "$(echo "$out" | head -c 300)" '{code: -1, raw_log: $l}')
		return 1
	fi
	for ((i = 0; i < 30; i++)); do
		TX_JSON=$(bq tx "$h") && [ -n "$TX_JSON" ] && { [ "$(echo "$TX_JSON" | jq -r .code)" = 0 ]; return; }
		sleep 1
	done
	TX_JSON='{"code":-2,"raw_log":"not included"}'
	return 1
}
balance() { q "$(api_node)" bank balances "$1" | jq -r --arg d "$2" '[.balances[] | select(.denom == $d) | .amount][0] // "0"'; }
bbalance() { bq bank balances "$1" | jq -r --arg d "$2" '[.balances[] | select(.denom == $d) | .amount][0] // "0"'; }
# vouchers <aq|bq> <address>: the ibc/ denoms an account holds
vouchers() { "$1" bank balances "$2" | jq -r '.balances[] | select(.denom | startswith("ibc/")) | .denom'; }
client_status() { "$1" ibc client status "$2" | jq -r .status; }
# the escrow address is printed as plain text
ibc_escrow() { balance "$(q "$(api_node)" ibc-transfer escrow-address transfer "$1" | tr -d '" \n')" uaxm; }

rly_start() {
	local p
	p=$(cat "$IBC_DIR/rly.pid" 2>/dev/null)
	[ -n "$p" ] && kill -0 "$p" 2>/dev/null && return 0
	# the debug server of rly listens on :5183 unless told otherwise: the relayer of a second network would not start
	spawn "$IBC_DIR/rly.pid" "$IBC_DIR/rly.log" "$RLY" --home "$IBC_DIR/rly" start main \
		--debug-addr "127.0.0.1:$(($(port ibcb p2p) + 5))"
}
rly_stop() {
	local p
	p=$(cat "$IBC_DIR/rly.pid" 2>/dev/null) || return 0
	kill "$p" 2>/dev/null
	rm -f "$IBC_DIR/rly.pid"
}
ibc_stop() {
	rly_stop
	[ "$(type -t hermes_stop)" = function ] && hermes_stop
	[ "$(type -t osmo_stop)" = function ] && osmo_stop
	[ -d "$(node_home ibcb)" ] && node_stop ibcb
	return 0
}
# ibc_resume: the other chain and the relayer run again, after the network was down
ibc_resume() {
	node_start ibcb
	wait_height ibcb $(($(height ibcb) + 2)) 120 || return 1
	rly_start
}
# ibc_send_a <uaxm>: a transfer of gov to the other chain arrives there
ibc_send_a() {
	local v0 v
	v=$(state_get IBC_VOUCHER_B)
	v0=$(bbalance "$(addr_of bval)" "$v")
	tx_wait gov ibc-transfer transfer transfer "$(state_get IBC_CH_A)" "$(addr_of bval)" "${1}uaxm" >/dev/null || return 1
	ibc_arrived() { [ "$(bbalance "$(addr_of bval)" "$v")" = $((v0 + $1)) ]; }
	until_ok 120 ibc_arrived "$1"
}

# ibc_chain_b: one validator on the binary of the network, its own government
ibc_chain_b() {
	local bin h g c a
	bin=$(bin_of "$(api_node)")
	init_node ibcb "$bin" "$IBC_B_CHAIN"
	h=$(node_home ibcb)
	g=$h/config/genesis.json
	[ -n "$(addr_of bval)" ] || make_keys "$OLD_BIN" bval
	"$bin" genesis add-genesis-account "$(addr_of bval)" 500000000000uaxm --home "$h" >/dev/null || return 1
	"$bin" genesis add-genesis-account "$1" 1000000000uaxm --home "$h" >/dev/null || return 1
	jq --arg v "$(addr_of bval)" --arg r "$1" '
		.app_state.vote.government = [$v]
		| .app_state.vote.params.vote_period = 1
		| .app_state.staking.params.unbonding_time = "3600s"
		| .app_state.slashing.params.signed_blocks_window = "10000"
		| .app_state.referral.top_level_accounts = [{address: $v, status: "STATUS_NEW"}, {address: $r, status: "STATUS_NEW"}]
	' "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	"$bin" genesis gentx bval 100000000000uaxm --home "$h" --keyring-backend test --keyring-dir "$KEYS" --chain-id "$IBC_B_CHAIN" \
		--moniker ibcb >/dev/null 2>&1 || return 1
	"$bin" genesis collect-gentxs --home "$h" >/dev/null 2>&1 || return 1
	c=$h/config/config.toml
	a=$h/config/app.toml
	sed -i \
		-e "s#^proxy_app = .*#proxy_app = \"tcp://127.0.0.1:$(port ibcb proxy)\"#" \
		-e "s#^laddr = \"tcp://127.0.0.1:26657\"#laddr = \"tcp://127.0.0.1:$(port ibcb rpc)\"#" \
		-e "s#^laddr = \"tcp://0.0.0.0:26656\"#laddr = \"tcp://127.0.0.1:$(port ibcb p2p)\"#" \
		-e "s#^pprof_laddr = .*#pprof_laddr = \"\"#" \
		-e "s#^pex = .*#pex = false#" \
		-e "s#^timeout_commit = .*#timeout_commit = \"1s\"#" "$c"
	sed -i \
		-e "s#^minimum-gas-prices = .*#minimum-gas-prices = \"0uaxm\"#" \
		-e "s#^address = \"localhost:9090\"#address = \"localhost:$(port ibcb grpc)\"#" "$a"
	node_start ibcb
	wait_height ibcb 3 120
}

# rly_chain <name> <chain-id> <rpc url>
rly_chain() {
	jq -n --arg c "$2" --arg r "$3" '{type: "cosmos", value: {key: "relayer", "chain-id": $c, "rpc-addr": $r, "account-prefix": "axm",
		"keyring-backend": "test", "gas-adjustment": 1.5, "gas-prices": "0uaxm", "min-gas-amount": 0, debug: false, timeout: "20s",
		"output-format": "json", "sign-mode": "direct", "coin-type": 546}}' >"$IBC_DIR/$1.json"
	rly chains add --file "$IBC_DIR/$1.json" "$1" >/dev/null 2>&1
}
# path_client <path> <src|dst>
path_client() { rly paths show "$1" --json 2>/dev/null | jq -r --arg s "$2" '.chains[$s]["client-id"]'; }
# recover_msgs <subject> <substitute> <file>
recover_msgs() {
	jq -n --arg a "$VOTE_ADDR" --arg s "$1" --arg t "$2" \
		'[{"@type": "/ibc.core.client.v1.MsgRecoverClient", subject_client_id: $s, substitute_client_id: $t, signer: $a}]' >"$3"
}
# bpropose <name> <file>: a proposal of the government of the other chain
bpropose() {
	local f=$LN_DIR/proposal-b.json
	jq -n --arg n "$1" --slurpfile m "$2" '{messages: $m[0], name: $n}' >"$f"
	TX_FEES="--fees 1000000uaxm --gas 10000000" btx bval vote submit-proposal "$f"
}

# rate_limit <channel> <denom>: the limit of x/ratelimit as the node reports it; flow_of ... <field>: a field of its flow
rate_limit() { q "$(api_node)" ratelimit rate-limit "$1" --denom "$2" | jq -c '.rate_limit // .'; }
flow_of() { rate_limit "$1" "$2" | jq -r --arg k "$3" '.flow[$k] // empty'; }
# limit_msg <denom> <channel> <send %> <recv %> <hours> <file>
limit_msg() {
	jq -n --arg a "$VOTE_ADDR" --arg d "$1" --arg c "$2" --arg s "$3" --arg r "$4" --arg h "$5" \
		'[{"@type": "/ratelimit.v1.MsgAddRateLimit", authority: $a, denom: $d, channel_or_client_id: $c,
			max_percent_send: $s, max_percent_recv: $r, duration_hours: $h}]' >"$6"
}
# besc <channel there>: what the escrow of the channel holds on the other chain
besc() { bbalance "$(bq ibc-transfer escrow-address transfer "$1" | tr -d '" \n')" uaxm; }

# s29_limit <channel here> <channel there> <voucher here> <gov> <bval> <file>: the limits of transfers. The government
# limits the token of the other chain on the channel to 10% of its supply here in each direction, then uaxm as the
# Cosmos Hub limits its token: 1% of the supply out and in through a channel in 24 hours.
s29_limit() {
	local sc=S29-limit ch_a=$1 ch_b=$2 va=$3 gov=$4 bv=$5 m=$6 supply cap part bal e0 over
	supply=$(aq bank total-supply-of "$va" | jq -r '.amount.amount')
	cap=$((supply / 10))
	part=$((cap / 2 + 1))
	over=$((cap + part + 1))
	limit_msg "$va" "$ch_a" 10 10 24 "$m"
	propose gov "limit $va on $ch_a" "$m" || { result $sc FAIL "proposal: $(tx_error)"; return; }
	s29_limited() { [ "$(flow_of "$ch_a" "$va" channel_value)" = "$supply" ]; }
	until_ok 30 s29_limited || { result $sc FAIL "no limit after the proposal: $(rate_limit "$ch_a" "$va" | cut -c1-200)"; return; }

	# more than half of the quota leaves; the same amount again would be more than 10% of the supply
	bal=$(balance "$gov" "$va")
	e0=$(besc "$ch_b")
	tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" "$part$va" >/dev/null || { result $sc FAIL "a transfer within the limit: $(tx_error)"; return; }
	[ "$(flow_of "$ch_a" "$va" outflow)" = "$part" ] || { result $sc FAIL "outflow $(flow_of "$ch_a" "$va" outflow) after a transfer of $part"; return; }
	if tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" "$part$va" >/dev/null; then
		result $sc FAIL "a transfer over the limit passed"
		return
	fi
	echo "$TX_JSON" | jqe '.codespace == "ratelimit" and .code == 4' >/dev/null || { result $sc FAIL "refused, but not by the limit: $(tx_error)"; return; }
	[ "$(balance "$gov" "$va")" = $((bal - part)) ] && [ "$(flow_of "$ch_a" "$va" outflow)" = "$part" ] ||
		{ result $sc FAIL "the refused transfer changed the balance or the flow"; return; }
	s29_returned() { [ "$(besc "$ch_b")" = $((e0 - part)) ]; }
	until_ok 120 s29_returned || { result $sc FAIL "the transfer within the limit did not arrive on the other chain"; return; }

	# the other direction: a packet that would bring more than 10% in gets an error acknowledgement and is refunded there
	btx bval ibc-transfer transfer transfer "$ch_b" "$gov" "${over}uaxm" || { result $sc FAIL "transfer from the other chain: $(tx_error)"; return; }
	until_ok 120 s29_returned || { result $sc FAIL "a transfer over the limit was not refunded on the other chain: escrow $(besc "$ch_b"), expected $((e0 - part))"; return; }
	[ "$(balance "$gov" "$va")" = $((bal - part)) ] && [ "$(flow_of "$ch_a" "$va" inflow)" = 0 ] ||
		{ result $sc FAIL "a transfer over the limit arrived: balance $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow)"; return; }
	btx bval ibc-transfer transfer transfer "$ch_b" "$gov" "${part}uaxm" || { result $sc FAIL "transfer from the other chain: $(tx_error)"; return; }
	s29_inflow() { [ "$(balance "$gov" "$va")" = "$bal" ] && [ "$(flow_of "$ch_a" "$va" inflow)" = "$part" ]; }
	until_ok 120 s29_inflow || { result $sc FAIL "a transfer within the limit did not arrive: balance $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow)"; return; }

	# uaxm with the numbers of the Cosmos Hub; the steps after this one run under this limit
	limit_msg uaxm "$ch_a" 1 1 24 "$m"
	propose gov "limit uaxm on $ch_a" "$m" || { result $sc FAIL "proposal for uaxm: $(tx_error)"; return; }
	s29_uaxm() { [ "$(rate_limit "$ch_a" uaxm | jq -r '.quota | "\(.max_percent_send)/\(.max_percent_recv)/\(.duration_hours)"')" = 1/1/24 ]; }
	until_ok 30 s29_uaxm || { result $sc FAIL "no limit of uaxm after the proposal"; return; }
	# to another account of the other chain: the steps after this one count the vouchers of bval
	tx_wait gov ibc-transfer transfer transfer "$ch_a" "$gov" 1000000uaxm >/dev/null || { result $sc FAIL "a transfer of uaxm under its limit: $(tx_error)"; return; }
	[ "$(flow_of "$ch_a" uaxm outflow)" = 1000000 ] || { result $sc FAIL "outflow of uaxm $(flow_of "$ch_a" uaxm outflow) after a transfer of 1 AXM"; return; }
	result $sc PASS "$va limited to 10% of its supply ($cap) on $ch_a: $part left, the same again was refused (ratelimit 4), $over from the other chain was refunded there, $part arrived; uaxm limited to 1%/1%/24h of $(flow_of "$ch_a" uaxm channel_value), 1 AXM counted"
}

# quota_of <channel> <denom>: send %/recv %/hours of a rate limit, empty if there is none
quota_of() { rate_limit "$1" "$2" | jq -r '.quota | "\(.max_percent_send)/\(.max_percent_recv)/\(.duration_hours)"' 2>/dev/null; }

# s29_vote <channel here> <voucher here> <file>: a government of two changes the limit S29-limit left on the voucher
# (10/10/24). A limit changes with the last vote if both agree; a proposal that waits for a vote or is voted down
# changes nothing.
s29_vote() {
	local sc=S29-vote ch=$1 va=$2 m=$3 a=$VOTE_ADDR fail=""
	[ "$(quota_of "$ch" "$va")" = 10/10/24 ] || { result $sc FAIL "no 10/10/24 limit of $va on $ch to vote on"; return; }
	[ -n "$(addr_of gov2)" ] || make_keys "$OLD_BIN" gov2
	q "$(api_node)" auth account "$(addr_of gov2)" >/dev/null || tx_wait gov bank send gov "$(addr_of gov2)" 100000000uaxm >/dev/null ||
		{ result $sc FAIL "funding gov2: $(tx_error)"; return; }
	until_ok 90 no_proposal
	gov_change add gov2 && [ "$(gov_members | grep -c .)" = 2 ] || { result $sc FAIL "a government of two: $(tx_error)"; s24_reset; return; }
	s29_quota() { [ "$(quota_of "$ch" "$va")" = "$1" ]; }

	# a change: the quota is the old one until the second member votes, then the new one, and the flow starts again
	jq -n --arg a "$a" --arg d "$va" --arg c "$ch" '[{"@type": "/ratelimit.v1.MsgUpdateRateLimit", authority: $a, denom: $d,
		channel_or_client_id: $c, max_percent_send: "20", max_percent_recv: "15", duration_hours: "12"}]' >"$m"
	if ! propose gov "raise the limit of $va" "$m"; then
		fail="proposal to change the limit: $(tx_error)"
	elif [ "$(quota_of "$ch" "$va")" != 10/10/24 ] || [ "$(flow_of "$ch" "$va" outflow)" = 0 ]; then
		fail="the limit changed with one vote of two: $(rate_limit "$ch" "$va" | cut -c1-200)"
	elif ! vote_as gov2 agree || ! until_ok 20 s29_quota 20/15/12; then
		fail="after both votes the quota is $(quota_of "$ch" "$va"), not 20/15/12: $(tx_error)"
	elif [ "$(flow_of "$ch" "$va" outflow)" != 0 ] || [ "$(flow_of "$ch" "$va" inflow)" != 0 ]; then
		fail="the flow was not reset by the change: $(rate_limit "$ch" "$va" | jq -c .flow)"
	fi
	# a removal that one of the two votes down: the limit stays
	if [ -z "$fail" ]; then
		jq -n --arg a "$a" --arg d "$va" --arg c "$ch" \
			'[{"@type": "/ratelimit.v1.MsgRemoveRateLimit", authority: $a, denom: $d, channel_or_client_id: $c}]' >"$m"
		if ! { propose gov2 "remove the limit of $va" "$m" && vote_as gov disagree && until_ok 20 no_proposal; }; then
			fail="a proposal voted down: $(tx_error)"
		elif [ "$(quota_of "$ch" "$va")" != 20/15/12 ]; then
			fail="the limit is $(quota_of "$ch" "$va") after a removal that was voted down"
		fi
	fi
	# a reset of the flow, agreed
	if [ -z "$fail" ]; then
		jq -n --arg a "$a" --arg d "$va" --arg c "$ch" \
			'[{"@type": "/ratelimit.v1.MsgResetRateLimit", authority: $a, denom: $d, channel_or_client_id: $c}]' >"$m"
		s29_flow0() { [ "$(flow_of "$ch" "$va" outflow)" = 0 ]; }
		if ! tx_wait gov ibc-transfer transfer transfer "$ch" "$(addr_of gov)" "1000$va" >/dev/null || [ "$(flow_of "$ch" "$va" outflow)" != 1000 ]; then
			fail="a transfer under the new limit: $(tx_error), outflow $(flow_of "$ch" "$va" outflow)"
		elif ! { propose gov "reset the flow of $va" "$m" && [ "$(flow_of "$ch" "$va" outflow)" = 1000 ] && vote_as gov2 agree && until_ok 20 s29_flow0; }; then
			fail="a reset by vote: outflow $(flow_of "$ch" "$va" outflow); $(tx_error)"
		fi
	fi
	s24_reset || fail="${fail:+$fail; }the government is left with: $(gov_members | tr '\n' ' ')"
	if [ -n "$fail" ]; then
		result $sc FAIL "$fail"
	else
		result $sc PASS "a government of two: the limit of $va went 10/10/24 -> 20/15/12 with the second vote and its flow started again; a removal voted down changed nothing; a reset of the flow passed"
	fi
}

s29() { # IBC with a second chain: transfers both ways, a fee paid in a voucher, limits, a packet that times out, an expired client
	local sc=S29 h0 a b ra rb gov bv ch_a ch_b vb va esc bal supply m=$LN_DIR/ibc-msgs.json ca cb sa sb fail="" out
	mark_logs
	h0=$(network_height)
	[ -x "${RLY:-}" ] || { result $sc FAIL "set RLY to the Go relayer (rly v2.5.2 or later, with ibc-go v10)"; return; }
	a=$(state_get CHAIN_ID)
	IBC_B_CHAIN=axm-ibc-b$(($(state_get IBC_RUN) + 1))
	state_set IBC_RUN "${IBC_B_CHAIN#axm-ibc-b}"
	state_set IBC_B "$IBC_B_CHAIN"
	b=$IBC_B_CHAIN
	gov=$(addr_of gov)
	ibc_stop
	rm -rf "$IBC_DIR"
	mkdir -p "$IBC_DIR"
	rly config init >/dev/null 2>&1
	rly_chain a "$a" "$(rpc_url rpc1)" && rly_chain b "$b" "http://127.0.0.1:$(port ibcb rpc)" || { result $sc FAIL "relayer configuration"; return; }
	ra=$(rly keys add a relayer 2>/dev/null | jq -r .address)
	rb=$(rly keys add b relayer 2>/dev/null | jq -r .address)
	[ -n "$ra" ] && [ -n "$rb" ] || { result $sc FAIL "relayer keys"; return; }
	ibc_chain_b "$rb" || { result $sc FAIL "the other chain does not start: $(tail -2 "$(node_home ibcb)/node.log" | cut -c1-200)"; return; }
	bv=$(addr_of bval)
	tx_wait gov bank send gov "$ra" 1000000000uaxm >/dev/null || { result $sc FAIL "funding the relayer: $(tx_error)"; return; }

	# clients, a connection and a transfer channel
	rly paths new "$a" "$b" main >/dev/null 2>&1
	rly tx link main --override >"$IBC_DIR/link.log" 2>&1 || { result $sc-link FAIL "$(tail -1 "$IBC_DIR/link.log" | cut -c1-300)"; return; }
	ch_a=$(q "$(api_node)" ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")][-1].channel_id // empty')
	ch_b=$(bq ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")][-1].channel_id // empty')
	[ -n "$ch_a" ] && [ -n "$ch_b" ] || { result $sc-link FAIL "no open channel: '$ch_a' '$ch_b'"; return; }
	state_set IBC_CH_A "$ch_a"
	state_set IBC_CH_B "$ch_b"
	result $sc-link PASS "clients $(path_client main src) and $(path_client main dst), channels $ch_a and $ch_b"
	rly_start

	# there and back: the escrow of the channel holds what is on the other chain
	esc=$(ibc_escrow "$ch_a")
	tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 5000000uaxm >/dev/null || fail="transfer to the other chain: $(tx_error)"
	s29_voucher() { vb=$(vouchers bq "$bv" | head -1); [ -n "$vb" ] && [ "$(bbalance "$bv" "$vb")" = 5000000 ]; }
	[ -z "$fail" ] && { until_ok 120 s29_voucher || fail="the transfer did not arrive on the other chain"; }
	state_set IBC_VOUCHER_B "$vb"
	if [ -z "$fail" ]; then
		btx bval ibc-transfer transfer transfer "$ch_b" "$gov" "2000000$vb" || fail="transfer back: $(tx_error)"
		s29_back() { [ "$(ibc_escrow "$ch_a")" = $((esc + 3000000)) ] && [ "$(bbalance "$bv" "$vb")" = 3000000 ]; }
		[ -z "$fail" ] && { until_ok 120 s29_back || fail="after 5 there and 2 back the escrow holds $(($(ibc_escrow "$ch_a") - esc)), the other chain $(bbalance "$bv" "$vb")"; }
	fi
	# the token of the other chain here
	if [ -z "$fail" ]; then
		btx bval ibc-transfer transfer transfer "$ch_b" "$gov" 10000000uaxm || fail="transfer of the other chain's token: $(tx_error)"
		s29_foreign() { va=$(vouchers aq "$gov" | head -1); [ -n "$va" ] && [ "$(balance "$gov" "$va")" = 10000000 ]; }
		[ -z "$fail" ] && { until_ok 120 s29_foreign || fail="the token of the other chain did not arrive"; }
	fi
	[ -n "$fail" ] && { result $sc-transfer FAIL "$fail"; return; }
	result $sc-transfer PASS "5 AXM there (voucher $vb), 2 back, escrow +3 AXM; 10 AXM of the other chain here as $va"

	# a fee in the voucher: 30% of it is burned, the rest goes to the validators, as with uaxm
	# gov delegates first, so that it has rewards of the block that distributes the fee
	supply=$(q "$(api_node)" bank total-supply-of "$va" | jq -r '.amount.amount')
	if ! { tx_wait gov staking delegate "$(state_get LOAD_VALOPER)" 1000000uaxm >/dev/null &&
		TX_FEES="--fees 100000$va --gas 300000" tx_wait gov bank send gov "$bv" 1uaxm >/dev/null; }; then
		result $sc-fee FAIL "a transaction with its fee in the voucher: $(tx_error)"
	else
		wait_blocks 3 60
		s29_burned() { [ "$(q "$(api_node)" bank total-supply-of "$va" | jq -r '.amount.amount')" = $((supply - 30000)) ]; }
		if until_ok 30 s29_burned && TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov distribution withdraw-rewards "$(state_get LOAD_VALOPER)" >/dev/null; then
			result $sc-fee PASS "fee of 100000 $va: 30000 burned, supply $((supply - 30000)); rewards withdraw"
		else
			result $sc-fee FAIL "supply of the voucher $supply -> $(q "$(api_node)" bank total-supply-of "$va" | jq -r '.amount.amount'); $(tx_error)"
		fi
	fi

	s29_limit "$ch_a" "$ch_b" "$va" "$gov" "$bv" "$m"
	s29_vote "$ch_a" "$va" "$m"

	# a packet nobody relays in time comes back to the sender, and to the limit of the channel
	rly_stop
	esc=$(ibc_escrow "$ch_a")
	bal=$(balance "$gov" uaxm)
	out=$(flow_of "$ch_a" uaxm outflow)
	if ! TX_FEES="--fees 30000uaxm --gas 300000" tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 1000000uaxm \
		--packet-timeout-timestamp 30000000000 --packet-timeout-height 0-0 >/dev/null; then
		result $sc-timeout FAIL "transfer with a timeout: $(tx_error)"
	elif [ "$(ibc_escrow "$ch_a")" != $((esc + 1000000)) ]; then
		result $sc-timeout FAIL "the escrow did not take the transfer"
	else
		sleep 45
		rly_start
		s29_refunded() { [ "$(ibc_escrow "$ch_a")" = "$esc" ] && [ "$(balance "$gov" uaxm)" = $((bal - 30000)) ] && [ "$(flow_of "$ch_a" uaxm outflow)" = "$out" ]; }
		if until_ok 180 s29_refunded && [ "$(bbalance "$bv" "$vb")" = 3000000 ]; then
			result $sc-timeout PASS "1 AXM sent with a 30 s timeout while the relayer was down: refunded, the sender paid the fee only"
		else
			result $sc-timeout FAIL "escrow $(($(ibc_escrow "$ch_a") - esc)), sender $(($(balance "$gov" uaxm) - bal)), other chain $(bbalance "$bv" "$vb"), outflow $(flow_of "$ch_a" uaxm outflow) (was ${out:-none})"
		fi
	fi

	# a channel on clients that expire; the governments of both chains put new clients in their place
	rly paths new "$a" "$b" short >/dev/null 2>&1
	rly paths new "$a" "$b" sub >/dev/null 2>&1
	if ! rly tx link short --client-tp 90s --override >"$IBC_DIR/link-short.log" 2>&1; then
		result $sc-recover FAIL "link on short-lived clients: $(tail -1 "$IBC_DIR/link-short.log" | cut -c1-300)"
	else
		ca=$(path_client short src)
		cb=$(path_client short dst)
		ch_a=$(q "$(api_node)" ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")][-1].channel_id')
		s29_expired() { [ "$(client_status aq "$ca")" = Expired ] && [ "$(client_status bq "$cb")" = Expired ]; }
		s29_active() { [ "$(client_status aq "$ca")" = Active ] && [ "$(client_status bq "$cb")" = Active ]; }
		if ! until_ok 240 s29_expired; then
			fail="the clients $ca and $cb did not expire: $(client_status aq "$ca") $(client_status bq "$cb")"
		elif tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 1000000uaxm >/dev/null; then
			fail="a transfer over the channel of an expired client passed"
		elif ! rly tx clients sub --client-tp 30m --override >"$IBC_DIR/clients-sub.log" 2>&1; then
			fail="new clients: $(tail -1 "$IBC_DIR/clients-sub.log" | cut -c1-200)"
		else
			sa=$(path_client sub src)
			sb=$(path_client sub dst)
			recover_msgs "$ca" "$sa" "$m"
			propose gov "recover $ca" "$m" || fail="proposal here: $(tx_error)"
			recover_msgs "$cb" "$sb" "$m"
			[ -z "$fail" ] && { bpropose "recover $cb" "$m" || fail="proposal on the other chain: $(tx_error)"; }
			[ -z "$fail" ] && { until_ok 60 s29_active || fail="after the proposals the clients are $(client_status aq "$ca") and $(client_status bq "$cb")"; }
			if [ -z "$fail" ]; then
				tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 1000000uaxm >/dev/null || fail="transfer after the recovery: $(tx_error)"
				rly tx flush short "$ch_a" >"$IBC_DIR/flush-short.log" 2>&1
				s29_second() { [ "$(vouchers bq "$bv" | grep -c .)" = 2 ]; }
				[ -z "$fail" ] && { until_ok 60 s29_second || { rly tx flush short "$ch_a" >>"$IBC_DIR/flush-short.log" 2>&1; until_ok 60 s29_second; } ||
					fail="the transfer over the recovered clients did not arrive"; }
			fi
		fi
		if [ -n "$fail" ]; then
			result $sc-recover FAIL "$fail"
		else
			result $sc-recover PASS "clients $ca and $cb expired, a transfer was refused; x/vote of both chains recovered them from $sa and $sb, the transfer arrived"
		fi
	fi
	finish $sc "$h0"
}

# ---------- what a validator operator does through the CLI (S30)

commission_rate() { q "$(api_node)" staking validator "$1" | jq -r '(.validator // .).commission.commission_rates.rate'; }

s30() { # commission, its withdrawal, a redelegation, a cancelled undelegation, a new validator and its exit
	local sc=S30 h0 n=val1 v v2 rate new gov bal h f=$LN_DIR/s30-validator.json total min fail=""
	mark_logs
	h0=$(network_height)
	[ -n "$(addr_of val1)" ] || { result $sc FAIL "no operator keys of the validators (a fork of mainnet): run it on G1, G3 or F1"; return; }
	v=$(valoper_of val1)
	v2=$(valoper_of val2)
	gov=$(addr_of gov)

	# the rate rises by at most max_change_rate, once in 24 hours
	rate=$(commission_rate "$v")
	new=$(python3 -I -c 'import decimal, sys; print(format(decimal.Decimal(sys.argv[1]) + decimal.Decimal("0.01"), ".18f"))' "$rate")
	if tx_wait $n staking edit-validator --commission-rate "$new" >/dev/null; then
		if [ "$(commission_rate "$v")" != "$new" ]; then
			result $sc-commission FAIL "the rate is $(commission_rate "$v") after a change to $new"
		elif tx_wait $n staking edit-validator --commission-rate "$rate" >/dev/null || ! echo "$TX_JSON" | grep -q 'more than once in 24h'; then
			result $sc-commission FAIL "a second change the same day: $(tx_error)"
		else
			result $sc-commission PASS "$rate -> $new; a second change the same day is refused"
		fi
	elif echo "$TX_JSON" | grep -q 'more than once in 24h'; then
		result $sc-commission PASS "refused: the rate was set less than 24 hours ago (at the start of the network)"
	else
		result $sc-commission FAIL "edit-validator --commission-rate $new: $(tx_error)"
	fi
	tx_wait $n staking edit-validator --details "edited in S30" >/dev/null &&
		[ "$(q "$(api_node)" staking validator "$v" | jq -r '(.validator // .).description.details')" = "edited in S30" ] ||
		fail="edit-validator --details: $(tx_error);"

	# the commission of the fees the load pays
	bal=$(balance "$(addr_of $n)" uaxm)
	if TX_FEES="--fees 0uaxm --gas 400000" tx_wait $n distribution withdraw-validator-commission "$v" >/dev/null && [ "$(balance "$(addr_of $n)" uaxm)" -gt "$bal" ]; then
		:
	else
		fail="$fail withdraw-validator-commission: balance $bal -> $(balance "$(addr_of $n)" uaxm), $(tx_error);"
	fi
	TX_FEES="--fees 30000uaxm --gas 400000" tx_wait $n distribution withdraw-rewards "$v" --commission >/dev/null || fail="$fail withdraw-rewards --commission: $(tx_error);"

	# a redelegation, complete after redelegation_time, and an undelegation taken back
	s30_shares() { q "$(api_node)" staking delegation "$gov" "$1" | jq -r '(.delegation_response.delegation.shares // "0") | tonumber | floor'; }
	s30_no_redelegation() { ! q "$(api_node)" staking redelegation "$gov" "$v" "$v2" | jqe '(.redelegation_responses // []) | length > 0' >/dev/null 2>&1; }
	local d2
	d2=$(s30_shares "$v2")
	if ! { tx_wait gov staking delegate "$v" 3000000uaxm >/dev/null && TX_FEES="--fees 50000uaxm --gas 500000" tx_wait gov staking redelegate "$v" "$v2" 2000000uaxm >/dev/null; }; then
		fail="$fail redelegate: $(tx_error);"
	elif [ "$(s30_shares "$v2")" != $((d2 + 2000000)) ] || ! until_ok 60 s30_no_redelegation; then
		fail="$fail after the redelegation: $(s30_shares "$v2") shares at the destination, entry $(q "$(api_node)" staking redelegation "$gov" "$v" "$v2" | jq -c . | cut -c1-120);"
	elif ! tx_wait gov staking unbond "$v2" 1000000uaxm >/dev/null; then
		fail="$fail unbond: $(tx_error);"
	else
		h=$(echo "$TX_JSON" | jq -r .height)
		tx_wait gov staking cancel-unbond "$v2" 1000000uaxm "$h" >/dev/null && [ "$(s30_shares "$v2")" = $((d2 + 2000000)) ] ||
			fail="$fail cancel-unbond: $(s30_shares "$v2") shares, $(tx_error);"
	fi

	# a new validator on the key of rpc2: below the minimum commission it is refused; it signs; its operator takes the stake out
	total=$(validator_set_size)
	min=$(q "$(api_node)" staking params | jq -r '(.params // .).min_self_delegation')
	s30_file() {
		jq -n --argjson pk "$("$(bin_of rpc2)" comet show-validator --home "$(node_home rpc2)")" --arg amt "${min}uaxm" --arg r "$1" \
			'{pubkey: $pk, amount: $amt, moniker: "s30", "commission-rate": $r, "commission-max-rate": "0.2", "commission-max-change-rate": "0.01"}' >"$f"
	}
	s30_file 0.03
	if TX_FEES="--fees 50000uaxm --gas 500000" tx_wait gov staking create-validator "$f" >/dev/null || ! echo "$TX_JSON" | grep -q 'minimum'; then
		fail="$fail a validator with a 3% commission: $(tx_error);"
	fi
	s30_file 0.1
	s30_joined() { [ "$(validator_set_size)" = $((total + 1)) ] && signs rpc2; }
	s30_left() { [ "$(validator_set_size)" = "$total" ]; }
	if ! TX_FEES="--fees 50000uaxm --gas 500000" tx_wait gov staking create-validator "$f" >/dev/null; then
		fail="$fail create-validator: $(tx_error);"
	elif ! until_ok 60 s30_joined; then
		fail="$fail the new validator: $(validator_set_size) of $((total + 1)) in the set, rpc2 $(signs rpc2 && echo signs || echo "does not sign");"
	elif ! TX_FEES="--fees 50000uaxm --gas 500000" tx_wait gov staking unbond "$(valoper_of rpc2)" "${min}uaxm" >/dev/null || ! until_ok 60 s30_left; then
		fail="$fail the exit of the new validator: $(validator_set_size) of $total in the set, $(tx_error);"
	fi
	[ -n "$fail" ] && { result $sc FAIL "$fail"; return; }
	say "$sc: details edited, commission withdrawn, redelegation complete, undelegation cancelled, a validator joined on rpc2 and left"
	finish $sc "$h0"
}

# ---------- the referral tree and the native modules on both networks (S31)

# native_query <out> <step> <volatile> <query args...>
native_query() {
	local out=$1 step=$2 vol=$3
	shift 3
	q "$(api_node)" "$@" | jq -S -c --arg s "$step" --arg v "$vol" '{step: $s, data: (walk(if type == "object" then with_entries(select(.value != null and .value != [] and .value != "" and .value != false and .value != "0")) else . end)),
		volatile: ($v | split(" ") | map(select(. != "")))}' >>"$out"
}
# native_step <out> <name> <key> <tx args...>: the result code of a transaction
native_step() {
	local out=$1 name=$2 rc
	shift 2
	TX_FEES=${STEP_FEES:-"--fees 100000uaxm --gas 1000000"} tx_wait "$@" >/dev/null
	rc=$?
	echo "$TX_JSON" | jq -c --arg s "$name" '{step: $s, code, log: (if .code == 0 then null else (.raw_log | .[0:200]) end)}' >>"$out"
	[ $rc = 0 ] || say "$name failed: $(tx_error)"
	return $rc
}
# native_tree <out> <label> <accounts...>: what the referral module and the bank hold for the accounts
native_tree() {
	local out=$1 label=$2 a i=0
	shift 2
	for a in "$@"; do
		native_query "$out" "$label: referral info of account $i" "status_downgrade_at" referral get "$a"
		q "$(api_node)" bank balances "$a" | jq -c --arg s "$label: uret of account $i" '{step: $s, uret: ([.balances[] | select(.denom == "uret") | .amount][0] // "0")}' >>"$out"
		i=$((i + 1))
	done
}

# native_exec <out.jsonl>: two new accounts join the referral tree under the account referral_pick.py names (on a fork
# of mainnet: 42 levels deep, 14 ancestors with statuses), delegate, redelegate and undelegate below the activation
# threshold. After each step: the referral info and the uret of the accounts and of 14 ancestors.
native_exec() {
	local out=$1 parent ancestors v v2 r1 r2 k
	read -r parent _ ancestors <<<"$(python3 -I "$HERE/referral_pick.py" "${NATIVE_GENESIS:-$LN_DIR/export-rpc1.json}")"
	[ -n "$parent" ] || { say "no referral account to register under"; return 1; }
	read -r -a ancestors <<<"${ancestors//,/ }"
	for k in ref1 ref2; do [ -n "$(addr_of $k)" ] || make_keys "$OLD_BIN" $k; done
	r1=$(addr_of ref1)
	r2=$(addr_of ref2)
	v=$(state_get LOAD_VALOPER)
	v2=$(q "$(api_node)" staking validators | jq -r --arg v "$v" '[.validators[] | select((.status == "BOND_STATUS_BONDED" or .status == 3) and .operator_address != $v)][0].operator_address')
	: >"$out"
	jq -nc --arg p "$parent" --argjson n ${#ancestors[@]} '{step: "the tree", parent: $p, ancestors: $n}' >>"$out"
	native_step "$out" "fund ref1" gov bank send gov "$r1" 5000000000uaxm || return 1
	native_step "$out" "fund ref2" gov bank send gov "$r2" 5000000000uaxm || return 1
	native_tree "$out" before "${ancestors[@]}"
	native_step "$out" "ref1 registers under the deep account" ref1 referral register-referral "$parent" || return 1
	native_step "$out" "ref2 registers under ref1" ref2 referral register-referral "$r1" || return 1
	# 2000 AXM: above the activation threshold of 1000
	native_step "$out" "ref1 delegates 2000 AXM" ref1 staking delegate "$v" 2000000000uaxm || return 1
	native_tree "$out" "after the delegation of ref1" "$r1" "${ancestors[@]}"
	native_step "$out" "ref2 delegates 1500 AXM" ref2 staking delegate "$v" 1500000000uaxm || return 1
	native_tree "$out" "after the delegation of ref2" "$r2" "$r1" "${ancestors[@]}"
	native_step "$out" "ref2 redelegates 500 AXM" ref2 staking redelegate "$v" "$v2" 500000000uaxm || return 1
	native_step "$out" "ref2 withdraws its rewards" ref2 distribution withdraw-all-rewards || return 1
	# 800 AXM are left: below the threshold, ref1 is not active any more
	native_step "$out" "ref1 undelegates 1200 AXM" ref1 staking unbond "$v" 1200000000uaxm || return 1
	native_tree "$out" "after the undelegation of ref1" "$r2" "$r1" "${ancestors[@]}"
	native_step "$out" "ref1 burns a partner fee" ref1 referral burn-partner-fee 1000000uaxm || return 1
	native_query "$out" "delegations of ref2" "" staking delegations "$r2"
	native_query "$out" "children of ref1" "" referral children "$r1"
	native_query "$out" "coins of ref1" "" referral coins "$r1"
}

# native_norm <file>: one form for what the two versions print differently. v2.2.1 prints a referral status as its
# number and a decimal (the shares of a delegation) as an integer of 18 more digits.
native_norm() {
	jq -c '["STATUS_UNSPECIFIED", "STATUS_NEW", "STATUS_STARTER", "STATUS_LEADER", "STATUS_GURU", "STATUS_BOSS", "STATUS_PRO", "STATUS_TOP", "STATUS_MEGA", "STATUS_DEPRECATED"] as $status
		| walk(if type == "object" then
			(if (.status | type) == "number" then .status = $status[.status] else . end)
			| (if (.shares | type) == "string" and (.shares | test("^[0-9]{19,}$")) then .shares |= (.[:-18] + "." + .[-18:]) else . end)
		else . end)' "$1"
}

s31() { # the same native transactions on the new network and, after the rollback, on the old one
	local sc=S31 dir=$LN_DIR/native h0
	mark_logs
	h0=$(network_height)
	mkdir -p "$dir"
	if [ "$(state_get PHASE)" != R ]; then
		native_exec "$dir/native-new.jsonl" || { result $sc FAIL "$(tail -1 "$dir/native-new.jsonl" | jq -r '"\(.step): \(.log)"' | cut -c1-300)"; return; }
		say "$sc: $(grep -c '"code":0' "$dir/native-new.jsonl") transactions, $(jq -r 'select(.step == "the tree") | "\(.ancestors) ancestors above \(.parent)"' "$dir/native-new.jsonl")"
		finish $sc "$h0"
		return
	fi
	[ -s "$dir/native-new.jsonl" ] || { result $sc FAIL "nothing recorded on the new network (S31 before the rollback)"; return; }
	native_exec "$dir/native-old.jsonl" || { result $sc FAIL "$(tail -1 "$dir/native-old.jsonl" | jq -r '"\(.step): \(.log)"' | cut -c1-300)"; return; }
	native_norm "$dir/native-new.jsonl" >"$dir/native-new.norm.jsonl"
	native_norm "$dir/native-old.jsonl" >"$dir/native-old.norm.jsonl"
	if CC exec-compare "$dir/native-new.norm.jsonl" "$dir/native-old.norm.jsonl" >"$dir/native-diff.txt"; then
		finish $sc "$h0" && say "$sc: $(head -1 "$dir/native-diff.txt")"
	else
		result $sc FAIL "$(head -4 "$dir/native-diff.txt")"
	fi
}

# ---------- transactions signed by CosmJS (S32)

s32() { # wallets of CosmJS sign every kind of message with SIGN_MODE_DIRECT and SIGN_MODE_LEGACY_AMINO_JSON
	local sc=S32 h0 dir=$LN_DIR/js k n bin code v v2 run out
	mark_logs
	h0=$(network_height)
	command -v node >/dev/null && [ -d "${JS_MODULES:-}/@cosmjs/stargate" ] ||
		{ result $sc FAIL "needs node and JS_MODULES, a node_modules with @cosmjs/stargate 0.32 and cosmjs-types"; return; }
	mkdir -p "$dir"
	run=$(($(state_get JS_RUN) + 1))
	state_set JS_RUN "$run"
	n=$(api_node)
	bin=$(bin_of "$n")
	# new keys for every run: the wallets get the mnemonics axmd made, and must derive the same addresses
	for k in amino direct; do
		"$bin" keys add "js$k$run" --keyring-backend test --keyring-dir "$KEYS" --output json >"$dir/$k-$run.json" 2>/dev/null
		tx_wait gov bank send gov "$(jq -r .address "$dir/$k-$run.json")" 100000000uaxm >/dev/null || { result $sc FAIL "funding: $(tx_error)"; return; }
	done
	code=$(q "$n" wasm contract "$(state_get CONTRACT)" | jq -r .contract_info.code_id)
	v=$(state_get LOAD_VALOPER)
	v2=$(q "$n" staking validators | jq -r --arg v "$v" '[.validators[] | select((.status == "BOND_STATUS_BONDED" or .status == 3) and .operator_address != $v)][0].operator_address')
	jq -n --arg rpc "$(rpc_url "$n")" --slurpfile a "$dir/amino-$run.json" --slurpfile d "$dir/direct-$run.json" --arg v "$v" --arg v2 "$v2" \
		--arg code "$code" --arg ref "$(addr_of gov)" '{rpc: $rpc, mnemonics: [$a[0].mnemonic, $d[0].mnemonic], addresses: [$a[0].address, $d[0].address],
		validator: $v, validator2: $v2, codeId: $code, referrer: $ref}' >"$dir/config-$run.json"
	out=$dir/result-$run.jsonl
	NODE_PATH=$JS_MODULES node "$HERE/jscheck/sign.cjs" "$dir/config-$run.json" >"$out" 2>"$dir/error-$run.txt"
	if [ "$(state_get PHASE)" = A ]; then
		# v2.2.1 signs contract messages another way than the wallets: the suite has to see that
		if jqe 'select(.mode == "amino" and .case == "wasm instantiate") | .ok == false and (.log | test("signature verification failed"))' "$out" >/dev/null &&
			jqe 'select(.mode == "direct" and .case == "wasm execute with funds") | .ok' "$out" >/dev/null; then
			result $sc-old PASS "the old network refuses the amino signature of a contract message and takes the direct one; refused there: $(jq -r 'select(.ok == false) | "\(.mode) \(.case)"' "$out" | paste -sd, | cut -c1-200)"
		else
			result $sc-old FAIL "$(jq -c 'select(.case | test("wasm"))' "$out" | head -3 | tr '\n' ' ' | cut -c1-300) $(head -c 200 "$dir/error-$run.txt")"
		fi
		return
	fi
	if [ "$(jq -s '[.[] | select(.ok == false)] | length' "$out")" != 0 ] || [ "$(jq -s length "$out")" -lt 30 ]; then
		result $sc FAIL "$(jq -c 'select(.ok == false) | {mode, case, code, log}' "$out" | head -3 | tr '\n' ' ' | cut -c1-350) $(head -c 200 "$dir/error-$run.txt")"
		return
	fi
	say "$sc: $(jq -s 'length' "$out") cases signed by CosmJS pass ($(jq -s '[.[] | select(.mode == "amino")] | length' "$out") amino, $(jq -s '[.[] | select(.mode == "direct")] | length' "$out") direct)"
	finish $sc "$h0"
}

# ---------- IBC with the Hermes relayer (S34)

HERMES_DIR=$LN_DIR/hermes
hermes() { "$HERMES" --config "$HERMES_DIR/config.toml" "$@"; }
# hermes_chain <chain-id> <node> [channel] [prefix] [fee denom]: the section of a chain. No trusting period: Hermes
# takes two thirds of the unbonding time it reads from cosmos.staking.v1beta1.Query/Params. With a channel, only its
# packets are relayed.
hermes_chain() {
	cat <<EOF

[[chains]]
id = '$1'
type = 'CosmosSdk'
rpc_addr = 'http://127.0.0.1:$(port "$2" rpc)'
grpc_addr = 'http://127.0.0.1:$(port "$2" grpc)'
event_source = { mode = 'push', url = 'ws://127.0.0.1:$(port "$2" rpc)/websocket', batch_delay = '500ms' }
rpc_timeout = '10s'
account_prefix = '${4:-axm}'
key_name = 'hermes'
key_store_folder = '$HERMES_DIR/keys'
store_prefix = 'ibc'
default_gas = 300000
max_gas = 4000000
gas_price = { price = 0.1, denom = '${5:-uaxm}' }
gas_multiplier = 1.3
max_msg_num = 30
max_tx_size = 2097152
clock_drift = '5s'
max_block_time = '30s'
trust_threshold = { numerator = '2', denominator = '3' }
address_type = { derivation = 'cosmos' }
EOF
	[ -z "${3:-}" ] || printf "\n[chains.packet_filter]\npolicy = 'allow'\nlist = [['transfer', '%s']]\n" "$3"
}
# hermes_key: the key of the relayer, made by axmd; Hermes reads it from the mnemonic with the coin type of a chain.
# Prints its address here.
hermes_key() {
	local mn=$LN_DIR/hermes.mnemonic
	if [ ! -s "$mn" ] || [ -z "$(addr_of hermes)" ]; then
		"$OLD_BIN" keys delete hermes -y --keyring-backend test --keyring-dir "$KEYS" >/dev/null 2>&1
		"$OLD_BIN" keys add hermes --keyring-backend test --keyring-dir "$KEYS" --output json 2>&1 | jq -r .mnemonic >"$mn"
	fi
	[ "$(wc -w <"$mn")" -ge 12 ] && addr_of hermes
}
# hermes_health <scenario> <chains>: what Hermes needs of a node: versions it supports, the staking params, the gas
# price, the consensus params
hermes_health() {
	local hc
	hermes health-check >"$HERMES_DIR/health.log" 2>&1
	hc=$(grep -c 'chain is healthy' "$HERMES_DIR/health.log")
	if [ "$hc" = "$2" ] && ! grep -qiE 'unhealthy|error' "$HERMES_DIR/health.log"; then
		result "$1-health" PASS "$("$HERMES" version 2>/dev/null | tail -1): $2 chains are healthy$(grep -qi warn "$HERMES_DIR/health.log" && echo ", with warnings: $(grep -i warn "$HERMES_DIR/health.log" | sed 's/^.*WARN[^:]*: //' | sort -u | head -2 | cut -c1-160 | tr '\n' ' ')")"
	else
		result "$1-health" FAIL "$(grep -iE 'unhealthy|error|warn' "$HERMES_DIR/health.log" | head -3 | cut -c1-300 | tr '\n' ' ')"
		return 1
	fi
}
# hermes_head: the sections of the configuration before the chains
hermes_head() {
	cat <<EOF
[global]
log_level = 'info'

[mode.clients]
enabled = true
refresh = true
misbehaviour = false

[mode.connections]
enabled = false

[mode.channels]
enabled = false

[mode.packets]
enabled = true
clear_interval = 20
clear_on_start = true
tx_confirmation = true

[rest]
enabled = false
host = '127.0.0.1'
port = $(($(port ibcb p2p) + 6))

[telemetry]
enabled = false
host = '127.0.0.1'
port = $(($(port ibcb p2p) + 7))
EOF
}
# hermes_config <chain a> <chain b> [channel a] [channel b]
hermes_config() {
	{
		hermes_head
		hermes_chain "$1" "$(api_node)" "${3:-}"
		hermes_chain "$2" ibcb "${4:-}"
	} >"$HERMES_DIR/config.toml"
}
hermes_start() { spawn "$HERMES_DIR/hermes.pid" "$HERMES_DIR/hermes.log" "$HERMES" --config "$HERMES_DIR/config.toml" start; }
hermes_stop() {
	local p
	p=$(cat "$HERMES_DIR/hermes.pid" 2>/dev/null) || return 0
	kill "$p" 2>/dev/null
	rm -f "$HERMES_DIR/hermes.pid"
}
# ibc_denom <channel> <base denom>: the voucher of a token that arrived through the channel
ibc_denom() { echo "ibc/$(printf 'transfer/%s/%s' "$1" "$2" | sha256sum | cut -c1-64 | tr a-f A-F)"; }

s34() { # IBC relayed by Hermes: its health check, a channel on new clients, transfers, a limit, a timeout
	local sc=S34 h0 a b ha gov bv ch_a ch_b vb va esc e0 out fail="" mn=$LN_DIR/hermes.mnemonic
	mark_logs
	h0=$(network_height)
	[ -x "${HERMES:-}" ] || { result $sc FAIL "set HERMES to the Hermes relayer (v1.13.1 or later: ibc-go v10, Cosmos SDK v0.53)"; return; }
	a=$(state_get CHAIN_ID)
	gov=$(addr_of gov)
	hermes_stop
	rm -rf "$HERMES_DIR"
	mkdir -p "$HERMES_DIR"
	ha=$(hermes_key)
	[ -n "$ha" ] || { result $sc FAIL "the key of the relayer"; return; }

	# the other chain: the one S29 left running, or a new one
	if [ -n "$(state_get IBC_B)" ] && running ibcb; then
		IBC_B_CHAIN=$(state_get IBC_B)
		btx bval bank send bval "$ha" 1000000000uaxm || { result $sc FAIL "funding the relayer on the other chain: $(tx_error)"; return; }
	else
		IBC_B_CHAIN=axm-ibc-b$(($(state_get IBC_RUN) + 1))
		state_set IBC_RUN "${IBC_B_CHAIN#axm-ibc-b}"
		state_set IBC_B "$IBC_B_CHAIN"
		ibc_stop
		ibc_chain_b "$ha" || { result $sc FAIL "the other chain does not start: $(tail -2 "$(node_home ibcb)/node.log" | cut -c1-200)"; return; }
	fi
	b=$IBC_B_CHAIN
	bv=$(addr_of bval)
	tx_wait gov bank send gov "$ha" 1000000000uaxm >/dev/null || { result $sc FAIL "funding the relayer: $(tx_error)"; return; }

	hermes_config "$a" "$b"
	hermes keys add --chain "$a" --mnemonic-file "$mn" --hd-path "m/44'/546'/0'/0/0" --key-name hermes --overwrite >"$HERMES_DIR/keys.log" 2>&1 &&
		hermes keys add --chain "$b" --mnemonic-file "$mn" --hd-path "m/44'/546'/0'/0/0" --key-name hermes --overwrite >>"$HERMES_DIR/keys.log" 2>&1 &&
		grep -q "$ha" "$HERMES_DIR/keys.log" ||
		{ result $sc-health FAIL "Hermes does not derive $ha from the mnemonic: $(tail -2 "$HERMES_DIR/keys.log" | cut -c1-200)"; return; }
	hermes_health $sc 2 || return

	# clients, a connection and a channel of its own
	hermes create channel --a-chain "$a" --b-chain "$b" --a-port transfer --b-port transfer --new-client-connection --yes \
		>"$HERMES_DIR/link.log" 2>&1 || { result $sc-link FAIL "$(grep -iE 'error' "$HERMES_DIR/link.log" | tail -1 | cut -c1-300)"; return; }
	ch_a=$(q "$(api_node)" ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")] | max_by(.channel_id | ltrimstr("channel-") | tonumber) | .channel_id // empty')
	ch_b=$(bq ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")] | max_by(.channel_id | ltrimstr("channel-") | tonumber) | .channel_id // empty')
	[ -n "$ch_a" ] && [ -n "$ch_b" ] || { result $sc-link FAIL "no open channel: '$ch_a' '$ch_b'"; return; }
	result $sc-link PASS "channels $ch_a and $ch_b on new clients, trusting period $(q "$(api_node)" ibc client states | jq -r '.client_states[-1].client_state.trusting_period') here"
	hermes_config "$a" "$b" "$ch_a" "$ch_b"
	hermes_start

	# there, back, and the token of the other chain here
	vb=$(ibc_denom "$ch_b" uaxm)
	va=$(ibc_denom "$ch_a" uaxm)
	esc=$(ibc_escrow "$ch_a")
	tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 3000000uaxm >/dev/null || fail="transfer to the other chain: $(tx_error)"
	s34_there() { [ "$(bbalance "$bv" "$vb")" = 3000000 ]; }
	[ -z "$fail" ] && { until_ok 120 s34_there || fail="the transfer did not arrive on the other chain"; }
	if [ -z "$fail" ]; then
		btx bval ibc-transfer transfer transfer "$ch_b" "$gov" "1000000$vb" || fail="transfer back: $(tx_error)"
		s34_back() { [ "$(ibc_escrow "$ch_a")" = $((esc + 2000000)) ] && [ "$(bbalance "$bv" "$vb")" = 2000000 ]; }
		[ -z "$fail" ] && { until_ok 120 s34_back || fail="after 3 there and 1 back the escrow holds $(($(ibc_escrow "$ch_a") - esc))"; }
	fi
	if [ -z "$fail" ]; then
		btx bval ibc-transfer transfer transfer "$ch_b" "$gov" 5000000uaxm || fail="transfer of the other chain's token: $(tx_error)"
		s34_foreign() { [ "$(balance "$gov" "$va")" = 5000000 ]; }
		[ -z "$fail" ] && { until_ok 120 s34_foreign || fail="the token of the other chain did not arrive"; }
	fi
	[ -n "$fail" ] && { result $sc-transfer FAIL "$fail; $(grep -iE 'error' "$HERMES_DIR/hermes.log" | tail -1 | cut -c1-200)"; hermes_stop; return; }
	result $sc-transfer PASS "3 AXM there, 1 back, escrow +2 AXM; 5 AXM of the other chain here as $va"

	# a rate limit: Hermes carries the error acknowledgement of a packet over the limit back, the other chain refunds
	limit_msg "$va" "$ch_a" 10 10 24 "$LN_DIR/ibc-msgs.json"
	s34_limited() { [ "$(quota_of "$ch_a" "$va")" = 10/10/24 ]; }
	e0=$(besc "$ch_b")
	s34_refunded() { [ "$(besc "$ch_b")" = "$e0" ]; }
	s34_within() { [ "$(balance "$gov" "$va")" = 5400000 ] && [ "$(flow_of "$ch_a" "$va" inflow)" = 400000 ]; }
	if ! { propose gov "limit $va on $ch_a" "$LN_DIR/ibc-msgs.json" && until_ok 30 s34_limited; }; then
		result $sc-limit FAIL "no limit after the proposal: $(tx_error)"
	elif ! btx bval ibc-transfer transfer transfer "$ch_b" "$gov" 1000000uaxm; then
		result $sc-limit FAIL "transfer from the other chain: $(tx_error)"
	elif ! until_ok 120 s34_refunded || [ "$(balance "$gov" "$va")" != 5000000 ] || [ "$(flow_of "$ch_a" "$va" inflow)" != 0 ]; then
		result $sc-limit FAIL "a transfer over the limit: escrow there $(besc "$ch_b") (was $e0), balance here $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow)"
	elif ! btx bval ibc-transfer transfer transfer "$ch_b" "$gov" 400000uaxm || ! until_ok 120 s34_within; then
		result $sc-limit FAIL "a transfer within the limit did not arrive: balance $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow); $(tx_error)"
	else
		result $sc-limit PASS "$va limited to 10% of 5000000: 1000000 from the other chain was refunded there, 400000 arrived"
	fi

	# a packet that times out while Hermes is down is refunded when it starts again
	hermes_stop
	esc=$(ibc_escrow "$ch_a")
	out=$(balance "$gov" uaxm)
	if ! TX_FEES="--fees 30000uaxm --gas 300000" tx_wait gov ibc-transfer transfer transfer "$ch_a" "$bv" 1000000uaxm \
		--packet-timeout-timestamp 30000000000 --packet-timeout-height 0-0 >/dev/null; then
		result $sc-timeout FAIL "transfer with a timeout: $(tx_error)"
	else
		sleep 45
		hermes_start
		s34_timed_out() { [ "$(ibc_escrow "$ch_a")" = "$esc" ] && [ "$(balance "$gov" uaxm)" = $((out - 30000)) ]; }
		if until_ok 180 s34_timed_out && [ "$(bbalance "$bv" "$vb")" = 2000000 ]; then
			result $sc-timeout PASS "1 AXM sent with a 30 s timeout while Hermes was down: refunded, the sender paid the fee only"
		else
			result $sc-timeout FAIL "escrow $(($(ibc_escrow "$ch_a") - esc)), sender $(($(balance "$gov" uaxm) - out)), other chain $(bbalance "$bv" "$vb"); $(grep -iE 'error' "$HERMES_DIR/hermes.log" | tail -1 | cut -c1-200)"
		fi
	fi
	hermes_stop
	finish $sc "$h0"
}

# ---------- IBC with a local Osmosis (S35)

OSMO_DIR=$LN_DIR/osmosis
OSMO_CHAIN=osmo-local-1
OSMO_FEES="--fees 60000uosmo --gas 1200000" # 0.05 uosmo per gas; the base fee of a quiet Osmosis is 0.03
osmod() { "$OSMOSISD" "$@" --home "$OSMO_DIR"; }
oq() { "$OSMOSISD" q "$@" --node "tcp://127.0.0.1:$(port osmo rpc)" -o json 2>/dev/null; }
oaddr() { "$OSMOSISD" keys show "$1" -a --keyring-backend test --home "$OSMO_DIR" 2>/dev/null; }
# osmosisd prints the balances to stderr
obalance() {
	"$OSMOSISD" q bank balances "$1" --node "tcp://127.0.0.1:$(port osmo rpc)" -o json 2>&1 |
		jq -r --arg d "$2" '[.balances[] | select(.denom == $d) | .amount][0] // "0"'
}
# oesc <channel on Osmosis>: the uosmo its escrow holds
oesc() { obalance "$("$OSMOSISD" q ibc-transfer escrow-address transfer "$1" --node "tcp://127.0.0.1:$(port osmo rpc)" 2>/dev/null | tr -d '" \n')" uosmo; }
# otx <key> <args...>: a transaction on Osmosis; TX_JSON as tx_wait
otx() {
	local key=$1 out h i
	shift
	# shellcheck disable=SC2086
	out=$("$OSMOSISD" tx "$@" --from "$key" --keyring-backend test --home "$OSMO_DIR" --chain-id "$OSMO_CHAIN" \
		--node "tcp://127.0.0.1:$(port osmo rpc)" -y -o json $OSMO_FEES 2>&1)
	h=$(echo "$out" | jq -r .txhash 2>/dev/null)
	if [ -z "$h" ] || [ "$h" = null ] || [ "$(echo "$out" | jq -r '.code // 0')" != 0 ]; then
		TX_JSON=$(echo "$out" | jq -c . 2>/dev/null || jq -n --arg l "$(echo "$out" | head -c 300)" '{code: -1, raw_log: $l}')
		return 1
	fi
	for ((i = 0; i < 30; i++)); do
		if TX_JSON=$(oq tx "$h") && [ -n "$TX_JSON" ]; then
			[ "$(echo "$TX_JSON" | jq -r .code)" = 0 ]
			return
		fi
		sleep 1
	done
	TX_JSON='{"code":-2,"raw_log":"not included"}'
	return 1
}
osmo_stop() {
	local p
	p=$(cat "$OSMO_DIR/pid" 2>/dev/null) || return 0
	kill "$p" 2>/dev/null
	rm -f "$OSMO_DIR/pid"
}
osmo_up() { [ "$(curl -s -m 3 "http://127.0.0.1:$(port osmo rpc)/status" | jq -r '.result.sync_info.latest_block_height // 0' 2>/dev/null)" -ge 3 ] 2>/dev/null; }
# osmo_chain <mnemonic of the relayer>: one validator of osmosisd from its own `init`, with uosmo for "stake" and a
# pool creation fee of 1 OSMO. Its `validate-genesis` is not run: it panics on the genesis of its own init (v32.0.1).
osmo_chain() {
	local g=$OSMO_DIR/config/genesis.json c=$OSMO_DIR/config/config.toml a=$OSMO_DIR/config/app.toml k
	osmo_stop
	rm -rf "$OSMO_DIR"
	mkdir -p "$OSMO_DIR"
	osmod init osmo-local --chain-id "$OSMO_CHAIN" >/dev/null 2>&1 || return 1
	sed -i 's/"stake"/"uosmo"/g' "$g"
	jq '.app_state.poolmanager.params.pool_creation_fee = [{denom: "uosmo", amount: "1000000"}]' "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	for k in oval ouser; do osmod keys add "$k" --keyring-backend test >/dev/null 2>&1 || return 1; done
	osmod keys add hermes --recover --keyring-backend test <"$1" >/dev/null 2>&1 || return 1
	osmod add-genesis-account "$(oaddr oval)" 1000000000000uosmo >/dev/null 2>&1 &&
		osmod add-genesis-account "$(oaddr ouser)" 100000000000uosmo >/dev/null 2>&1 &&
		osmod add-genesis-account "$(oaddr hermes)" 1000000000uosmo >/dev/null 2>&1 || return 1
	osmod gentx oval 500000000000uosmo --chain-id "$OSMO_CHAIN" --keyring-backend test >/dev/null 2>&1 || return 1
	osmod collect-gentxs >/dev/null 2>&1 || return 1
	sed -i \
		-e "s#^proxy_app = .*#proxy_app = \"tcp://127.0.0.1:$(port osmo proxy)\"#" \
		-e "s#^laddr = \"tcp://127.0.0.1:26657\"#laddr = \"tcp://127.0.0.1:$(port osmo rpc)\"#" \
		-e "s#^laddr = \"tcp://0.0.0.0:26656\"#laddr = \"tcp://127.0.0.1:$(port osmo p2p)\"#" \
		-e "s#^pprof_laddr = .*#pprof_laddr = \"\"#" \
		-e "s#^pex = .*#pex = false#" \
		-e "s#^timeout_commit = .*#timeout_commit = \"1s\"#" "$c"
	sed -i \
		-e '/^\[api\]/,/^\[/ s#^enable = .*#enable = false#' \
		-e '/^\[grpc-web\]/,/^\[/ s#^enable = .*#enable = false#' \
		-e "/^\\[grpc\\]/,/^\\[/ s#^address = .*#address = \"127.0.0.1:$(port osmo grpc)\"#" "$a"
	spawn "$OSMO_DIR/pid" "$OSMO_DIR/node.log" "$OSMOSISD" start --home "$OSMO_DIR"
	until_ok 120 osmo_up
}

s35() { # IBC with a local Osmosis through Hermes: a channel to another ibc-go, transfers, a pool and a swap there, limits, timeouts
	local sc=S35 h0 a ha gov ov ou ch_a ch_o vo va esc e0 bought out pool fail="" cleared="" m=$LN_DIR/ibc-msgs.json
	mark_logs
	h0=$(network_height)
	[ -x "${OSMOSISD:-}" ] || { result $sc FAIL "set OSMOSISD to osmosisd (v32.0.1 was used)"; return; }
	[ -x "${HERMES:-}" ] || { result $sc FAIL "set HERMES to the Hermes relayer (v1.13.1 or later)"; return; }
	a=$(state_get CHAIN_ID)
	gov=$(addr_of gov)
	hermes_stop
	rm -rf "$HERMES_DIR"
	mkdir -p "$HERMES_DIR"
	ha=$(hermes_key)
	[ -n "$ha" ] || { result $sc FAIL "the key of the relayer"; return; }
	osmo_chain "$LN_DIR/hermes.mnemonic" || { result $sc FAIL "Osmosis does not start: $(tail -2 "$OSMO_DIR/node.log" 2>/dev/null | cut -c1-200)"; osmo_stop; return; }
	ov=$(oaddr oval)
	ou=$(oaddr ouser)
	tx_wait gov bank send gov "$ha" 1000000000uaxm >/dev/null || { result $sc FAIL "funding the relayer: $(tx_error)"; osmo_stop; return; }

	s35_config() { { hermes_head; hermes_chain "$a" "$(api_node)" "${1:-}"; hermes_chain "$OSMO_CHAIN" osmo "${2:-}" osmo uosmo; } >"$HERMES_DIR/config.toml"; }
	s35_config
	# the same mnemonic: coin type 546 here, 118 (the default of Hermes and of osmosisd) there
	hermes keys add --chain "$a" --mnemonic-file "$LN_DIR/hermes.mnemonic" --hd-path "m/44'/546'/0'/0/0" --key-name hermes --overwrite >"$HERMES_DIR/keys.log" 2>&1 &&
		hermes keys add --chain "$OSMO_CHAIN" --mnemonic-file "$LN_DIR/hermes.mnemonic" --key-name hermes --overwrite >>"$HERMES_DIR/keys.log" 2>&1 &&
		grep -q "$ha" "$HERMES_DIR/keys.log" && grep -q "$(oaddr hermes)" "$HERMES_DIR/keys.log" ||
		{ result $sc-health FAIL "the keys of Hermes: $(tail -2 "$HERMES_DIR/keys.log" | cut -c1-200)"; osmo_stop; return; }
	hermes_health $sc 2 || { osmo_stop; return; }

	hermes create channel --a-chain "$a" --b-chain "$OSMO_CHAIN" --a-port transfer --b-port transfer --new-client-connection --yes \
		>"$HERMES_DIR/link.log" 2>&1 || { result $sc-link FAIL "$(grep -iE 'error' "$HERMES_DIR/link.log" | tail -1 | cut -c1-300)"; osmo_stop; return; }
	ch_a=$(q "$(api_node)" ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")] | max_by(.channel_id | ltrimstr("channel-") | tonumber) | .channel_id // empty')
	ch_o=$(oq ibc channel channels | jq -r '[.channels[] | select(.state == "STATE_OPEN")] | max_by(.channel_id | ltrimstr("channel-") | tonumber) | .channel_id // empty')
	[ -n "$ch_a" ] && [ -n "$ch_o" ] || { result $sc-link FAIL "no open channel: '$ch_a' '$ch_o'"; osmo_stop; return; }
	result $sc-link PASS "$ch_a here and $ch_o on Osmosis $("$OSMOSISD" version 2>&1 | tail -1) ($("$OSMOSISD" version --long 2>&1 | grep -o 'ibc-go/v[0-9]*@v[0-9.]*' | head -1))"
	s35_config "$ch_a" "$ch_o"
	hermes_start

	# AXM to Osmosis, OSMO here
	vo=$(ibc_denom "$ch_o" uaxm)
	va=$(ibc_denom "$ch_a" uosmo)
	esc=$(ibc_escrow "$ch_a")
	s35_axm_there() { [ "$(obalance "$ou" "$vo")" = 50000000 ]; }
	s35_osmo_here() { [ "$(balance "$gov" "$va")" = 20000000 ]; }
	tx_wait gov ibc-transfer transfer transfer "$ch_a" "$ou" 50000000uaxm >/dev/null || fail="transfer to Osmosis: $(tx_error)"
	[ -z "$fail" ] && { until_ok 120 s35_axm_there || fail="50 AXM did not arrive on Osmosis"; }
	[ -z "$fail" ] && { otx ouser ibc-transfer transfer transfer "$ch_o" "$gov" 20000000uosmo || fail="transfer from Osmosis: $(tx_error)"; }
	[ -z "$fail" ] && { until_ok 120 s35_osmo_here || fail="20 OSMO did not arrive here"; }
	[ -n "$fail" ] && { result $sc-transfer FAIL "$fail; $(grep -iE 'error' "$HERMES_DIR/hermes.log" | tail -1 | cut -c1-200)"; hermes_stop; osmo_stop; return; }
	result $sc-transfer PASS "50 AXM on Osmosis as $vo, 20 OSMO here as $va"

	# a pool of AXM and OSMO on Osmosis; AXM bought there with OSMO comes home out of the escrow
	printf '{"weights": "5%s,5uosmo", "initial-deposit": "40000000%s,40000000uosmo", "swap-fee": "0.003", "future-governor": ""}\n' "$vo" "$vo" >"$OSMO_DIR/pool.json"
	if ! otx ouser gamm create-pool --pool-file "$OSMO_DIR/pool.json"; then
		fail="creating the pool: $(tx_error)"
	else
		pool=$(oq poolmanager num-pools | jq -r '.num_pools // empty')
		otx oval poolmanager swap-exact-amount-in 4000000uosmo 1 --swap-route-pool-ids "$pool" --swap-route-denoms "$vo" || fail="the swap: $(tx_error)"
		bought=$(obalance "$ov" "$vo")
		[ -z "$fail" ] && [ "$bought" -lt 3000000 ] && fail="4 OSMO bought $bought uaxm in a 40/40 pool"
		[ -z "$fail" ] && { otx oval ibc-transfer transfer transfer "$ch_o" "$gov" "$bought$vo" || fail="sending the bought AXM home: $(tx_error)"; }
		s35_home() { [ "$(ibc_escrow "$ch_a")" = $((esc + 50000000 - bought)) ] && [ "$(obalance "$ov" "$vo")" = 0 ]; }
		[ -z "$fail" ] && { until_ok 120 s35_home || fail="the bought AXM did not come home: escrow $(($(ibc_escrow "$ch_a") - esc)), expected $((50000000 - bought))"; }
	fi
	if [ -n "$fail" ]; then
		result $sc-pool FAIL "$fail"
		fail=""
	else
		result $sc-pool PASS "pool $pool on Osmosis with 40 AXM and 40 OSMO; 4 OSMO bought $bought uaxm, which came home: the escrow holds $((50000000 - bought))"
	fi

	# limits on the channel to Osmosis: uaxm as the Cosmos Hub limits its token, OSMO to 10% of what is here
	limit_msg uaxm "$ch_a" 1 1 24 "$m.1"
	limit_msg "$va" "$ch_a" 10 10 24 "$m.2"
	jq -s add "$m.1" "$m.2" >"$m"
	s35_limited() { [ "$(quota_of "$ch_a" uaxm)" = 1/1/24 ] && [ "$(quota_of "$ch_a" "$va")" = 10/10/24 ]; }
	e0=$(oesc "$ch_o")
	s35_refunded() { [ "$(oesc "$ch_o")" = "$e0" ]; }
	s35_within() { [ "$(balance "$gov" "$va")" = 21000000 ] && [ "$(flow_of "$ch_a" "$va" inflow)" = 1000000 ]; }
	if ! { propose gov "limits on $ch_a" "$m" && until_ok 30 s35_limited; }; then
		result $sc-limit FAIL "no limits after the proposal: $(tx_error)"
	elif ! tx_wait gov ibc-transfer transfer transfer "$ch_a" "$ou" 1000000uaxm >/dev/null || [ "$(flow_of "$ch_a" uaxm outflow)" != 1000000 ]; then
		result $sc-limit FAIL "a transfer of uaxm under its limit: $(tx_error), outflow $(flow_of "$ch_a" uaxm outflow)"
	elif ! otx ouser ibc-transfer transfer transfer "$ch_o" "$gov" 3000000uosmo; then
		result $sc-limit FAIL "transfer from Osmosis: $(tx_error)"
	elif ! until_ok 120 s35_refunded || [ "$(balance "$gov" "$va")" != 20000000 ] || [ "$(flow_of "$ch_a" "$va" inflow)" != 0 ]; then
		result $sc-limit FAIL "3 OSMO over the limit: escrow on Osmosis $(oesc "$ch_o") (was $e0), balance here $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow)"
	elif ! otx ouser ibc-transfer transfer transfer "$ch_o" "$gov" 1000000uosmo || ! until_ok 120 s35_within; then
		result $sc-limit FAIL "1 OSMO within the limit did not arrive: balance $(balance "$gov" "$va"), inflow $(flow_of "$ch_a" "$va" inflow); $(tx_error)"
	else
		result $sc-limit PASS "uaxm limited to 1%/1%/24h of $(flow_of "$ch_a" uaxm channel_value), 1 AXM counted; OSMO limited to 10% of 20000000: 3 OSMO were refunded on Osmosis, 1 OSMO arrived"
	fi

	# packets that time out in both directions while Hermes is down are refunded on both chains when it starts
	hermes_stop
	esc=$(ibc_escrow "$ch_a")
	e0=$(oesc "$ch_o")
	out=$(flow_of "$ch_a" uaxm outflow)
	if ! TX_FEES="--fees 30000uaxm --gas 300000" tx_wait gov ibc-transfer transfer transfer "$ch_a" "$ou" 1000000uaxm \
		--packet-timeout-timestamp 30000000000 --packet-timeout-height 0-0 >/dev/null; then
		result $sc-timeout FAIL "transfer with a timeout: $(tx_error)"
	elif ! otx ouser ibc-transfer transfer transfer "$ch_o" "$gov" 1000000uosmo --packet-timeout-timestamp 30000000000 --packet-timeout-height 0-0; then
		result $sc-timeout FAIL "transfer with a timeout from Osmosis: $(tx_error)"
	else
		sleep 45
		hermes_start
		s35_timed_out() { [ "$(ibc_escrow "$ch_a")" = "$esc" ] && [ "$(oesc "$ch_o")" = "$e0" ] && [ "$(flow_of "$ch_a" uaxm outflow)" = "$out" ]; }
		# On its start Hermes v1.13 did not pick up the packet that waits on Osmosis (it cleared the one of this chain);
		# `hermes clear packets`, what an operator runs for a stuck packet, does.
		until_ok 60 s35_timed_out || { cleared=", the one of Osmosis after hermes clear packets"
			hermes clear packets --chain "$OSMO_CHAIN" --port transfer --channel "$ch_o" >"$HERMES_DIR/clear.log" 2>&1; }
		if until_ok 120 s35_timed_out && [ "$(balance "$gov" "$va")" = 21000000 ]; then
			result $sc-timeout PASS "1 AXM and 1 OSMO sent with a 30 s timeout while Hermes was down: both refunded$cleared, the flow of the limit is back"
		else
			result $sc-timeout FAIL "escrow here $(($(ibc_escrow "$ch_a") - esc)), on Osmosis $(($(oesc "$ch_o") - e0)), outflow $(flow_of "$ch_a" uaxm outflow) (was $out); $(grep -iE 'error' "$HERMES_DIR/hermes.log" | tail -1 | cut -c1-200)"
		fi
	fi
	hermes_stop
	osmo_stop
	finish $sc "$h0"
}

# ---------- messages no other scenario sends, changes that happen by time, nodes with different settings (S36–S38)

# params_msgs <module> <type URL> <jq filter over the params> <file>: an x/vote message that sets the params of a
# module to its current ones changed by the filter. The CLI prints durations as Go does (1h0m0s); a message takes seconds.
params_msgs() {
	q "$(api_node)" "$1" params | python3 -I -c '
import json, re, sys
def fix(v):
    if isinstance(v, dict): return {k: fix(x) for k, x in v.items()}
    if isinstance(v, list): return [fix(x) for x in v]
    if isinstance(v, str):
        m = re.fullmatch(r"(?:(\d+)h)?(?:(\d+)m)?(?:(\d+(?:\.\d+)?)s)?", v)
        if m and v and (m.group(1) or m.group(2)):
            return "%gs" % (int(m.group(1) or 0) * 3600 + int(m.group(2) or 0) * 60 + float(m.group(3) or 0))
    return v
d = json.load(sys.stdin)
print(json.dumps(fix(d.get("params", d))))' | jq --arg a "$VOTE_ADDR" --arg t "$2" "[{\"@type\": \$t, authority: \$a, params: ($3)}]" >"$4"
}
# new_key <name> <uaxm>: a key of this scenario, funded by gov; prints its address
new_key() {
	[ -n "$(addr_of "$1")" ] || make_keys "$OLD_BIN" "$1"
	tx_wait gov bank send gov "$(addr_of "$1")" "${2}uaxm" >/dev/null || return 1
	addr_of "$1"
}
delegated() {
	local d
	d=$(q "$(api_node)" staking delegation "$1" "$2" 2>/dev/null | jq -r '.delegation_response.balance.amount // empty' 2>/dev/null)
	echo "${d:-0}"
}

s36() { # every kind of message that no other scenario sends, once: the nodes must agree on each
	local sc=S36 h0 n gov v u1 u2 w g mv b0 d0 c code m=$LN_DIR/s36-msgs.json t=$LN_DIR/s36-tx.json f=$LN_DIR/s36-fails done=""
	mark_logs
	h0=$(network_height)
	: >"$f"
	n=$(api_node)
	gov=$(addr_of gov)
	v=$(state_get LOAD_VALOPER)
	u1=$(addr_of user1)
	u2=$(addr_of user2)
	bad() { echo "$*" >>"$f"; }
	w=$(new_key s36w 1) && g=$(new_key s36g 10000000) && mv=$(new_key s36m 1000000) || { result $sc FAIL "funding the keys: $(tx_error)"; return; }

	# bank: several receivers in one message; a module account that must not receive
	b0=$(balance "$u1" uaxm)
	tx_wait gov bank multi-send gov "$u1" "$u2" 1000uaxm >/dev/null || bad "multi-send: $(tx_error)"
	done="$done multi-send"
	c=$(q "$n" auth module-account distribution | jq -r '.account.value.address // .account.base_account.address')
	tx_wait gov bank send gov "$c" 1000uaxm >/dev/null && bad "a transfer to the distribution module account passed"
	echo "$TX_JSON" | jqe '.codespace == "sdk" and .code == 4' >/dev/null || bad "a transfer to a module account: $(tx_error)"
	done="$done blocked-account"

	# distribution: the pools, and rewards to another address
	c=$(q "$n" distribution community-pool | jq -r '[.pool[]? | select(endswith("uaxm")) | rtrimstr("uaxm") | tonumber | floor][0] // 0')
	tx_wait gov distribution fund-community-pool 1000uaxm >/dev/null &&
		[ "$(q "$n" distribution community-pool | jq -r '[.pool[]? | select(endswith("uaxm")) | rtrimstr("uaxm") | tonumber | floor][0] // 0')" -ge $((c + 1000)) ] ||
		bad "fund-community-pool: $(tx_error)"
	tx_wait gov distribution fund-validator-rewards-pool "$v" 1000uaxm >/dev/null || bad "fund-validator-rewards-pool: $(tx_error)"
	tx_wait gov staking delegate "$v" 5000000uaxm >/dev/null || bad "delegate: $(tx_error)"
	# on the fork of mainnet the validator holds tens of millions of AXM and the emission is zero: the fees of a few
	# blocks give 5 AXM less than 1 uaxm, so the rewards pool is funded with enough for the share to be about 100 uaxm
	c=$(q "$n" staking validator "$v" | jq -r '.validator.tokens // .tokens')
	tx_wait gov distribution fund-validator-rewards-pool "$v" "$((c / 20000 + 1000))uaxm" >/dev/null || bad "fund-validator-rewards-pool for the delegation: $(tx_error)"
	b0=$(balance "$w" uaxm)
	if tx_wait gov distribution set-withdraw-addr "$w" >/dev/null && wait_blocks 3 60 &&
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov distribution withdraw-rewards "$v" >/dev/null; then
		[ "$(balance "$w" uaxm)" -gt "$b0" ] || bad "the rewards did not go to the withdraw address"
	else
		bad "set-withdraw-addr and withdraw: $(tx_error)"
	fi
	tx_wait gov distribution set-withdraw-addr "$gov" >/dev/null || bad "set-withdraw-addr back: $(tx_error)"
	done="$done pools withdraw-address"

	# feegrant: gov pays the fee of another account until it revokes the grant
	b0=$(balance "$g" uaxm)
	if tx_wait gov feegrant grant gov "$g" --spend-limit 200000uaxm >/dev/null && tx_wait s36g bank send s36g "$u1" 1uaxm --fee-granter "$gov" >/dev/null; then
		[ "$(balance "$g" uaxm)" = $((b0 - 1)) ] || bad "the grantee paid: $b0 -> $(balance "$g" uaxm)"
		tx_wait gov feegrant revoke gov "$g" >/dev/null || bad "feegrant revoke: $(tx_error)"
		tx_wait s36g bank send s36g "$u1" 1uaxm --fee-granter "$gov" >/dev/null && bad "a fee grant works after its revocation"
	else
		bad "feegrant: $(tx_error)"
	fi
	done="$done feegrant"

	# authz: another account delegates for gov under a generic grant, until gov revokes it
	"$(bin_of "$n")" tx staking delegate "$v" 1000000uaxm --from "$gov" --generate-only --chain-id "$(state_get CHAIN_ID)" \
		--keyring-backend test --keyring-dir "$KEYS" --node "$(rpc_url "$n")" >"$t" 2>/dev/null
	d0=$(delegated "$gov" "$v")
	if tx_wait gov authz grant "$g" generic --msg-type /axiome.staking.v1beta1.MsgDelegate >/dev/null &&
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s36g authz exec "$t" >/dev/null; then
		[ "$(delegated "$gov" "$v")" = $((d0 + 1000000)) ] || bad "the delegation of gov is $(delegated "$gov" "$v") after an authz delegation of 1000000 on top of $d0"
		tx_wait gov authz revoke "$g" /axiome.staking.v1beta1.MsgDelegate >/dev/null || bad "authz revoke: $(tx_error)"
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s36g authz exec "$t" >/dev/null && bad "an authz grant works after its revocation"
	else
		bad "authz: $(tx_error)"
	fi
	done="$done authz"

	# x/vote sets the params of distribution, and plans and cancels an upgrade
	s36_burn() { [ "$(q "$n" distribution params | jq -r '(.params // .).burn_rate')" = "$1" ]; }
	params_msgs distribution /axiome.distribution.v1beta1.MsgUpdateParams '.burn_rate = "0.31"' "$m"
	propose gov "burn rate 0.31" "$m" && until_ok 20 s36_burn 0.310000000000000000 || bad "the burn rate did not change: $(tx_error)"
	params_msgs distribution /axiome.distribution.v1beta1.MsgUpdateParams '.burn_rate = "0.3"' "$m"
	propose gov "burn rate 0.3" "$m" && until_ok 20 s36_burn 0.300000000000000000 || bad "the burn rate is not back: $(tx_error)"
	s36_plan() { [ "$(q "$n" upgrade plan 2>/dev/null | jq -r '.plan.name // empty')" = "$1" ]; }
	jq -n --arg a "$VOTE_ADDR" --arg h "$(($(network_height) + 10000000))" \
		'[{"@type": "/cosmos.upgrade.v1beta1.MsgSoftwareUpgrade", authority: $a, plan: {name: "s36-never", height: $h, info: ""}}]' >"$m"
	if propose gov "an upgrade to cancel" "$m" && until_ok 20 s36_plan s36-never; then
		jq -n --arg a "$VOTE_ADDR" '[{"@type": "/cosmos.upgrade.v1beta1.MsgCancelUpgrade", authority: $a}]' >"$m"
		propose gov "cancel the upgrade" "$m" && until_ok 20 s36_plan "" || bad "the planned upgrade is not cancelled: $(tx_error)"
	else
		bad "no upgrade plan after the proposal: $(tx_error)"
	fi
	done="$done params upgrade-cancel"

	# wasm: the admin of a contract changes hands and is cleared
	code=$(q "$n" wasm contract "$(state_get CONTRACT)" | jq -r .contract_info.code_id)
	s36_admin() { [ "$(q "$n" wasm contract "$c" | jq -r '.contract_info.admin // ""')" = "$1" ]; }
	if TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov wasm instantiate "$code" "{\"verifier\":\"$gov\",\"beneficiary\":\"$u1\"}" --label s36 --admin "$gov" >/dev/null; then
		c=$(echo "$TX_JSON" | jq -r '[.events[] | select(.type == "instantiate") | .attributes[] | select(.key == "_contract_address") | .value][0]')
		tx_wait gov wasm set-contract-admin "$c" "$g" >/dev/null && s36_admin "$g" || bad "set-contract-admin: $(tx_error)"
		tx_wait gov wasm set-contract-admin "$c" "$gov" >/dev/null && bad "the former admin changed the admin"
		tx_wait s36g wasm clear-contract-admin "$c" >/dev/null && s36_admin "" || bad "clear-contract-admin: $(tx_error)"
	else
		bad "instantiate: $(tx_error)"
	fi
	done="$done contract-admin"

	# staking: a stake move that the government cancels
	jq -n --arg a "$VOTE_ADDR" --arg d "$gov" --arg v "$v" --arg t "$mv" '[{"@type": "/axiome.staking.v1beta1.MsgCancelRequestStakeMove",
		authority: $a, delegator_address: $d, validator_address: $v, dst_delegator_address: $t}]' >"$m"
	s36_free() { ! stake_move_voting "$gov" "$v"; }
	d0=$(delegated "$gov" "$v")
	if ! { tx_wait s36m referral register-referral "$gov" >/dev/null && tx_wait gov staking request-stake-move "$v" "$mv" >/dev/null && stake_move_voting "$gov" "$v"; }; then
		bad "the stake move request: $(tx_error)"
	else
		tx_wait gov staking unbond "$v" 1000uaxm >/dev/null && bad "an undelegation passed while the stake move is voted on"
		propose gov "cancel the stake move" "$m" && until_ok 20 s36_free || bad "the stake move is not cancelled: $(tx_error)"
		[ "$(delegated "$gov" "$v")" = "$d0" ] && [ "$(delegated "$mv" "$v")" = 0 ] || bad "the cancelled stake move moved stake"
		tx_wait gov staking unbond "$v" 1000uaxm >/dev/null || bad "an undelegation after the cancelled stake move: $(tx_error)"
	fi
	done="$done stake-move-cancel"

	[ -s "$f" ] && { result $sc FAIL "$(head -3 "$f" | tr '\n' ';' | cut -c1-500)"; return; }
	say "$sc:$done"
	finish $sc "$h0"
}

# ref_status <address>: the referral status and the time of its planned downgrade
ref_status() { q "$(api_node)" referral get "$1" | jq -r '.info | "\(.status) \(.status_downgrade_at // "-")"'; }

s37() { # what the chain does by time, with the periods cut to two minutes: unbonding with its burn, a redelegation, a status downgrade
	local sc=S37 h0 n v v2 a k m=$LN_DIR/s37-msgs.json ub dp b0 fail="" period=120
	mark_logs
	h0=$(network_height)
	n=$(api_node)
	v=$(state_get LOAD_VALOPER)
	v2=$(q "$n" staking validators | jq -r --arg v "$v" '[.validators[] | select((.status == "BOND_STATUS_BONDED" or .status == 3) and .operator_address != $v)][0].operator_address')
	ub=$(q "$n" staking params | jq -r '(.params // .).unbonding_time')
	dp=$(q "$n" referral params | jq -r '(.params // .).status_downgrade_period')
	a=$(new_key s37a 3000000000) || { result $sc FAIL "funding the key: $(tx_error)"; return; }
	s37_params() { [ "$(q "$n" referral params | jq -r '(.params // .).status_downgrade_period')" = "$1" ]; }
	s37_set() { # <unbonding time as the CLI prints it> <downgrade period>
		params_msgs staking /axiome.staking.v1beta1.MsgUpdateParams ".unbonding_time = \"$1\"" "$m.1"
		params_msgs referral /axiome.referral.v1beta1.MsgUpdateParams ".status_downgrade_period = $2" "$m.2"
		python3 -I -c 'import json, sys; print(json.dumps(json.load(open(sys.argv[1])) + json.load(open(sys.argv[2]))))' "$m.1" "$m.2" >"$m"
		propose gov "unbonding $1, downgrade $2" "$m" && until_ok 20 s37_params "$2"
	}
	# the account becomes a STARTER with 1500 AXM of its own stake
	tx_wait s37a referral register-referral "$(addr_of gov)" >/dev/null &&
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s37a staking delegate "$v" 1500000000uaxm >/dev/null ||
		{ result $sc FAIL "register and delegate: $(tx_error)"; return; }
	[ "$(ref_status "$a")" = "STATUS_STARTER -" ] || { result $sc FAIL "the status after a delegation of 1500 AXM is $(ref_status "$a")"; return; }
	s37_set "${period}s" "$period" || { result $sc FAIL "the periods are not set: $(tx_error)"; return; }

	# 300 AXM move to another validator, 1000 AXM leave: 500 AXM are below the requirement of a STARTER
	TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s37a staking redelegate "$v" "$v2" 300000000uaxm >/dev/null || fail="redelegate: $(tx_error)"
	[ -z "$fail" ] && { TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s37a staking unbond "$v" 1000000000uaxm >/dev/null || fail="unbond: $(tx_error)"; }
	[ -z "$fail" ] && { [ "$(ref_status "$a" | cut -d' ' -f1)" = STATUS_STARTER ] && [ "$(ref_status "$a" | cut -d' ' -f2)" != - ] ||
		fail="no downgrade is planned after the undelegation: $(ref_status "$a")"; }
	b0=$(balance "$a" uaxm)
	if [ -z "$fail" ]; then
		# a validator is away while the periods end, and replays those blocks when it returns
		k=$(smallest_validators 33 | head -1)
		node_stop "$k" KILL
		s37_done() { [ "$(balance "$a" uaxm)" = $((b0 + 900000000)) ] && [ "$(ref_status "$a")" = "STATUS_NEW -" ]; }
		until_ok $((period + 60)) s37_done || fail="after $((period + 60)) s: balance +$(($(balance "$a" uaxm) - b0)) (expected +900000000: 1000 AXM less the 10% burn), status $(ref_status "$a")"
		[ -z "$fail" ] && [ -n "$(q "$n" staking unbonding-delegation "$a" "$v" 2>/dev/null | jq -r '.unbond.entries[0].balance // empty')" ] && fail="the unbonding entry is still there"
		node_start "$k"
		wait_rejoin "$k" >/dev/null || fail="${fail:+$fail; }$k did not return"
		# after the redelegation matured, the stake moves on without waiting
		[ -z "$fail" ] && { TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait s37a staking redelegate "$v2" "$v" 100000000uaxm >/dev/null ||
			fail="a redelegation of redelegated stake after its time: $(tx_error)"; }
	fi
	s37_set "$ub" "$dp" || fail="${fail:+$fail; }the periods are not restored: $(tx_error)"
	[ -n "$fail" ] && { result $sc FAIL "$fail"; return; }
	say "$sc: 1000 AXM unbonded in $period s and 900 came back (10% burned); the STARTER with 500 AXM left became NEW at the planned time; $k was down meanwhile and caught up"
	finish $sc "$h0"
}

# s38_set <node> <index>: local settings that must not matter for consensus, different on every validator
s38_set() {
	python3 -I - "$(node_home "$1")/config/app.toml" "$2" <<'PY'
import re, sys
path, idx = sys.argv[1], int(sys.argv[2]) % 7
s = open(path).read()
def top(key, value):
    global s
    s, n = re.subn(r'(?m)^%s = .*$' % re.escape(key), '%s = %s' % (key, value), s, count=1)
    assert n == 1, key
def wasm(key, value):
    global s
    head, sep, rest = s.partition('\n[wasm]\n')
    assert sep, 'no [wasm] section'
    body, nxt, tail = rest.partition('\n[')
    body, n = re.subn(r'(?m)^%s = .*$' % re.escape(key), '%s = %s' % (key, value), body, count=1)
    if n == 0:
        body = '%s = %s\n' % (key, value) + body
    s = head + sep + body + nxt + tail
if idx == 0: top('pruning', '"everything"')
if idx == 1: top('pruning', '"nothing"')
if idx == 2: top('pruning', '"custom"'); top('pruning-keep-recent', '"50"'); top('pruning-interval', '"10"')
if idx == 3: top('iavl-disable-fastnode', 'true')
if idx == 4: top('iavl-cache-size', '1000')
if idx == 5: top('inter-block-cache', 'false')
if idx == 6: wasm('memory_cache_size', '16')
top('minimum-gas-prices', '"%suaxm"' % ('0.00%d' % idx if idx else '0'))
open(path, 'w').write(s)
print(['pruning everything', 'pruning nothing', 'pruning custom 50/10', 'no IAVL fast node', 'IAVL cache of 1000 nodes',
       'no inter-block cache', 'wasm memory cache of 16 MiB'][idx])
PY
}

s38() { # validators with different local settings (pruning, IAVL, caches, the wasm cache, the gas price) stay in consensus
	local sc=S38 h0 n i=0 set="" fail="" c
	mark_logs
	h0=$(network_height)
	for n in $(validators); do
		node_stop "$n"
		cp "$(node_home "$n")/config/app.toml" "$(node_home "$n")/config/app.toml.s38"
		set="$set $n: $(s38_set "$n" $i);"
		i=$((i + 1))
		node_start "$n"
		wait_rejoin "$n" >/dev/null || { fail="$n did not return with its settings"; break; }
	done
	if [ -z "$fail" ]; then
		# transactions of every kind the load does not make, then a contract query on every node at one height
		c=$(state_get CONTRACT)
		tx_wait gov staking delegate "$(state_get LOAD_VALOPER)" 2000000uaxm >/dev/null || fail="delegate: $(tx_error)"
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov distribution withdraw-rewards "$(state_get LOAD_VALOPER)" >/dev/null || fail="${fail:+$fail; }withdraw: $(tx_error)"
		TX_FEES="--fees 100000uaxm --gas 1000000" tx_wait gov wasm execute "$c" '{"user_errors_in_api_calls":{}}' >/dev/null || fail="${fail:+$fail; }a contract call: $(tx_error)"
		wait_blocks 40 300 || fail="${fail:+$fail; }the network does not make blocks"
		for n in $(validators); do contract_answers "$n" || fail="${fail:+$fail; }the contract does not answer on $n"; done
	fi
	for n in $(validators); do
		[ -f "$(node_home "$n")/config/app.toml.s38" ] || continue
		node_stop "$n"
		mv "$(node_home "$n")/config/app.toml.s38" "$(node_home "$n")/config/app.toml"
		node_start "$n"
		wait_rejoin "$n" >/dev/null || fail="${fail:+$fail; }$n did not return with its former settings"
	done
	[ -n "$fail" ] && { result $sc FAIL "$fail"; return; }
	say "$sc:$set"
	finish $sc "$h0"
}

# ---------- a contract of this chain on a live network (S33)

# probe_q <contract> <query>: the answer of axm-probe
probe_q() { q "$(api_node)" wasm contract-state smart "$1" "$2" | jq -c .data; }
# probe_tx <step> <args of tx_wait...>: one transaction of S33; the first failure is kept in PROBE_FAIL
probe_tx() {
	local step=$1
	shift
	[ -z "$PROBE_FAIL" ] || return 1
	TX_FEES="--fees 300000uaxm --gas 3000000" tx_wait "$@" >/dev/null || { PROBE_FAIL="$step: $(tx_error)"; return 1; }
}
# probe_is <step> <json> <jq filter>: the filter holds for the answer
probe_is() {
	[ -z "$PROBE_FAIL" ] || return 1
	echo "$2" | jqe "$3" >/dev/null 2>&1 || { PROBE_FAIL="$1: $(echo "$2" | cut -c1-250)"; return 1; }
}

s33() { # axm-probe: a contract built with cosmwasm_2_2 joins the referral tree, stakes, uses every capability
	local sc=S33 h0 dir=$LN_DIR/probe gz=$REPO/app/testdata/axm_probe.wasm.gz code code3 c child gov v a pub sig hash
	PROBE_FAIL=""
	mark_logs
	h0=$(network_height)
	mkdir -p "$dir"
	[ -f "$gz" ] || { result $sc FAIL "no $gz (tests/contracts/build.sh)"; return; }
	command -v openssl >/dev/null || { result $sc FAIL "needs openssl for the secp256r1 signature"; return; }
	gov=$(addr_of gov)
	v=$(state_get LOAD_VALOPER)
	# the same code with the next migrate version: the last byte of its custom section cw_migrate_version
	gunzip -c "$gz" | python3 -I -c 'import sys
d = sys.stdin.buffer.read()
assert d.endswith(b"cw_migrate_version2")
sys.stdout.buffer.write(d[:-1] + b"3")' >"$dir/probe-v3.wasm" || { result $sc FAIL "the code does not end with its migrate version"; return; }

	TX_FEES="--fees 700000uaxm --gas 7000000" tx_wait gov wasm store "$gz" >/dev/null || { result $sc FAIL "store: $(tx_error)"; return; }
	code=$(tx_value store_code code_id)
	TX_FEES="--fees 700000uaxm --gas 7000000" tx_wait gov wasm store "$dir/probe-v3.wasm" >/dev/null || { result $sc FAIL "store v3: $(tx_error)"; return; }
	code3=$(tx_value store_code code_id)
	probe_tx instantiate gov wasm instantiate "$code" '{}' --label axm-probe --admin "$gov" --amount 2000000000uaxm
	c=$(tx_value instantiate _contract_address)

	# the referral module from inside the contract: Any and Grpc, Stargate for the JSON form
	probe_is "outside the tree" "$(probe_q "$c" "{\"referral\":{\"address\":\"$c\"}}")" '.exists == false and .exists_stargate == false'
	probe_tx "a delegation outside the tree passed" gov bank send gov "$c" 1uaxm
	if [ -z "$PROBE_FAIL" ] && TX_FEES="--fees 300000uaxm --gas 3000000" tx_wait gov wasm execute "$c" \
		"{\"dispatch\":{\"msgs\":[{\"staking\":{\"delegate\":{\"validator\":\"$v\",\"amount\":{\"denom\":\"uaxm\",\"amount\":\"1000000\"}}}}]}}" >/dev/null; then
		PROBE_FAIL="the contract delegated before it joined the referral tree"
	fi
	probe_tx register gov wasm execute "$c" "{\"register_referral\":{\"referrer\":\"$gov\"}}"
	probe_is "after the registration" "$(probe_q "$c" "{\"referral\":{\"address\":\"$c\"}}")" \
		".exists and .exists_stargate and .referrer == \"$gov\" and .status == 1 and .status_stargate == \"STATUS_NEW\" and .active == false"
	probe_tx delegate gov wasm execute "$c" \
		"{\"dispatch\":{\"msgs\":[{\"staking\":{\"delegate\":{\"validator\":\"$v\",\"amount\":{\"denom\":\"uaxm\",\"amount\":\"1200000000\"}}}}]}}"
	a=$(q "$(api_node)" referral get "$c" | jq -r '.info.self_delegated')
	probe_is "after the delegation" "$(probe_q "$c" "{\"referral\":{\"address\":\"$c\"}}")" \
		".active and .status == 2 and .status_stargate == \"STATUS_STARTER\" and .self_delegated == \"$a\""
	probe_tx "burn a partner fee" gov wasm execute "$c" '{"burn_partner_fee":{"amount":[{"denom":"uaxm","amount":"1000000"}]}}'

	# one query per capability, the crypto of cosmwasm_2_1 in the host
	for a in a b c; do probe_tx "store $a" gov wasm execute "$c" "{\"store\":{\"key\":\"$a\",\"value\":\"$a$a\"}}"; done
	# a network without the metadata of uaxm (mainnet has none) answers DenomMetadata with an error
	if q "$(api_node)" bank denom-metadata uaxm | jqe '.metadata.base == "uaxm"' >/dev/null 2>&1; then
		a='.errors == [] and .denom_metadata != ""'
	else
		a='(.errors | length) == 1 and (.errors[0] | startswith("denom_metadata:"))'
	fi
	probe_is capabilities "$(probe_q "$c" "{\"capabilities\":{\"validator\":\"$v\"}}")" \
		"$a and .all_denom_metadata == $(q "$(api_node)" bank denoms-metadata | jq '.metadatas | length') and .bonded_denom == \"uaxm\" and .code_creator == \"$gov\" and (.delegations | length) == 1 and .delegator_validators == [\"$v\"]
		and .storage_keys == [\"kv/a\", \"kv/b\", \"kv/c\"] and .storage_values == [\"aa\", \"bb\", \"cc\"] and (.supply | endswith(\"uaxm\"))
		and .withdraw_address == \"$c\" and (.validators | length) > 0 and .referral_params_bytes > 0 and (.code_checksum | length) == 64"
	probe_is "BLS12-381" "$(probe_q "$c" '{"bls":{}}')" '.errors == [] and .pairing_holds and .wrong_pairing_refused and .hashed_g1_pairing_holds'
	openssl ecparam -name prime256v1 -genkey -noout -out "$dir/p256.pem" 2>/dev/null
	printf 'signed for axm-probe' >"$dir/message"
	openssl dgst -sha256 -sign "$dir/p256.pem" -out "$dir/sig.der" "$dir/message"
	pub=$(openssl ec -in "$dir/p256.pem" -pubout -outform DER 2>/dev/null | tail -c 65 | base64 -w0)
	hash=$(openssl dgst -sha256 -binary "$dir/message" | base64 -w0)
	# r and s of the DER signature as 64 bytes, s in the lower half of the order
	sig=$(python3 -I -c 'import base64, sys
d = open(sys.argv[1], "rb").read()
n = 0xFFFFFFFF00000000FFFFFFFFFFFFFFFFBCE6FAADA7179E84F3B9CAC2FC632551
pos = 2 + (d[1] & 0x7F if d[1] & 0x80 else 0)
out = []
for _ in range(2):
    size = d[pos + 1]
    out.append(int.from_bytes(d[pos + 2:pos + 2 + size], "big"))
    pos += 2 + size
out[1] = min(out[1], n - out[1])
print(base64.b64encode(b"".join(x.to_bytes(32, "big") for x in out)).decode())' "$dir/sig.der")
	probe_is secp256r1 "$(probe_q "$c" "{\"secp256r1\":{\"hash\":\"$hash\",\"signature\":\"$sig\",\"public_key\":\"$pub\"}}")" '.errors == [] and .verifies and .recovers'
	probe_is "secp256r1 of another message" "$(probe_q "$c" "{\"secp256r1\":{\"hash\":\"$(printf other | openssl dgst -sha256 -binary | base64 -w0)\",\"signature\":\"$sig\",\"public_key\":\"$pub\"}}")" \
		'.verifies == false and .recovers == false'

	# replies with payloads and typed responses (cosmwasm_2_0); the third message is not allowed and its reply says so
	probe_tx "submessages" gov wasm execute "$c" "{\"dispatch\":{\"reply\":true,\"msgs\":[
		{\"bank\":{\"send\":{\"to_address\":\"$gov\",\"amount\":[{\"denom\":\"uaxm\",\"amount\":\"1\"}]}}},
		{\"staking\":{\"delegate\":{\"validator\":\"$v\",\"amount\":{\"denom\":\"uaxm\",\"amount\":\"5000000\"}}}},
		{\"any\":{\"type_url\":\"/cosmos.bank.v1beta1.MsgSend\",\"value\":\"\"}}]}}"
	probe_is replies "$(probe_q "$c" '{"replies":{}}')" 'length == 3 and .[0].ok and .[0].msg_responses == ["/cosmos.bank.v1beta1.MsgSendResponse"]
		and .[1].ok and .[1].msg_responses == ["/axiome.staking.v1beta1.MsgDelegateResponse"] and (.[2].ok | not) and .[2].error != ""
		and ([.[].payload | @base64d] == ["payload 1", "payload 2", "payload 3"])'

	# Instantiate2 at the address the contract computed (cosmwasm_1_2), the migrate version of the old code (cosmwasm_2_2)
	probe_tx instantiate2 gov wasm execute "$c" "{\"instantiate2\":{\"code_id\":$code,\"salt\":\"$(printf 's33 salt' | base64 -w0)\"}}"
	child=$(tx_value instantiate _contract_address)
	[ -z "$PROBE_FAIL" ] && [ "$child" != "$(tx_value wasm predicted)" ] && PROBE_FAIL="instantiate2 made $child, the contract computed $(tx_value wasm predicted)"
	probe_is "before a migration" "$(probe_q "$c" '{"migration":{}}')" '. == null'
	probe_tx migrate gov wasm migrate "$c" "$code3" '{}'
	probe_is "after the migration" "$(probe_q "$c" '{"migration":{}}')" ".sender == \"$gov\" and .old_migrate_version == 2"

	[ -n "$PROBE_FAIL" ] && { result $sc FAIL "$PROBE_FAIL"; return; }
	say "$sc: codes $code and $code3, contract $c: referral tree, staking, 10 capabilities, replies, instantiate2 $child, migration"
	finish $sc "$h0"
}

run_scenario() {
	case $1 in
	S1) s1 ;; S2) s2 ;; S3) s3 ;; S4) s4 ;; S5) s5 ;; S6) s6 S6 ;; S7) s7 ;;
	S8) s6 S8 ;; S9) s9 ;; S10) s10 ;; S11) s11 ;;
	S12) s12 ;; S13) s13 ;; S14) s14 ;; S15) s15 ;; S16) s16 ;; S17) s17 ;; S18) s18 ;; S19) s19 ;;
	S22) s22 ;;
	S23) s23 ;; S24) s24 ;; S25) s25 ;;
	S28) s28 ;; S29) s29 ;; S30) s30 ;; S31) s31 ;; S32) s32 ;; S33) s33 ;; S34) s34 ;; S35) s35 ;; S36) s36 ;; S37) s37 ;; S38) s38 ;;
	*) declare -F extra_scenario >/dev/null && extra_scenario "$1" || die "unknown scenario $1" ;;
	esac
}

# run_variant <G1..G4|F1|F2>: the whole matrix for one start configuration
run_variant() {
	local v=$1 s
	case $v in
	G1) init_fresh G1 old 1 ;;
	G2) init_fresh G2 old 1000000 ;;
	G3) init_fresh G3 new 1000000 ;;
	G4) init_fork ;;
	F1) init_fresh F1 old 1 ;;
	F2) init_fork F2 ;;
	*) die "unknown variant $v" ;;
	esac
	up
	wait_blocks 5 300
	setup_contract
	load_start
	case $v in F*)
		# the migration through an export, the contracts across it, then everything that could break a network
		# started above height 1, then the fallback to the old network
		for s in S1 S15 S25; do run_scenario $s; done
		# the wallets of CosmJS against v2.2.1: it refuses their amino signature of a contract message
		[ -n "${JS_MODULES:-}" ] && run_scenario S32
		run_scenario S12
		if [ "$(state_get PHASE)" = F ]; then
			for s in S13 S25 S16 S17 S31 S18; do run_scenario $s; done
			declare -F extra_scenarios >/dev/null && extra_scenarios "$v" F
			# the builds with and without the query gas reporting together, if MIXED_BIN names the second
			[ -n "${MIXED_BIN:-}" ] && run_scenario S22
			for s in S1 S3 S2 S4 S5 S10 S6 S7; do run_scenario $s; done
			# the validators of a fork of mainnet have no operator keys here to unjail with
			[ "$v" = F1 ] && run_scenario S23
			run_scenario S24
			[ -n "${JS_MODULES:-}" ] && run_scenario S32
			# a contract built for this chain with the capabilities of CosmWasm 2
			run_scenario S33
			[ "$v" = F1 ] && run_scenario S30
			# the messages no other scenario sends, what the chain does by time, validators with different settings
			for s in S36 S37 S38; do run_scenario $s; done
			# IBC with a second chain, then the next upgrade in place with the channel open, and state sync above it
			[ -n "${RLY:-}" ] && run_scenario S29
			[ -n "${HERMES:-}" ] && run_scenario S34
			[ -n "${HERMES:-}" ] && [ -n "${OSMOSISD:-}" ] && run_scenario S35
			if [ -x "${NEXT_BIN:-$LN_DIR/bin/axmd-next}" ]; then
				for s in S28 S10 S1 S6; do run_scenario $s; done
			fi
			run_scenario S14
			[ "$(state_get PHASE)" = R ] && for s in S19 S31; do run_scenario $s; done
		fi
		down
		print_results "$v"
		return
		;;
	esac
	if [ "$v" = G3 ]; then
		for s in S1 S33 S36 S37 S38 S2 S3 S4 S5 S6 S7; do run_scenario $s; done
	else
		if [ "$v" = G1 ]; then
			for s in S1 S2 S3 S4 S5 S6 S7; do run_scenario $s; done
		else
			# a single restart first shows the IAVL #943 divergence, the full restart heals it
			for s in S1 S3 S5 S2 S4 S6 S7; do run_scenario $s; done
		fi
		state_set PHASE U
		run_scenario S9
		for s in S10 S1 S33 S8 S7; do run_scenario $s; done
	fi
	run_scenario S11
	for s in S1 S2 S6; do run_scenario $s; done
	down
	print_results "$v"
}

print_results() {
	[ -f "$RESULTS" ] || return 0
	# aligned where there is column(1): a minimal system does not have it
	awk -F'\t' -v v="${1:-}" 'v == "" || $2 == v' "$RESULTS" | cut -f2-7 |
		if command -v column >/dev/null; then column -t -s $'\t'; else cat; fi
}

# scenarios of your own in extra/*.sh, if there are any (README.md, "Files"). extra_scenario <name> runs one by its
# name and fails for a name it does not know; extra_scenarios <variant> <phase> runs those of the matrix at their
# place in it
for extra in "$HERE"/extra/*.sh; do
	# shellcheck source=/dev/null
	[ -f "$extra" ] && . "$extra"
done
unset extra
