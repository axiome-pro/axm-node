# localnet — multi-node tests of the upgrade, restarts and state sync

Starts a local network of several validators and runs it under load through restarts, stops, state sync and the
move from v2.2.1 to v2.3.0, both as an in-place upgrade and through an export, as mainnet `axiome-1` moves to
`axiome-3`. On every height it compares the app hash and the last results hash of all nodes.

New to the harness? Start with the kit, [`kit/README.md`](kit/README.md): it downloads the release binaries the harness
needs, checks their sha256 and runs the harness with ready settings, without Go and without a build. This README
describes the harness itself.

## Requirements

- Linux x86_64 with bash, `setsid` (util-linux), `curl`, `jq`, `rsync` and Python 3.8 or later (standard library
  only); `openssl` for S33. `column` is optional: without it `results` prints its table unaligned.
- The binaries of v2.3.0 and of v2.2.1 with libwasmvm 1.5.0, see "Binaries".
- Go 1.25 or later and a C compiler only to build from this checkout (`build`, `build-next`) and, unless
  `WASM_TESTDATA` is set, to find the test contract in the Go module cache: `go` on `PATH`, `GO`, or the newest Go of
  `golang.org/dl` in `~/sdk`. With the release binaries and `WASM_TESTDATA` (as the kit sets them) no Go is needed.
- Disk: G1 and F1 take under 1 GB. G4 and F2 copy the mainnet state to every node: about 2 GB per node at the start
  and about 45 GB for a whole F2 run with every optional scenario. Do not put `LOCALNET_DIR` on tmpfs (`/tmp`).
- Time of a whole matrix: about 20 minutes for G3, 22 for G1, 25 for G2, 35 for G4, 70 for F1 and 80 for F2 (on a
  32-core machine running four of them at once).
- Ports `PORT_BASE` (31000) to `PORT_BASE+314` on 127.0.0.1, `PORT_BASE+350` to `+353` for the Osmosis of S35, and
  `PORT_BASE+400` to `+405` for the other chain of S29 and S34 and the relayer of S29. Nodes listen on 127.0.0.1 only.

Everything the harness writes lives in `LOCALNET_DIR` (`~/axm-localnet`): homes of the nodes, a test keyring, logs,
results. `init`, `run` and `clean` remove the network in it. Client commands of `axmd` also read the default home
`~/.axmd` and create its default config files if they are missing; existing files there are not changed, and keys,
nodes and chain-ids are always passed explicitly.

## Binaries

- **v2.3.0** (`NEW_BIN`): `./localnet.sh build` builds this checkout into `$LOCALNET_DIR/bin/axmd-new`. Such a build
  loads libwasmvm v2.3.7 from the Go module cache, whatever is in `/lib`. The release binary of v2.3.0 works as well;
  it needs libwasmvm v2.3.7 (the kit gives it its own copy).
