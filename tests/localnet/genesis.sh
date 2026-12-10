# Network creation: node homes, keys, genesis files, configs. Sourced by localnet.sh.
# shellcheck shell=bash

# configure_node <node>: ports, a full mesh of persistent peers, fast blocks, snapshots on rpc nodes
configure_node() {
	local n=$1 h c a peers="" m
	h=$(node_home "$n")
	c=$h/config/config.toml
	a=$h/config/app.toml
	for m in $(all_nodes); do
		[ "$m" = "$n" ] && continue
		peers="$peers,$(cat "$(node_home "$m")/node_id")@127.0.0.1:$(port "$m" p2p)"
	done
	sed -i \
		-e "s#^proxy_app = .*#proxy_app = \"tcp://127.0.0.1:$(port "$n" proxy)\"#" \
		-e "s#^laddr = \"tcp://127.0.0.1:26657\"#laddr = \"tcp://127.0.0.1:$(port "$n" rpc)\"#" \
		-e "s#^laddr = \"tcp://0.0.0.0:26656\"#laddr = \"tcp://127.0.0.1:$(port "$n" p2p)\"#" \
		-e "s#^pprof_laddr = .*#pprof_laddr = \"\"#" \
		-e "s#^persistent_peers = .*#persistent_peers = \"${peers#,}\"#" \
		-e "s#^pex = .*#pex = false#" \
		-e "s#^addr_book_strict = .*#addr_book_strict = false#" \
		-e "s#^allow_duplicate_ip = .*#allow_duplicate_ip = true#" \
		-e "s#^timeout_commit = .*#timeout_commit = \"1s\"#" \
		"$c"
	local interval=0
	case $n in rpc*) interval=$SNAPSHOT_INTERVAL ;; esac
	sed -i \
		-e "s#^minimum-gas-prices = .*#minimum-gas-prices = \"0uaxm\"#" \
		-e "s#^address = \"localhost:9090\"#address = \"localhost:$(port "$n" grpc)\"#" \
		-e "s#^snapshot-interval = .*#snapshot-interval = $interval#" \
		-e "s#^snapshot-keep-recent = .*#snapshot-keep-recent = 10#" \
		"$a"
}

# statesync_config <node> <enable true|false>: trust a recent block of rpc1, sync from rpc1 and rpc2
statesync_config() {
	local c th thash
	c=$(node_home "$1")/config/config.toml
	if [ "$2" = true ]; then
		th=$(($(height rpc1) - 5))
		thash=$(curl -s -m 3 "$(rpc_url rpc1)/block?height=$th" | jq -r .result.block_id.hash)
	fi
	python3 - "$c" "$2" "${th:-0}" "${thash:-}" "$(rpc_url rpc1),$(rpc_url rpc2)" <<'PY'
import re, sys
path, enable, th, thash, servers = sys.argv[1:6]
s = open(path).read()
i = s.index('[statesync]')
head, tail = s[:i], s[i:]
values = {'enable': enable}
if enable == 'true':
    values.update(rpc_servers=f'"{servers}"', trust_height=th, trust_hash=f'"{thash}"', trust_period='"1800s"')
for k, v in values.items():
    tail = re.sub(rf'^{k} = .*$', f'{k} = {v}', tail, count=1, flags=re.M)
open(path, 'w').write(head + tail)
PY
}

# init_node <node> <bin> <chain-id>
init_node() {
	local h
	h=$(node_home "$1")
	rm -rf "$h"
	"$2" init "$1" --chain-id "$3" --default-denom uaxm --home "$h" >/dev/null 2>&1 || die "init $1"
	"$2" comet show-node-id --home "$h" >"$h/node_id"
	ln -sfn "$2" "$h/axmd"
}

# make_keys <bin> <names...>: keys of the test keyring in KEYS, the mnemonic of each in KEYS/<name>.mnemonic (for
# the wallets of a devnet)
make_keys() {
	local b=$1 k out
	shift
	for k in "$@"; do
		out=$("$b" keys add "$k" --keyring-backend test --keyring-dir "$KEYS" --output json 2>/dev/null) || die "key $k"
		echo "$out" | jq -r '.mnemonic // empty' >"$KEYS/$k.mnemonic" 2>/dev/null
	done
}

