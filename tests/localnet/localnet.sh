#!/usr/bin/env bash
# Multi-validator local network for upgrade, restart and state sync tests. See README.md.

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
# shellcheck source=genesis.sh
. "$HERE/genesis.sh"
# shellcheck source=scenarios.sh
. "$HERE/scenarios.sh"

usage() {
	cat <<EOF
usage: localnet.sh <command> [args]

  build                      build the v2.3.0 binary of this checkout into \$LOCALNET_DIR/bin
  build-next                 the same with a handler for one more upgrade, for S28 (\$LOCALNET_DIR/bin/axmd-next)
  run <G1..G4|F1|F2>         the whole matrix for one start configuration (see README.md)
  devnet [fork]              a network on v2.3.0 that stays up for development (fork: with the state of FORK_EXPORT)
  info                       chain-id, endpoints, keys and example commands of the current network

  init <G1..G4|F1|F2>        create a network (removes the previous one)
  up | down                  start / stop every node
  start|stop|kill <node>     one node: val1.., rpc1, rpc2, join1
  use <node> <old|new>       switch the binary of a node
  status                     heights, sync state and binaries
  contract                   deploy the hackatom test contract
  load start|stop            background transaction load
  scenario <S1..S38>...      run scenarios on the current network
  phase <A|U|B|X|F|R>        set the phase the expectations refer to
  results [variant]          recorded results
  detach <command> [args]    run a command in the background, log in \$LOCALNET_DIR/run.log
  clean                      stop everything and remove the network

environment (README.md): LOCALNET_DIR ($LN_DIR), OLD_BIN ($OLD_BIN), NEW_BIN, MIXED_BIN,
             GO (${GO:-not found}), FORK_EXPORT, FORK_VALIDATORS ($FORK_VALIDATORS), POWERS ("${POWERS[*]}"),
             PORT_BASE ($PORT_BASE)
EOF
}

# devnet [fork]: a network on v2.3.0 for development that stays up: no load, no scenarios, REST and gRPC on rpc1.
# Fresh: DEVNET_POWERS validators at height 1; fork: the mainnet export of FORK_EXPORT with DEVNET_FORK_VALIDATORS
# local validators, migrated as for axiome-3 and started on v2.3.0 at the export height. One full node, rpc1; no
# snapshots unless SNAPSHOT_INTERVAL is set.
devnet() {
	local n ih
	RPC_SET=rpc1
	SNAPSHOT_INTERVAL=$DEVNET_SNAPSHOT_INTERVAL
	case ${1:-} in
	"")
		read -r -a POWERS <<<"$DEVNET_POWERS"
		init_fresh DEV new 1
		;;
	fork)
		FORK_VALIDATORS=$DEVNET_FORK_VALIDATORS
		init_fork DEV new
		;;
	*) die "usage: localnet.sh devnet [fork]" ;;
	esac
	api_config rpc1 0
	for n in $(all_nodes); do node_start "$n"; done
	# InitChain of a mainnet fork compiles every contract code: minutes before the first block
	ih=$(state_get INITIAL_HEIGHT)
	say "waiting for block $((ih + 2))"
	wait_height rpc1 $((ih + 2)) 1800 || die "the network does not produce blocks: $(log_failures | head -2)"
	for n in $(all_nodes); do wait_synced "$n" 120 || say "$n is not synced"; done
	info
}

# info: what a client needs to use the current network. LOCALNET_CMD: how a wrapper wants its commands shown
info() {
	local chain b n=rpc1 api keys name addr bal up=no
	chain=$(state_get CHAIN_ID)
	[ -n "$chain" ] || die "no network in $LN_DIR"
	b=$(bin_of $n)
	running $n && up=yes
	api=$(awk '/^\[api\]/ { f = 1; next } /^\[/ { f = 0 } f && /^enable *=/ { print $3; exit }' "$(node_home $n)/config/app.toml")
	echo "chain-id  $chain ($(state_get VARIANT), validators: $(validators | paste -sd' '), full nodes: $(rpc_nodes | paste -sd' '))"
	echo "status    $([ $up = yes ] && echo "running, height $(height $n)" || echo "$n is not running")"
	echo "binary    $b"
	echo "RPC       $(rpc_url $n)  (--node tcp://127.0.0.1:$(port $n rpc))"
	if [ "$api" = true ]; then echo "REST      $(api_url $n)"; else echo "REST      off (localnet.sh devnet enables it)"; fi
	echo "gRPC      127.0.0.1:$(port $n grpc)  (plaintext)"
	echo "keyring   --keyring-backend test --keyring-dir $KEYS  (mnemonics: $KEYS/<name>.mnemonic)"
	echo "accounts  (gov is the government of x/vote; the funded ones are top-level accounts of the referral tree,"
	echo "          which an account must join before it delegates)"
	keys=$("$b" keys list --keyring-backend test --keyring-dir "$KEYS" --output json 2>/dev/null)
	echo "$keys" | jq -r '.[] | "\(.name) \(.address)"' 2>/dev/null | sort -V | while read -r name addr; do
		bal=""
		[ $up = yes ] && bal=$(q $n bank balances "$addr" | jq -r '[.balances[]? | select(.denom == "uaxm") | .amount][0] // "0"' | LC_ALL=C awk '{ printf "%.6f AXM", $1 / 1e6 }')
		printf '  %-8s %s  %s\n' "$name" "$addr" "$bal"
	done
	addr=$(addr_of user2)
	cat <<EOF
examples
  $b q bank balances $addr --node tcp://127.0.0.1:$(port $n rpc)
  $b tx bank send user1 $addr 1000000uaxm --from user1 --keyring-backend test --keyring-dir $KEYS \\
    --chain-id $chain --node tcp://127.0.0.1:$(port $n rpc) --fees 30000uaxm --gas 300000 -y
  $b tx wasm store contract.wasm --from user1 --keyring-backend test --keyring-dir $KEYS \\
    --chain-id $chain --node tcp://127.0.0.1:$(port $n rpc) --fees 400000uaxm --gas 4000000 -y
  curl -s $(api_url $n)/cosmos/bank/v1beta1/balances/$addr
stop, start again, remove (the state stays until clean)
  ${LOCALNET_CMD:-LOCALNET_DIR=$LN_DIR PORT_BASE=$PORT_BASE $HERE/localnet.sh} down | up | clean
EOF
}