- **v2.2.1** (`OLD_BIN`, `builds/v2.2.1/axmd` in this checkout by default; the directory is not in git, so put the
  binary there or set `OLD_BIN`): the release binary of `axiome-1`, `axmd-linux-amd64-2.2.1` (glibc 2.34 or later)
  or `axmd-linux-amd64-2.2.1-glibc2.3.2` (older systems, Ubuntu 20.04 among them); `kit/fetch.sh` downloads both. It
  loads `/lib/libwasmvm.x86_64.so`, which must be **v1.5.0**: `libwasmvm.x86_64.so` of the
  [wasmvm v1.5.0](https://github.com/CosmWasm/wasmvm/releases/tag/v1.5.0) release, as on the nodes of `axiome-1`.
  With another version in `/lib` (v2.3.7 once a node has moved to `axiome-3`), make `OLD_BIN` a wrapper that points
  the binary to v1.5.0, for example:
  ```sh
  #!/bin/sh
  LD_LIBRARY_PATH=/opt/libwasmvm-1.5.0 exec /opt/axmd-2.2.1/axmd-linux-amd64-2.2.1 "$@"
  ```
  `init` checks the version the binary loads (`axmd q wasm libwasmvm-version`) and refuses another one.
- **MIXED_BIN** (S22 only): a second build of v2.3.0, without the gas reporting of queries.
- **NEXT_BIN** (S28): `./localnet.sh build-next` builds this checkout with a handler for one more upgrade, a patched
  copy of `app/upgrades.go` compiled in place of the file (`go build -overlay`).

## Quick Start

With Go and the v2.2.1 binary in place (without them, use the kit):

```bash
cd tests/localnet
./localnet.sh build            # v2.3.0 of this checkout → $LOCALNET_DIR/bin/axmd-new
./localnet.sh detach run G1    # the whole matrix of G1 in the background; log in $LOCALNET_DIR/run.log
./localnet.sh results G1
```

Step by step: `init G1`, `up`, `contract`, `load start`, `scenario S2 S6`, `status`, `down`, `clean`. S22 on any
network on v2.3.0: `MIXED_BIN=<second build> ./localnet.sh scenario S22`. `./localnet.sh` without arguments lists the
commands.

Two networks at once need different `LOCALNET_DIR` and `PORT_BASE`. Keep `PORT_BASE` below 32768: above it begin the
ephemeral ports of Linux (`ip_local_port_range`), an outgoing connection may take the port of a node, and the node
does not start.

## Devnet

A network on v2.3.0 that stays up, to develop contracts, clients and wallets against what `axiome-3` runs. It needs
`NEW_BIN` only: no v2.2.1 binary, and no Go when `NEW_BIN` is given.

```bash
./localnet.sh devnet           # a new network at height 1; prints `info` once it produces blocks
./localnet.sh devnet fork      # the same with the state of mainnet (FORK_EXPORT)
./localnet.sh info             # chain-id, endpoints, accounts, example commands of the current network
./localnet.sh down             # stop; `up` starts it again with its state, `clean` removes it
```

- One validator `val1` and one full node `rpc1`, blocks of 1 s, no load, no snapshots. RPC, REST and gRPC (plaintext)
  of rpc1 on 127.0.0.1: `PORT_BASE+211`, `+214` and `+213`.
- `devnet`: the chain-id `axm-localnet-1`, the genesis of the other fresh networks (see "Network": proposals of
  one minute, an unbonding time of one hour, `uret_mode` on) with the block gas limit of `axiome-3`, 75 000 000.
  `val1` has a stake of 100 000 AXM. `gov` is the government of x/vote, its only member;
  `gov`, `user1`, `user2`, `user3` hold 1 000 000 AXM each, `val1` 1 000 AXM besides its stake, `user4` and `user5`
  nothing. The funded accounts are top-level accounts of the referral tree; any other account joins the tree
  (`axmd tx referral register-referral`) before it can delegate.
- `devnet fork`: `fork_genesis.py` makes the export a local network (see "Mainnet Fork": the largest validators get
  the keys of the local ones, `gov` and the users get their AXM), `scripts/migrate-genesis-axiome-3.py` migrates it as the
  genesis of `axiome-3` is migrated, and v2.3.0 starts from it at the height of the export, with the chain-id
  `axm-fork-local-2`. InitChain loads every contract code of mainnet first: the first block comes two or three
  minutes after the start. A node takes about 3 GB of disk and 5–6 GB of memory.
- The chain-id is never `axiome-3`: on a fork accounts keep the numbers and sequences of mainnet, and a transaction
  signed for the local network must not be valid on the real one.
- Keys: the test keyring in `$LOCALNET_DIR/keys` (`--keyring-backend test --keyring-dir $LOCALNET_DIR/keys`), the
  mnemonic of every key in `keys/<name>.mnemonic`, for a wallet.
- Settings: `POWERS` (fresh; one validator of power 10 unless set), `FORK_VALIDATORS` (fork; 1 unless set),
  `SNAPSHOT_INTERVAL` (of rpc1; 0, no snapshots, unless set), `PORT_BASE`, `LOCALNET_DIR`, `NEW_BIN`,
  `FORK_EXPORT`. More validators cost a node each.
- `info` prints the chain-id, whether rpc1 runs and its height, the binary, the RPC, REST and gRPC addresses, the
  keyring and every key with its address and its balance, commands that query a balance, send tokens and store a
  contract with that binary, and how to stop, start and remove the network. It works on every network of the harness.
- The scenarios expect rpc2 and several validators: a devnet is not for them.

## Network

- 7 validators with the voting power 20/20/15/15/10/10/10 (`POWERS`): the three smallest together hold less than a
  third, val1 and val2 more than a third.
- `rpc1`, `rpc2`: full nodes with snapshots every 50 blocks (state sync needs two RPC servers).
- `join1`: a node that joins through state sync.
- Node N takes the ports `PORT_BASE+N*10` (p2p), `+1` (RPC), `+2` (ABCI), `+3` (gRPC), `+4` (REST, enabled by S22 and
  devnet): validators are N = 1–7, rpc1 and rpc2
  N = 21, 22, join1 N = 31, the Osmosis of S35 N = 35, the other chain of S29 and S34 N = 40; the debug server of the
  relayer of S29 takes `PORT_BASE+405`.
- Blocks of 1 s, `vote_period` 1 min, `unbonding_time` 1 h, a slashing window of 1000 blocks in which downtime is not
  slashed (a jail of one minute), `uret_mode` on, every funded account a top-level account of the referral tree.
- Load (`load start`): a transfer, a call of the hackatom test contract of wasmd (every ~2 s), a delegation and an
  undelegation.

## Start Configurations

| | Start height | Binary at start | Why |
|---|---|---|---|
| G1 | 1 | v2.2.1 | as mainnet |
| G2 | 1 000 000 | v2.2.1 (IAVL 1.0.3) | relaunch from an export: reproduces [IAVL #943](https://github.com/cosmos/iavl/issues/943). A network cannot start from gentxs above height 1 (on either version), so it starts at 1 and relaunches from its own export |
| G3 | 1 000 000 | v2.3.0 | control: #943 is fixed; started at 1 and relaunched as G2, on v2.3.0 |
| G4 | export height | v2.2.1 | fork of a mainnet export (`FORK_EXPORT`) with the `FORK_VALIDATORS` (5) largest validators, see "Mainnet Fork" |
| F1 | 1 | v2.2.1 | as G1, but moves to v2.3.0 through an export (S12), as mainnet will |
| F2 | export height | v2.2.1 | as G4, moves through an export: mainnet data in the new network `axm-fork-local-2` |

Phases: A before the upgrade, U the upgrade, B after it, X a new network from an export after the upgrade (S11), F
the new network after the move through an export (S12), R the rollback to the old network (S14).

## Mainnet Fork

G4 and F2 start from an export of mainnet `axiome-1`, made by v2.2.1 on a synced node that is stopped and is not a
validator (`axmd export` reads the data of a stopped node; see "Rehearsal on a mainnet export" in the kit README):
`axmd export --home <home> --output-document export.json`, then `FORK_EXPORT=export.json`. The export is a few
hundred MB.
`fork_genesis.py` gives the consensus keys of the local validators to the `FORK_VALIDATORS` largest bonded
validators, which keep their stake; every other bonded validator becomes unbonded and jailed. The local government
account and users get 1 000 000 AXM each and join the referral tree at the top level; proposals last one minute, the
unbonding time is one hour and downtime is not slashed. The rest of the state is mainnet's. With 5 validators the two
smallest hold less than a third (on the export of height 14 229 430: 26/25/17/16/16 %).

## Scenarios

| | What | Criterion |
|---|---|---|
| S1 | running under load | hashes match on all nodes |
| S2 | validators restart one by one, then the two smallest together | nodes catch up, consensus does not stop |
| S3 | `kill -9` of a validator | it recovers and signs |
| S4 | more than 1/3 of the voting power stops | the network halts and continues after the start |
| S5 | full stop and start in reverse order | the network continues |
| S6 | a new node through state sync | the snapshot is restored, the contract code is in place, the contract answers, the node survives blocks with contract calls |
| S7 | a validator wipes its data and returns through state sync | as S6, and it signs again (on failure it is restored from a backup) |
| S8 | S6 after the upgrade (a snapshot above the upgrade height) | as S6 |
| S9 | upgrade through x/vote | v2.3.0 refuses to start before the height (`S9-early`); the network continues after the upgrade; a validator on the old binary stops (`S9-stale`); a late one catches up (`S9-late`); a stake move request (user5) sent before the upgrade is still under voting after it and blocks the undelegation (`S9-stake-move`: the flag moves from 0x81 to 0x91) |
| S10 | restart of all nodes right after the upgrade | the upgrade and the store loader do not run again; ibc transfer and the rate limits answer on every node |
| S11 | `export` after the upgrade → a new network with `initial_height` > 1 on v2.3.0 | the export is valid, the network runs (then S1, S2, S6) |
| S12 | move through an export: the x/vote plan `FORK_PLAN` (`2.3.0-fork`, no binary has a handler for it) halts the network; exports on rpc1, rpc2, val1; `scripts/migrate-genesis-axiome-3.py`; v2.3.0 starts at the next height with a new chain-id | the exports match byte for byte (`S12-export`); the genesis differs from the export only in the fields of the migration and passes `genesis validate` (`S12-migrate`); the first block is at the halt height, all validators sign; the state has the burn rate 0.3, a minimum commission of 5 %, commissions 30/70 %, the IBC params, an empty list of rate limits, a block gas limit of 75M (-1 in the export), the bank metadata of `uaxm` and `uret`, all codes; the contract answers |
| S13 | right after the start from the export: `kill -9` of a validator, restart of another one and of rpc2 | they catch up and sign |
| S14 | rollback: the old network on v2.2.1 from the saved homes with `--unsafe-skip-upgrades <height>` | the old network goes past the halt height |
| S15 | before the move: `contract_check.py discover` finds the queries of every contract (from the variants listed by the error on an unknown query; required fields are filled with the contract creator, `uaxm`, small numbers) and records the answers twice, 15 blocks apart | the answers are recorded; the largest uaxm/cw20 pool and the most frequent cw20 code are picked |
| S16 | right after the move: the same queries on the new network | answers that did not change between the two records match byte for byte; changing ones (they depend on the block time) are only counted |
| S17 | transactions on the new network: a swap through the pool both ways; a new token of the mainnet cw20 code — transfer, allowance, `transfer_from`, burn, mint; staking in BYA Staking (buying BYA through its pool, stake, unstake request) and RIP Candle Score Staking (stake, unbonding with a 10 % burn); an NFT of a mainnet collection — mint through its minter, approve, revoke, transfer, burn | all pass |
| S18 | export of the new network (rpc2) against the export at the halt, per contract (`contract_check.py wasm-diff`) | state and info of all contracts match, except those the tests touched (hackatom, the pool, its token, the new token) |
| S19 | the same transactions on the old network after the rollback (from the same state) | result codes, wasm events and the final answers match the new network (`contract_check.py exec-compare`); only fields that depend on the block time (`release_at`, `pending_rewards`, `seconds_remaining`) or on the randomness of the mint (`tiers`) are not compared, and the random NFT id is compared by its role |
| S22 | two builds of v2.3.0 in one network: every second validator and rpc2 restart on `MIXED_BIN` (a build without the gas reporting of queries), the rest on `NEW_BIN`; neither half has 2/3 of the voting power. val2 and val3 (one node of each build) get `query-gas-limit` 150 000. REST is enabled on all nodes. Then `S22_SECONDS` (120) seconds of `querycheck load`: 8 clients send random queries to random nodes over abci_query, gRPC and REST (balance, supply, account, validators, referral data, contract info, hackatom smart queries, a recursive one and a failing one too, a transaction, a block); in parallel `S22_ROUNDS` (20) transactions of user4, a transfer and a contract call in turn: simulated through REST on every node, sent through REST to the next node in a circle, read through REST from another. Then `querycheck compare` at one height, and in F1/F2 also the queries of all contracts of S15 on rpc1 and rpc2. In the end all nodes return to `NEW_BIN` one by one, without the limit | every query gives the expected result (the recursive one runs out of gas on the nodes with the limit, the same on both builds); at one height the answers of all nodes match for every transport (REST JSON after normalization: protojson places spaces by a hash of the binary); `NEW_BIN` nodes report the gas (`x-cosmos-gas-used`, `Grpc-Metadata-X-Cosmos-Gas-Used`, `info` = `gas_used=N`) the same over the three transports and between each other, `MIXED_BIN` nodes do not; every node answers `/cosmos/staking/v1beta1/params` over REST with the params of `/axiome/staking/v1beta1/params`, and the other paths of the upstream staking service have no route; simulations pass on every node (their gas is not compared: a node simulates on its check state with its own mempool); transactions are included with code 0; the answers of the mainnet contracts match on both builds; hashes match |
| S23 | downtime under the slashing window of mainnet (set through x/vote: 100 blocks, half of them signed; a minute of jail instead of ten): the validators within a third of the power stop together. Needs the operator keys of the validators: G1, G3, F1 | they are jailed and leave the validator set, the network continues (`S23-jail`); a delegator of a jailed validator delegates, withdraws its rewards and undelegates (`S23-delegator`); unjail is refused while the jail time runs, then every operator unjails, and the validators sign again |
| S24 | a government of four: three members are added one by one, every proposal then needs the votes of all | three of four pass once the fourth has voted; two of four are rejected; with a vote missing the proposal is rejected when the vote period ends, and no second proposal is taken meanwhile; a stake move asked by a delegator and confirmed by the four moves the delegation; the government is back to one member |
| S25 | wasm authz grants across the move. Before it (`S25-grant`): a contract of `gov`, a grant to a new account for one message key with a limit of funds, one call under it; the grants of every granter of the genesis are recorded | after the move the grants are the same; a message the filter does not name and funds above the limit are refused; the calls spend the limit, the spent grant is gone |
| S28 | the next upgrade in place of a network that runs v2.3.0, as S9: `NEXT_BIN` (`localnet.sh build-next`) is this checkout with a handler for the upgrade `NEXT_UPGRADE` | the upgrade passes (`S28`, `S28-early`, `S28-stale`, `S28-late`, `S28-stake-move`); the module versions are the same, no module is initialized again (the log has no `adding a new module`), the contract answers, and the IBC channel S29 opened before the upgrade carries a transfer (`S28-state`) |
| S29 | IBC with a second chain (one validator on the binary of the network) and the Go relayer `RLY` | clients, connection and channel (`S29-link`); 5 AXM there, 2 back, the token of the other chain here, the escrow holds the difference (`S29-transfer`); a transaction pays its fee in the voucher, 30% of it is burned (`S29-fee`); x/vote limits the token of the other chain on the channel to 10% of its supply here: a transfer within the limit leaves, the next one is refused (`ratelimit` code 4), a transfer over the limit from the other chain is refunded there, one within it arrives; then x/vote limits `uaxm` as the Cosmos Hub limits its token, 1%/1%/24h (`S29-limit`); a government of two changes the limit of the voucher: the quota is the new one only after the second vote and the flow starts again, a removal that one member votes down changes nothing, a reset of the flow passes (`S29-vote`); a transfer with a 30 s timeout sent while the relayer is down is refunded and leaves the flow of the limit (`S29-timeout`); a channel on clients with a 90 s trusting period: they expire, a transfer is refused, x/vote of both chains recovers them from new clients, the transfer arrives (`S29-recover`) |
| S30 | what an operator does through the CLI. Needs the operator keys: G1, G3, F1 | the commission rises by `max_change_rate` and a second change the same day is refused, or it is refused because the rate was set less than 24 hours ago, as at the start of a network (`S30-commission`; for the first, `RELAUNCH_JQ` of G3 can age the commissions); details are edited, the commission is withdrawn, a redelegation completes, an undelegation is cancelled, a validator with a 3% commission is refused, one with 10% joins on the key of rpc2, signs, and leaves when its operator undelegates |
| S31 | the referral tree and the native modules on both networks: two new accounts register under the account `referral_pick.py` names (on a fork of mainnet 42 levels deep, 14 ancestors with statuses), delegate, redelegate, withdraw rewards, undelegate below the activation threshold, burn a partner fee. After S17 on the new network and after S19 on the old one | the result codes, and after each step the referral info and the uret of the accounts and of the 14 ancestors, are the same on both networks |
| S32 | `jscheck/sign.cjs`: wallets of CosmJS (`JS_MODULES`) made from mnemonics of axmd sign and broadcast transfers, contract messages, wasm authz grants and the messages of the Axiome modules, with `SIGN_MODE_DIRECT` and with `SIGN_MODE_LEGACY_AMINO_JSON` | the addresses equal those of axmd and all 34 cases pass. Before the move (`S32-old`): v2.2.1 refuses the amino signature of a contract message and takes the direct one |
| S33 | `axm-probe` (`tests/contracts`, `app/testdata/axm_probe.wasm.gz`): a contract built with cosmwasm-std 2.3 and `cosmwasm_2_2`, on a network that runs v2.3.0. Needs `openssl` for a secp256r1 signature | the code is stored; the contract cannot delegate before it joins the referral tree, joins it with `CosmosMsg::Any`, reads itself with `QueryRequest::Grpc` and `Stargate`, delegates and becomes a STARTER, burns a partner fee; one query of every capability answers; BLS12-381 and secp256r1 of the host; replies with payloads and typed responses, the refused message in its reply; `Instantiate2` at the address the contract computed; a migration is told the migrate version of the old code |
| S34 | IBC relayed by Hermes (`HERMES`), with the other chain of S29 if it runs or a new one. The key of the relayer is made by `axmd` and read by Hermes from its mnemonic with the HD path `m/44'/546'/0'/0/0`; the configuration has no trusting period | `hermes health-check` finds both chains healthy: the versions of the SDK and ibc-go it supports, the staking params at `cosmos.staking.v1beta1.Query/Params`, the gas price, the consensus params (`S34-health`); `hermes create channel` makes clients, a connection and a channel (`S34-link`); 3 AXM there, 1 back, the token of the other chain here (`S34-transfer`); x/vote limits that token to 10%: a transfer over the limit gets an error acknowledgement that Hermes carries back, the other chain refunds, a transfer within the limit arrives (`S34-limit`); a transfer with a 30 s timeout sent while Hermes is down is refunded when it starts (`S34-timeout`) |
| S35 | IBC with a local Osmosis (`OSMOSISD`, one validator from its own `init`) through Hermes (`HERMES`): the other chain runs another stack (Osmosis v32: ibc-go v8, Cosmos SDK v0.50, coin type 118, its fee market) | `hermes health-check` finds both chains healthy (`S35-health`); clients, a connection and a channel between ibc-go v10 and v8 (`S35-link`); 50 AXM go to Osmosis and 20 OSMO come here (`S35-transfer`); a pool of AXM and OSMO is created on Osmosis, OSMO is swapped for AXM there, and the AXM bought comes home out of the escrow (`S35-pool`); x/vote limits `uaxm` on the channel as the Cosmos Hub limits its token (1%/1%/24h) and OSMO to 10% of what is here: OSMO over the limit is refunded on Osmosis, OSMO within it arrives (`S35-limit`); transfers with a 30 s timeout sent in both directions while Hermes is down are refunded on both chains, and the flow of the limit is back (`S35-timeout`) |
| S36 | every kind of message that no other scenario sends, once, on a network that runs v2.3.0 | a bank transfer to several receivers; a transfer to a module account is refused; the community pool and the rewards pool of a validator are funded; rewards go to a withdraw address; a fee grant pays the fee of another account until it is revoked; a generic authz grant lets another account delegate for the granter until it is revoked; x/vote changes the burn rate of distribution and sets it back, plans an upgrade and cancels it; the admin of a contract changes hands and is cleared; a stake move that the government cancels moves nothing and frees the delegation |
| S37 | what the chain does by time. x/vote cuts the unbonding time and the referral downgrade period to two minutes; a new account becomes a STARTER with 1500 AXM, moves 300 AXM to another validator and undelegates 1000 AXM; a validator is killed while the periods run out | 900 AXM come back (10% of an unbonding is burned) and the unbonding entry is gone; the account, left with 500 AXM, becomes NEW at the time its downgrade was planned; the redelegated stake moves on after its time; the validator that was down replays those blocks and agrees; x/vote restores the periods |
| S38 | every validator restarts with other local settings: pruning everything, nothing or custom, no IAVL fast node, a small IAVL cache, no inter-block cache, a 16 MiB wasm cache, another minimum gas price | under transactions (the load, a delegation, a withdrawal of rewards, a contract call) all nodes agree on every block and the contract answers on each; the settings are restored |
After every scenario: hashes on all nodes since the start of the scenario, no `CONSENSUS FAILURE` or panic in the
logs, no validator jailed.

## Expectations

The expected result of a scenario in each phase of G1–G4 (a scenario run by hand gets the same expectation); — marks
one the matrix does not run there.

| | G1-A | G1-B | G2/G4-A | G2/G4-B | G3, X |
|---|---|---|---|---|---|
| S1, S2, S4, S5 | PASS | PASS | PASS (after S5) | PASS | PASS |
| S3 | PASS | PASS | FAIL: the restarted node diverges (IAVL #943) | PASS | PASS |
| S6–S8 | FAIL: a v2.2.1 snapshot has no contract code | PASS | FAIL: IAVL #943 | FAIL: IAVL #943 | PASS |
| S9–S10 | — | PASS | — | PASS | — |
| S33 | — | PASS | — | PASS | PASS (G3) |
| S36, S37, S38 | — | — | — | — | PASS (G3) |

In F1/F2 everything is PASS: S1, S15, S25, (S32 with `JS_MODULES`) before the move, S12, then S13, S25, S16, S17, S31, S18, (S22 if `MIXED_BIN` is set), S1, S3, S2,
S4, S5, S10, S6, S7, (S23 in F1), S24, (S32), S33, (S30 in F1), S36, S37, S38, (S29 with `RLY`), (S34 with `HERMES`), (S35 with `HERMES` and `OSMOSISD`), (S28, S10, S1, S6 with `NEXT_BIN`) on the
new network, S14, S19 and S31 on the old one. F1 has no mainnet contracts:
S15–S19 check hackatom only.

In G2/G4 phase A runs in the order S1, S3, S5, S2, S4, S6, S7: while a network on IAVL ≤ 1.1.3 has run without a stop
since InitChain, every restarted node computes another app hash (the tree from disk against the tree in memory) and
falls out; S3 shows it. S5 stops the whole network, copies the data of rpc2 to the nodes left behind and starts all of
them at one height; after that all compute the same, and restarts no longer break consensus. On networks relaunched
from an export on IAVL ≤ 1.1.3 state sync fails after the upgrade too; only a relaunch from an export on v2.3.0
(phase X) cures it.

`results` shows the status and `as-expected` / `UNEXPECTED` against this table (`expected_result` in `scenarios.sh`).

## Environment

| Variable | Default | |
|---|---|---|
| `LOCALNET_DIR` | `~/axm-localnet` | the network, logs and results |
| `OLD_BIN` | `builds/v2.2.1/axmd` of this checkout | v2.2.1, see "Binaries" |
| `NEW_BIN` | `$LOCALNET_DIR/bin/axmd-new` | v2.3.0, built by `build` |
| `MIXED_BIN` | — | the second build of v2.3.0 for S22; without it the matrix skips S22 |
| `NEXT_BIN`, `NEXT_UPGRADE` | `$LOCALNET_DIR/bin/axmd-next`, `v2.3.1-test` | the binary of the next version and the name of its upgrade (S28); built by `localnet.sh build-next` |
| `RLY` | — | the Go relayer for S29: `rly` v2.5.2 or later |
| `HERMES` | — | the Hermes relayer for S34 and S35: v1.13.1 or later (ibc-go v10, Cosmos SDK v0.53); the release binary of v1.13.2 needs glibc 2.38 |
| `OSMOSISD` | — | `osmosisd` for S35: a release binary of Osmosis (v32.0.1 was used) |
| `JS_MODULES` | — | a `node_modules` with the packages of `jscheck/package.json` (`@cosmjs/stargate` 0.32, `cosmjs-types`), for S32: `npm ci` in a copy of `jscheck/`, or `kit/fetch.sh --js`; needs `node` |
| `RELAUNCH_JQ` | — | a jq filter for the genesis G2 and G3 relaunch from, e.g. `.app_state.staking.validators[].commission.update_time = "2026-01-01T00:00:00Z"` for S30 |
| `GO` | `go` on `PATH`, else the newest `~/sdk/go*/bin/go` | builds the binaries and finds the test contract in the module cache |
| `FORK_EXPORT` | — | the mainnet export of G4 and F2 |
| `FORK_VALIDATORS` | 5 | local validators of G4 and F2 |
| `POWERS` | `20 20 15 15 10 10 10` | voting power of the validators of G1–G3 and F1, in units of 10 000 AXM |
| `PORT_BASE` | 31000 | below 32768 |
| `SNAPSHOT_INTERVAL` | 50 | snapshots of rpc1 and rpc2 |
| `UPGRADE_NAME` | `v2.3.0` | the plan of S9 |
| `FORK_PLAN` | `2.3.0-fork` | the plan that halts the old network in S12 |
| `FORK_DELAY` | 180 | seconds from building the migrated genesis to its genesis time |
| `HACKATOM` | hackatom of wasmd in `go.mod` | the contract of `contract` and of the load |
| `WASM_TESTDATA` | — | a directory with `wasmd/hackatom.wasm` (from `x/wasm/keeper/testdata` of the wasmd in `go.mod`), used in place of the Go module cache: with it and with the binaries set, a run needs no Go |
| `S22_SECONDS`, `S22_ROUNDS`, `S22_QUERY_GAS_LIMIT` | 120, 20, 150 000 | load, transactions and the query gas limit of S22 |

## Files

- `localnet.sh` — commands; `lib.sh` — nodes, ports, processes, checks; `genesis.sh` — networks G1–G4, F1, F2;
  `scenarios.sh` — scenarios, load, expectations, the matrix; `fork_genesis.py` — fork of a mainnet export;
  `genesis_diff.py` — differences of two genesis files by path; `referral_pick.py` — the account of the referral tree
  S31 registers under; `jscheck/sign.cjs` — the CosmJS wallets of S32, with the amino converters a wallet needs for this
  chain; `contract_check.py` — contract queries through `abci_query`, comparison of the contract state of two exports
  and of transaction results; `querycheck/` — the same queries to all nodes over abci_query, gRPC and REST (S22),
  built by `localnet.sh build` into `$LOCALNET_DIR/bin/querycheck`.
- `extra/` (optional, absent by default): a place for scenarios of your own. `scenarios.sh` sources its `*.sh`;
  `run_scenario` passes a name it does not know to their `extra_scenario <name>`, and the matrix of F1/F2 calls
  `extra_scenarios <variant> <phase>` on the new network.
- In `$LOCALNET_DIR`: `nodes/<node>/` (home, `node.log`, `pid`, `start-flags` — extra flags of `axmd start`), `keys/`
  (the test keyring, `<name>.mnemonic`), `net.env` (state), `results.tsv`, `run.log`, `load.log`; after S12
  `old-network/` (home of the old network), `export-*.json`, `genesis-fork.json`, `migrate.log`; after S14
  `new-network/`; `contracts/` — queries and answers (S15, S16, `compare.txt`), transaction results
  (`exec-new.jsonl`, `exec-old.jsonl`), `wasm-diff.txt`; `s22/` — `load.txt`, `compare.txt`, transactions
  (`txs.jsonl`), contract answers (`contracts-rpc1.json`, `contracts-rpc2.json`), `failures.txt`; after `devnet fork`
  `fork-genesis.json`, `migrate.log`.
