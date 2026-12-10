# Shared helpers of the localnet harness. Sourced by localnet.sh.
# shellcheck shell=bash

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)

LN_DIR=${LOCALNET_DIR:-$HOME/axm-localnet}
# v2.2.1, the release of mainnet axiome-1 (README.md, "Binaries")
OLD_BIN=${OLD_BIN:-$REPO/builds/v2.2.1/axmd}
OLD_LIBWASMVM=1.5.0 # the libwasmvm of v2.2.1 and of mainnet axiome-1
NEW_BIN=${NEW_BIN:-$LN_DIR/bin/axmd-new}
# go on PATH, else the newest Go installed by golang.org/dl in ~/sdk
GO=${GO:-$(command -v go || ls -d "$HOME"/sdk/go*/bin/go 2>/dev/null | sort -V | tail -1)}
# devnet (localnet.sh devnet) is lighter unless these are set: one validator, no snapshots
DEVNET_POWERS=${POWERS:-10}
DEVNET_FORK_VALIDATORS=${FORK_VALIDATORS:-1}
DEVNET_SNAPSHOT_INTERVAL=${SNAPSHOT_INTERVAL:-0}
UPGRADE_NAME=${UPGRADE_NAME:-v2.3.0}
# the x/vote plan with which S12 halts the local old network before the move through an export; no binary
# has a handler for it, so every node stops at its height
FORK_PLAN=${FORK_PLAN:-2.3.0-fork}
# seconds between building the migrated genesis and its genesis time
FORK_DELAY=${FORK_DELAY:-180}
FORK_EXPORT=${FORK_EXPORT:-} # an export of mainnet axiome-1 made by v2.2.1, for G4, F2 and `devnet fork`
FORK_VALIDATORS=${FORK_VALIDATORS:-5} # the two smallest of the top 5 hold 32%, below a third
# voting power of the validators of a fresh network, in units of 10 000 AXM
read -r -a POWERS <<<"${POWERS:-20 20 15 15 10 10 10}"
PORT_BASE=${PORT_BASE:-31000}
SNAPSHOT_INTERVAL=${SNAPSHOT_INTERVAL:-50}
VOTE_ADDR=axm14vn5ga9x42pvzqxamjnrjal6ed2k7eh5zlyc58 # module account of x/vote, the authority of every module
KEYS=$LN_DIR/keys
NODES_DIR=$LN_DIR/nodes
STATE=$LN_DIR/net.env
RESULTS=$LN_DIR/results.tsv
FEES="--fees 30000uaxm --gas 300000"

# ---------- output and state