status() {
	local n
	printf '%-7s %-8s %-10s %-12s %s\n' node running height catching_up binary
	for n in $(all_nodes) join1; do
		[ -d "$(node_home "$n")" ] || continue
		if running "$n"; then
			printf '%-7s %-8s %-10s %-12s %s\n' "$n" yes "$(height "$n")" "$(catching_up "$n")" "$(basename "$(bin_of "$n")")"
		else
			printf '%-7s %-8s %-10s %-12s %s\n' "$n" no - - "$(basename "$(bin_of "$n")")"
		fi
	done
	echo "variant $(state_get VARIANT), phase $(state_get PHASE), chain $(state_get CHAIN_ID), upgrade height $(state_get UPGRADE_HEIGHT)"
}

# checkout_rev: the commit a build was made from; a tree without git (an archive of the sources) has none
checkout_rev() {
	local r
	r=$(git -C "$REPO" rev-parse --short HEAD 2>/dev/null) || { echo "this tree (not a git checkout)"; return; }
	echo "$r$(git -C "$REPO" diff --quiet 2>/dev/null || echo '+dirty')"
}

build() {
	[ -n "$GO" ] || die "go not found: put it on PATH or set GO"
	mkdir -p "$LN_DIR/bin"
	(cd "$REPO" && "$GO" build -o "$NEW_BIN" ./cmd/axmd) || die "build failed"
	(cd "$REPO" && "$GO" build -o "$LN_DIR/bin/querycheck" ./tests/localnet/querycheck) || die "querycheck build failed"
	say "built $NEW_BIN from $(checkout_rev)"
}

# build_next: this checkout with a handler for one more upgrade (NEXT_UPGRADE), for S28. The handler is a patched
# copy of app/upgrades.go compiled in place of the file (go build -overlay); the checkout is not touched.
build_next() {
	local name=${NEXT_UPGRADE:-v2.3.1-test} dir=$LN_DIR/next-build
	[ -n "$GO" ] || die "go not found: put it on PATH or set GO"
	mkdir -p "$dir" "$LN_DIR/bin"
	awk -v name="$name" '{ print }
		/^func \(app \*AxmApp\) RegisterUpgradeHandlers\(\) \{/ {
			printf "\tapp.UpgradeKeeper.SetUpgradeHandler(\"%s\", func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {\n", name
			print "\t\treturn app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)"
			print "\t})"
			patched = 1
		}
		END { if (!patched) exit 1 }' "$REPO/app/upgrades.go" >"$dir/upgrades.go" || die "RegisterUpgradeHandlers not found in app/upgrades.go"
	jq -n --arg from "$REPO/app/upgrades.go" --arg to "$dir/upgrades.go" '{Replace: {($from): $to}}' >"$dir/overlay.json"
	(cd "$REPO" && "$GO" build -overlay "$dir/overlay.json" -o "$LN_DIR/bin/axmd-next" ./cmd/axmd) || die "build failed"
	say "built $LN_DIR/bin/axmd-next: $(checkout_rev) with a handler for the upgrade $name"
}

cmd=${1:-}
shift || true
mkdir -p "$LN_DIR"
case $cmd in
build) build ;;
build-next) build_next ;;
run) run_variant "${1:?variant}" ;;
devnet) devnet "${1:-}" ;;
info) info ;;
init)
	case ${1:?variant} in
	G1) init_fresh G1 old 1 ;;
	G2) init_fresh G2 old 1000000 ;;
	G3) init_fresh G3 new 1000000 ;;
	G4) init_fork ;;
	F1) init_fresh F1 old 1 ;;
	F2) init_fork F2 ;;
	*) die "unknown variant $1" ;;
	esac
	;;
up) up ;;
down) down ;;
start) node_start "${1:?node}" ;;
stop) node_stop "${1:?node}" ;;
kill) node_stop "${1:?node}" KILL ;;
use) use_bin "${1:?node}" "${2:?old|new}" ;;
status) status ;;
contract) setup_contract ;;
load) case ${1:-} in start) load_start ;; stop) load_stop ;; *) usage ;; esac ;;
scenario) for s in "$@"; do run_scenario "$s"; done ;;
phase) state_set PHASE "${1:?phase}" ;;
results) print_results "${1:-}" ;;
clean) clean_net && rm -rf "$NODES_DIR" ;;
detach)
	spawn "$LN_DIR/run.pid" "$LN_DIR/run.log" bash -c '"$0" "$@"; echo "=== finished: $* (exit $?)"' "$HERE/localnet.sh" "$@"
	say "running '$*' in the background (pid $(cat "$LN_DIR/run.pid")), log $LN_DIR/run.log"
	;;
_load) load_loop ;;
*) usage ;;
esac