# init_fresh <variant> <old|new> <initial height>: a new network of POWERS validators and the RPC_SET nodes.
# Above height 1 InitChain checks gentx signatures with the real account numbers, while gentxs
# are signed with 0, so such a chain cannot start from gentxs (both v2.2.1 and v2.3.0): it
# starts at height 1 and is relaunched from its export at the initial height, as a real
# restart from an export would be.
init_fresh() {
	local variant=$1 which=$2 ih=$3 b chain=axm-localnet-1 builder g v i tokens addrs=() start_h
	case $which in old) b=$OLD_BIN ;; new) b=$NEW_BIN ;; esac
	# also for a network that starts on v2.3.0: the scenarios make keys with it. A devnet runs none
	[ "$variant" = DEV ] || check_old_bin
	[ -x "$b" ] || die "binary $b not found (run: localnet.sh build)"
	clean_net
	state_set VARIANT "$variant"
	state_set RPC_NODES "$RPC_SET"
	state_set CHAIN_ID "$chain"
	state_set INITIAL_HEIGHT "$ih"
	state_set VALIDATORS ${#POWERS[@]}
	state_set PHASE "$([ "$which" = new ] && echo B || echo A)"
	start_h=$ih
	[ "$ih" -gt 1 ] && start_h=1

	for v in $(all_nodes); do init_node "$v" "$b" "$chain"; done
	make_keys "$b" $(validators) gov user1 user2 user3 user4 user5
	builder=$(node_home val1)
	g=$builder/config/genesis.json

	i=0
	for v in $(validators); do
		tokens=$((POWERS[i] * 10000 * 1000000))
		"$b" genesis add-genesis-account "$(addr_of "$v")" "$((tokens + 1000000000))uaxm" --home "$builder" >/dev/null || die "account $v"
		addrs+=("$(addr_of "$v")")
		i=$((i + 1))
	done
	for v in gov user1 user2 user3; do
		"$b" genesis add-genesis-account "$(addr_of "$v")" 1000000000000uaxm --home "$builder" >/dev/null || die "account $v"
		addrs+=("$(addr_of "$v")")
	done

	jq --argjson ih "$start_h" --arg gov "$(addr_of gov)" --argjson addrs "$(printf '%s\n' "${addrs[@]}" | jq -R . | jq -s .)" '
		.initial_height = $ih
		| .app_state.vote.government = [$gov]
		| .app_state.vote.params.vote_period = 1
		| .app_state.staking.params.unbonding_time = "3600s"
		| .app_state.slashing.params.signed_blocks_window = "1000"
		| .app_state.slashing.params.downtime_jail_duration = "60s"
		| .app_state.slashing.params.slash_fraction_downtime = "0"
		| .app_state.referral.params.uret_mode = true
		| .app_state.referral.top_level_accounts = [$addrs[] | {address: ., status: "STATUS_NEW"}]
	' "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	# a devnet has the block gas limit of axiome-3 (scripts/migrate-genesis-axiome-3.py); the networks of the tests keep
	# that of `axmd init`
	if [ "$variant" = DEV ]; then
		jq '.consensus.params.block.max_gas = "75000000"' "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	fi

	i=0
	for v in $(validators); do
		tokens=$((POWERS[i] * 10000 * 1000000))
		[ "$v" != val1 ] && cp "$g" "$(node_home "$v")/config/genesis.json"
		# the gentx at an initial height above 1 needs more than the default 200000 gas
		"$b" genesis gentx "$v" "${tokens}uaxm" --home "$(node_home "$v")" --keyring-backend test --keyring-dir "$KEYS" \
			--chain-id "$chain" --moniker "$v" --gas 400000 >/dev/null 2>&1 || die "gentx $v"
		[ "$v" != val1 ] && cp "$(node_home "$v")"/config/gentx/*.json "$builder/config/gentx/"
		i=$((i + 1))
	done
	"$b" genesis collect-gentxs --home "$builder" >/dev/null 2>&1 || die "collect-gentxs"
	"$b" genesis validate "$g" --home "$builder" >/dev/null || die "genesis validate"

	for v in $(all_nodes); do
		[ "$v" != val1 ] && cp "$g" "$(node_home "$v")/config/genesis.json"
		configure_node "$v"
	done
	[ "$start_h" != "$ih" ] && relaunch_at "$ih"
	say "network $variant: ${#POWERS[@]} validators (powers ${POWERS[*]}), $(rpc_nodes | paste -sd' '), initial height $ih, binary $which"
}

# relaunch_at <initial height>: runs the network a few blocks, exports it and restarts every
# node from the export at the given initial height
relaunch_at() {
	local g=$LN_DIR/relaunch.json n h
	up
	wait_blocks 5 300 || die "the bootstrap network does not produce blocks"
	down
	"$(bin_of val1)" export --home "$(node_home val1)" --output-document "$g" >/dev/null 2>&1 || die "export"
	# RELAUNCH_JQ: a jq filter for the genesis of the relaunch, for a state a running network cannot reach in a test
	# (S30: commissions that were last changed more than a day ago)
	jq --argjson ih "$1" ".initial_height = \$ih | ${RELAUNCH_JQ:-.}" "$g" >"$g.tmp" && mv "$g.tmp" "$g"
	"$(bin_of val1)" genesis validate "$g" --home "$(node_home val1)" >/dev/null || die "relaunch genesis validate"
	for n in $(all_nodes); do
		h=$(node_home "$n")
		find "$h/data" -mindepth 1 -delete
		echo '{"height":"0","round":0,"step":0}' >"$h/data/priv_validator_state.json"
		rm -rf "$h/wasm"
		cp "$g" "$h/config/genesis.json"
	done
	say "relaunched from the export at initial height $1"
}

# init_fork [variant] [old|new]: a copy of the mainnet export with FORK_VALIDATORS local validators, on the old
# binary; with new, migrated by scripts/migrate-genesis-axiome-3.py as S12 migrates the export of the old network, and on
# v2.3.0 from the start (the network S12 makes of a fork, without the old network)
init_fork() {
	local variant=${1:-G4} which=${2:-old} chain=axm-fork-local-1 b=$OLD_BIN g v keys=() k
	[ -n "$FORK_EXPORT" ] || die "set FORK_EXPORT to an export of mainnet axiome-1 made by v2.2.1 (README.md, \"Mainnet Fork\")"
	[ -f "$FORK_EXPORT" ] || die "mainnet export $FORK_EXPORT not found"
	if [ "$which" = new ]; then
		b=$NEW_BIN
		[ -x "$b" ] || die "binary $b not found (run: localnet.sh build)"
		chain=$(fork_chain_id "$chain")
	else
		check_old_bin
	fi
	clean_net
	state_set VARIANT "$variant"
	state_set RPC_NODES "$RPC_SET"
	state_set CHAIN_ID "$chain"
	state_set VALIDATORS "$FORK_VALIDATORS"
	state_set PHASE "$([ "$which" = new ] && echo F || echo A)"
	for v in $(all_nodes); do init_node "$v" "$b" "$chain"; done
	make_keys "$b" gov user1 user2 user3 user4 user5
	for v in $(validators); do keys+=("$(jq -r .pub_key.value "$(node_home "$v")/config/priv_validator_key.json")"); done
	g=$LN_DIR/fork-genesis.json
	python3 "$HERE/fork_genesis.py" "$FORK_EXPORT" "$g" axm-fork-local-1 "$(
		IFS=,
		echo "${keys[*]}"
	)" "$(addr_of gov)" "$(addr_of user1),$(addr_of user2),$(addr_of user3)" || die "fork genesis"
	if [ "$which" = new ]; then
		python3 -I "$REPO/scripts/migrate-genesis-axiome-3.py" "$g" --genesis-time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
			--source-chain-id axm-fork-local-1 --chain-id "$chain" --output "$g.tmp" 2>"$LN_DIR/migrate.log" ||
			die "migration: $(tail -1 "$LN_DIR/migrate.log")"
		mv "$g.tmp" "$g"
		"$b" genesis validate "$g" --home "$(node_home val1)" >/dev/null || die "genesis validate"
	fi
	state_set INITIAL_HEIGHT "$(jq -r .initial_height "$g")"
	for v in $(all_nodes); do
		cp "$g" "$(node_home "$v")/config/genesis.json"
		configure_node "$v"
	done
	say "network $variant: mainnet fork with $FORK_VALIDATORS validators, $(rpc_nodes | paste -sd' '), initial height $(state_get INITIAL_HEIGHT), binary $which"
}

clean_net() {
	local n
	[ -d "$NODES_DIR" ] && for n in "$NODES_DIR"/*; do [ -d "$n" ] && node_stop "$(basename "$n")" KILL; done
	load_stop 2>/dev/null
	rm -rf "$NODES_DIR" "$KEYS" "$STATE" "$LN_DIR"/*.bak "$LN_DIR/old-network" "$LN_DIR/new-network" "$LN_DIR/fork-genesis.json"
	mkdir -p "$NODES_DIR" "$KEYS"
}