say() { printf '%s %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
die() { say "ERROR: $*"; exit 1; }

state_get() { [ -f "$STATE" ] && grep -E "^$1=" "$STATE" | tail -1 | cut -d= -f2-; }
state_set() {
	mkdir -p "$LN_DIR"
	touch "$STATE"
	grep -vE "^$1=" "$STATE" >"$STATE.tmp" || true
	echo "$1=$2" >>"$STATE.tmp"
	mv "$STATE.tmp" "$STATE"
}

# result <scenario> <PASS|FAIL> <detail>: records the outcome and compares it with the
# expectation given by expect_<variant> in scenarios.sh
result() {
	local sc=$1 status=$2 detail variant phase expected verdict
	detail=$(printf '%s' "$3" | tr '\t\n' '  ' | cut -c1-400) # one line per result
	variant=$(state_get VARIANT)
	phase=$(state_get PHASE)
	expected=$(expected_result "$variant" "$phase" "$sc")
	if [ "$status" = "$expected" ]; then verdict=as-expected; else verdict=UNEXPECTED; fi
	printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$(date +%F\ %T)" "$variant" "$phase" "$sc" "$status" "$verdict" "$detail" >>"$RESULTS"
	say "RESULT $variant/$phase $sc: $status ($verdict, expected $expected) — $detail"
}

# ---------- nodes

validators() {
	local n i
	n=$(state_get VALIDATORS)
	for ((i = 1; i <= n; i++)); do echo "val$i"; done
}
# full nodes: rpc1 and rpc2, rpc1 alone in a devnet (RPC_SET when the network is created)
RPC_SET="rpc1 rpc2"
rpc_nodes() {
	local r
	r=$(state_get RPC_NODES)
	echo "${r:-rpc1 rpc2}" | tr ' ' '\n'
}
all_nodes() {
	validators
	rpc_nodes
}

node_home() { echo "$NODES_DIR/$1"; }
node_idx() {
	case $1 in
	val*) echo "${1#val}" ;;
	rpc*) echo $((20 + ${1#rpc})) ;;
	join*) echo $((30 + ${1#join})) ;;
	ibcb) echo 40 ;; # the other chain of the IBC scenario
	osmo) echo 35 ;; # the local Osmosis of S35
	*) die "unknown node $1" ;;
	esac
}
port() { # port <node> <p2p|rpc|proxy|grpc|api>
	local base
	base=$((PORT_BASE + $(node_idx "$1") * 10))
	case $2 in p2p) echo $base ;; rpc) echo $((base + 1)) ;; proxy) echo $((base + 2)) ;; grpc) echo $((base + 3)) ;; api) echo $((base + 4)) ;; esac
}
# jqe <jq arguments>: true if the last value the filter gives is neither false nor null; false if it gives none.
# This is `jq -e`, which jq 1.6 (Ubuntu 20.04 and 22.04, Debian 12) gets wrong: with no output at all, an empty
# input or a select() that matches nothing, it exits with 0
jqe() {
	local out
	out=$(jq "$@" 2>/dev/null) || return 1
	case ${out##*$'\n'} in "" | false | null) return 1 ;; esac
}
rpc_url() { echo "http://127.0.0.1:$(port "$1" rpc)"; }
api_url() { echo "http://127.0.0.1:$(port "$1" api)"; } # REST, enabled by S22 and devnet
bin_of() { readlink -f "$(node_home "$1")/axmd"; }

# check_old_bin: OLD_BIN runs with the libwasmvm of v2.2.1. The release binary loads
# /lib/libwasmvm.x86_64.so unless LD_LIBRARY_PATH names another directory; with another
# version the old network would compute other gas than mainnet, or fail on contracts.
check_old_bin() {
	local v
	[ -x "$OLD_BIN" ] || die "v2.2.1 binary $OLD_BIN not found: set OLD_BIN (README.md, \"Binaries\")"
	v=$("$OLD_BIN" q wasm libwasmvm-version 2>&1) || die "$OLD_BIN does not run: $(echo "$v" | head -c 300)"
	[ "$v" = "$OLD_LIBWASMVM" ] || die "$OLD_BIN loads libwasmvm $v, v2.2.1 needs $OLD_LIBWASMVM (README.md, \"Binaries\")"
}

# use_bin <node> <old|new>
use_bin() {
	local b
	case $2 in old) b=$OLD_BIN ;; new) b=$NEW_BIN ;; *) b=$2 ;; esac
	ln -sfn "$b" "$(node_home "$1")/axmd"
}

pid_of() { cat "$(node_home "$1")/pid" 2>/dev/null; }
running() {
	local p
	p=$(pid_of "$1")
	[ -n "$p" ] && kill -0 "$p" 2>/dev/null
}
running_nodes() {
	local n
	for n in $(all_nodes) join1; do
		[ -d "$(node_home "$n")" ] && running "$n" && echo "$n"
	done
}

# spawn <pidfile> <logfile> <cmd...>: runs a detached process that records its own pid
# (setsid may fork, so $! is not the pid of the process)
spawn() {
	local pidf=$1 logf=$2 i
	shift 2
	rm -f "$pidf"
	setsid bash -c 'echo $$ >"$1"; log=$2; shift 2; exec "$@" >>"$log" 2>&1 </dev/null' _ "$pidf" "$logf" "$@" >/dev/null 2>&1 </dev/null &
	# not a job of this shell: a plain `wait` must not wait for the nodes
	disown $! 2>/dev/null
	for ((i = 0; i < 50; i++)); do
		[ -s "$pidf" ] && return 0
		sleep 0.1
	done
	return 1
}

# node_start <node>: extra flags of `axmd start` come from <home>/start-flags
node_start() {
	local h flags=()
	h=$(node_home "$1")
	running "$1" && return 0
	[ -f "$h/start-flags" ] && read -r -a flags <"$h/start-flags"
	echo "=== start $(date +%T) bin=$(basename "$(bin_of "$1")") ${flags[*]}" >>"$h/node.log"
	spawn "$h/pid" "$h/node.log" "$h/axmd" start --home "$h" "${flags[@]}"
}

# stop_nodes [INT|KILL] <nodes...>: stops nodes in parallel
stop_nodes() {
	local sig=INT n pids=()
	case ${1:-} in INT | KILL) sig=$1 && shift ;; esac
	for n in "$@"; do
		node_stop "$n" "$sig" &
		pids+=($!)
	done
	[ ${#pids[@]} -gt 0 ] && wait "${pids[@]}"
	return 0
}

# node_stop <node> [INT|KILL]
node_stop() {
	local p i sig=${2:-INT}
	p=$(pid_of "$1")
	[ -z "$p" ] && return 0
	kill -"$sig" "$p" 2>/dev/null
	for ((i = 0; i < 120; i++)); do
		kill -0 "$p" 2>/dev/null || break
		sleep 0.5
	done
	kill -0 "$p" 2>/dev/null && kill -9 "$p" 2>/dev/null
	rm -f "$(node_home "$1")/pid"
}

status_of() { curl -s -m 3 "$(rpc_url "$1")/status"; }
# block_max_gas: the block gas limit of the network, from the consensus params of a running node. A node that does
# not answer, or answers with an error between two blocks, is asked again: `--gas` with anything but a number is a
# gas limit of 0 for the client, which reports no error
block_max_gas() {
	local n g i
	for ((i = 0; i < 30; i++)); do
		for n in $(running_nodes); do
			g=$(curl -s -m 5 "$(rpc_url "$n")/consensus_params" | jq -r '.result.consensus_params.block.max_gas // empty' 2>/dev/null)
			[[ "$g" =~ ^-?[0-9]+$ ]] && { echo "$g"; return 0; }
		done
		sleep 1
	done
	return 1
}
# height <node>: 0 when the node is down or its RPC does not answer
height() {
	local h
	h=$(status_of "$1" | jq -r '.result.sync_info.latest_block_height // 0' 2>/dev/null)
	echo "${h:-0}"
}
catching_up() { status_of "$1" | jq -r '.result.sync_info.catching_up' 2>/dev/null; }

# network_height: the highest height among running nodes
network_height() {
	local n h max=0
	for n in $(running_nodes); do
		h=$(height "$n")
		[ "${h:-0}" -gt "$max" ] && max=$h
	done
	echo $max
}

# wait_height <node> <height> [timeout s]
wait_height() {
	local i t=${3:-300}
	for ((i = 0; i < t; i++)); do
		[ "$(height "$1")" -ge "$2" ] && return 0
		sleep 1
	done
	return 1
}

# wait_blocks <n>: waits until the network advances n blocks
wait_blocks() {
	local start
	start=$(network_height)
	for ((i = 0; i < ${2:-300}; i++)); do
		[ "$(network_height)" -ge $((start + $1)) ] && return 0
		sleep 1
	done
	return 1
}

# wait_synced <node> [timeout s]: caught up and within 2 blocks of the network
wait_synced() {
	local i t=${2:-300} h nh
	for ((i = 0; i < t; i++)); do
		if running "$1" && [ "$(catching_up "$1")" = false ]; then
			h=$(height "$1")
			nh=$(network_height)
			[ "$h" -gt 0 ] && [ $((nh - h)) -le 2 ] && return 0
		fi
		sleep 1
	done
	return 1
}

# ---------- logs

# mark_logs: remembers the log size of every node, so that checks read only what came after
# (a diverged node writes megabytes of errors; tail -c seeks instead of reading the whole log)
mark_logs() {
	local n h
	for n in $(all_nodes) join1; do
		h=$(node_home "$n")
		[ -f "$h/node.log" ] && stat -c %s "$h/node.log" >"$h/log.mark"
	done
}
new_log() {
	local h m
	h=$(node_home "$1")
	[ -f "$h/node.log" ] || return 0
	m=$(cat "$h/log.mark" 2>/dev/null || echo 0)
	tail -c +$((m + 1)) "$h/node.log" | sed 's/\x1b\[[0-9;]*m//g'
}
# log_failures [nodes...]: prints fatal log lines (consensus failure, panic) since the last mark.
# Two panics are not counted, both "panic: leveldb: closed" of a node that is being stopped: the stores are closed
# in order before them, and the node starts again as after a clean stop.
# - in pruning.(*Manager).HandleSnapshotHeight of cosmossdk.io/store: the node was stopped while it wrote a
#   snapshot, and baseapp closes the database under the snapshot goroutine;
# - in store.(*BlockStore) of CometBFT, after its "Closing blockstore": a goroutine of the consensus reactor
#   (queryMaj23Routine) reads a commit from the block store the node has just closed.
log_failures() {
	local n nodes=("$@")
	[ ${#nodes[@]} -eq 0 ] && read -r -a nodes <<<"$(all_nodes | tr '\n' ' ')"
	for n in "${nodes[@]}"; do
		new_log "$n" | awk '
			function flush() { if (held != "") { print held; held = "" } }
			/^=== start / { closing = 0 }
			/Closing blockstore/ { closing = 1 }
			/^panic: leveldb: closed/ { flush(); held = $0; left = 4; next }
			held != "" {
				if ($0 ~ /pruning\.\(\*Manager\)\.HandleSnapshotHeight/) held = ""
				else if (closing && $0 ~ /cometbft\/store\.\(\*BlockStore\)\./) held = ""
				else if (--left == 0) flush()
			}
			/CONSENSUS FAILURE|^panic:|wrong Block.Header/ { print }
			END { flush() }' | head -2 | sed "s/^/$n: /"
	done
}

# ---------- consensus checks

# check_consensus [blocks]: app hash and last results hash must agree between the running
# nodes for the last <blocks> heights (heights a node does not have are skipped)
check_consensus() {
	local blocks=${1:-20} nodes to from h n ref cur bad=0
	read -r -a nodes <<<"$(running_nodes | tr '\n' ' ')"
	to=$(network_height)
	for n in "${nodes[@]}"; do
		h=$(height "$n")
		[ "$h" -lt "$to" ] && to=$h
	done
	from=$((to - blocks + 1))
	[ "$from" -lt 1 ] && from=1
	for ((h = from; h <= to; h++)); do
		ref=""
		for n in "${nodes[@]}"; do
			cur=$(curl -s -m 3 "$(rpc_url "$n")/block?height=$h" | jq -r '.result.block.header | "\(.app_hash) \(.last_results_hash)"' 2>/dev/null)
			[ -z "$cur" ] || [ "$cur" = "null null" ] && continue
			if [ -z "$ref" ]; then
				ref=$cur
			elif [ "$cur" != "$ref" ]; then
				say "mismatch at height $h: $n has $cur, others $ref"
				bad=1
			fi
		done
	done
	echo "heights $from-$to on ${#nodes[@]} nodes"
	return $bad
}

# jailed_validators: local validator nodes whose validator is jailed (the fork jails every
# mainnet validator without a local node on purpose)
jailed_validators() {
	local vals n pk
	vals=$(q "$(api_node)" staking validators)
	for n in $(validators); do
		pk=$(jq -r .pub_key.value "$(node_home "$n")/config/priv_validator_key.json")
		echo "$vals" | jqe --arg pk "$pk" '.validators[] | select((.consensus_pubkey.key // .consensus_pubkey.value) == $pk and .jailed == true)' >/dev/null 2>&1 && echo "$n"
	done
}

# signs <node>: whether the validator signed one of the last 5 blocks
signs() {
	local addr h i
	addr=$(jq -r .address "$(node_home "$1")/config/priv_validator_key.json")
	h=$(network_height)
	for ((i = 0; i < 5; i++)); do
		curl -s -m 3 "$(rpc_url rpc1)/commit?height=$((h - i))" |
			jqe --arg a "$addr" '.result.signed_header.commit.signatures[] | select(.validator_address == $a and .block_id_flag == 2)' >/dev/null 2>&1 && return 0
	done
	return 1
}
# signs_within <node> <blocks>: the node signs one of the next blocks. A validator that ends a long
# InitChain a few seconds after the others misses the first blocks of a new network.
signs_within() {
	local b # not i: wait_blocks sets i, which is not local there
	for ((b = 0; b < $2; b++)); do
		signs "$1" && return 0
		wait_blocks 1 30
	done
	return 1
}

# ---------- client

# first running rpc node, to send queries and transactions to
api_node() {
	local n
	for n in rpc1 rpc2 $(validators); do running "$n" && echo "$n" && return; done
}
q() {
	local n=$1
	shift
	"$(bin_of "$n")" q "$@" --node "tcp://127.0.0.1:$(port "$n" rpc)" -o json 2>/dev/null
}
# tx <key> <args...>: signs with the local keyring and broadcasts to the api node;
# TX_FEES overrides the default fee and gas
tx() {
	local key=$1 n
	shift
	n=$(api_node)
	# shellcheck disable=SC2086
	"$(bin_of "$n")" tx "$@" --from "$key" --keyring-backend test --keyring-dir "$KEYS" \
		--chain-id "$(state_get CHAIN_ID)" --node "tcp://127.0.0.1:$(port "$n" rpc)" -y -o json ${TX_FEES:-$FEES} 2>&1
}
# tx_wait <key> <args...>: broadcasts and waits for inclusion (TX_WAIT seconds, 30 by default).
# Prints {code, height, raw_log} and leaves the full result in TX_JSON; fails unless the tx
# succeeded, at once if CheckTx rejected it.
tx_wait() {
	local out h i n
	out=$(tx "$@")
	h=$(echo "$out" | jq -r .txhash 2>/dev/null)
	if [ -z "$h" ] || [ "$h" = null ]; then
		TX_JSON="{\"code\":-1,\"raw_log\":$(echo "$out" | head -c 300 | jq -Rs .)}"
		echo "$TX_JSON"
		return 1
	fi
	if [ "$(echo "$out" | jq -r '.code // 0')" != 0 ]; then
		TX_JSON=$out
		echo "$TX_JSON" | jq -c '{code, height, raw_log: (.raw_log | .[0:200])}'
		return 1
	fi
	n=$(api_node)
	for ((i = 0; i < ${TX_WAIT:-30}; i++)); do
		if TX_JSON=$(q "$n" tx "$h") && [ -n "$TX_JSON" ]; then
			echo "$TX_JSON" | jq -c '{code, height, raw_log: (.raw_log | .[0:200])}'
			[ "$(echo "$TX_JSON" | jq -r .code)" = 0 ]
			return
		fi
		sleep 1
	done
	TX_JSON='{"code":-2,"raw_log":"not included"}'
	echo "$TX_JSON"
	return 1
}
# addr_of <key>: with NEW_BIN where there is no v2.2.1 binary (a devnet)
addr_of() {
	"$OLD_BIN" keys show "$1" -a --keyring-backend test --keyring-dir "$KEYS" 2>/dev/null ||
		"$NEW_BIN" keys show "$1" -a --keyring-backend test --keyring-dir "$KEYS" 2>/dev/null
}
