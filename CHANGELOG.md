# Axiome Chain — Release Notes v2.3.0

This release moves the chain to the current Cosmos stack — Cosmos SDK v0.53, IBC (ibc-go v10) and CosmWasm 2
(wasmd v0.60 / wasmvm v2.3) — the same line the Cosmos Hub runs on. It adds IBC with ICS-20 fungible token
transfers, lets validators set their own commission and makes contracts able to stake and join the referral tree.
Mainnet moves to v2.3.0 **through an export** rather than an in-place upgrade: the network halts at an agreed height,
its state is exported, and a new network **`axiome-3`** starts on v2.3.0 from a genesis built from that export (see
"Migration Through an Export" below). Block numbering continues: the first block of `axiome-3` follows the last block
of `axiome-1`. `axiome-1` halted after block 15 407 424 on 9 December 2026, and `axiome-3` started the same day at
13:45 UTC with block 15 407 425.

A first start that day under the chain-id `axiome-2` stopped at its first block, before any transaction, and was
abandoned: its genesis file was not written the way a node stores it (section 3). Nodes and clients use `axiome-3`.

---

## Summary

- **Cosmos SDK v0.50.3 → v0.53.9**, CometBFT **v0.38.5 → v0.38.27**, IAVL **v1.0.3 → v1.2.8**, gRPC **v1.84**.
- **CosmWasm 2**: wasmd **v0.50.0 → v0.60.11**, wasmvm **v1.5.0 → v2.3.7**. Existing contracts keep their code,
  state and addresses and answer as before; contracts built for CosmWasm 2.0–2.2 can be stored.
- These versions are the **security releases of 5 December 2026**: Cosmos SDK v0.53.9
  ([GHSA-m5cv-cwvp-25hg](https://github.com/cosmos/cosmos-sdk/security/advisories/GHSA-m5cv-cwvp-25hg)), CometBFT
  v0.38.27 ([GHSA-xhmq-g59g-c4cv](https://github.com/cometbft/cometbft/security/advisories/GHSA-xhmq-g59g-c4cv)),
  wasmd v0.60.11 and wasmvm v2.3.7.
- **IBC**: ibc-go **v10.7.0** with **ICS-20 transfer** and the **07-tendermint** and **06-solomachine** light clients.
  New KV stores: **ibc**, **transfer**, **ratelimit**, created with the new network.
- **Rate limits of IBC transfers** (x/ratelimit of ibc-apps **v10.7.0**, wired as on the Cosmos Hub): x/vote can cap the
  share of the supply of a token that leaves and enters through a channel in a window of hours.
- The forked `x/staking`, `x/distribution`, `x/slashing` and `x/genutil` modules are synced with upstream Cosmos SDK
  v0.53.9.
- **Validators set their own commission** on fee rewards, as in the standard Cosmos SDK (minimum 5%). Existing
  validators start at the current 30% with a 70% ceiling; the emission share stays common to all validators.
- The distribution burn rate is **read from params again**, and the params are validated; the migration replaces the
  values broken by the December 2025 vote.
- **CosmWasm contracts can stake**: their staking and distribution messages reach the `axiome.*` modules, and contracts
  join the referral tree like any account through allowlisted referral messages and queries.
- **Amino-JSON signing of contract messages works**: Keplr and Ledger can send CW20 tokens, call contracts and make
  wasm authz grants.
- **State sync works**: snapshots carry the contract code, so a node can join from a snapshot.
- **x/vote can govern the wasm module**: its proposals with wasm messages failed before.
- **Blocks have a gas limit of 75 000 000** (there was none), as on the Cosmos Hub; the heaviest mainnet transactions
  want about 20 000 000.
  Calls between contracts are limited to a depth of 100, and simulations have a gas limit.
- The node **does not start with a libwasmvm other than v2.3.7** and names the loaded version.
- Release binaries are built with **Go 1.26**, for Ubuntu 22.04+ / Debian 12+ and, separately, for Ubuntu 20.04.
- **Queries report their gas**: gRPC and REST in a response header, CometBFT `abci_query` in `info`.
- New CLI commands: `axmd tx/query ibc …`, `axmd tx/query ibc-transfer …`, `axmd query ratelimit …`,
  `axmd genesis bulk-add-genesis-account`.
- **Migration through an export**: the state is carried over unchanged apart from the changes in section 3, into a
  database written from scratch by IAVL v1.2.8, without the legacy records left by IAVL v1.0.0.

---

## Changes

### 1) Cosmos SDK v0.53
- The chain runs Cosmos SDK v0.53.9 with the modules of that line (`cosmossdk.io/*`, x/tx v0.14, collections v1).
- The forked `x/staking`, `x/distribution`, `x/slashing` and `x/genutil` carry the upstream changes of v0.50.15 to
  v0.53.9, among them: errors instead of panics in the validator set update; reward withdrawals that the chain makes on
  its own — in hooks, for example when a validator is removed — are redirected when the configured withdrawal address
  cannot receive funds (a `withdraw_addr_redirected` event says so), while transactions of delegators
  and validators still fail in that case; a redelegation of the last shares of an unbonded validator completes at once.
- `x/auth` runs as a pre-blocker, as SDK v0.53 requires. Transactions still require a sequence number.
- The emission minted at withdrawal follows the rewards: when the withdrawal is redirected, the emission goes to the
  same destination.
- `bulk-add-genesis-account` rejects an address listed twice in its input (with `--append` it adds the amounts).
- **One message may hold up to 200 `Any` values**, nested ones included. Cosmos SDK allows 100 since v0.50.11;
  v2.2.1 (SDK v0.50.3) had no limit. A wasm authz grant spends two for every contract it names (a limit and a
  filter), and mainnet has grants that name 60 contracts: with the default of the SDK they could not be read, and the
  new network would not start from the export. A transaction can now make a grant for up to 99 contracts. The depth of
  nesting stays limited to 10. Go clients built on a stock
  Cosmos SDK decode such grants and their transactions only with `codectypes.MaxUnpackAnySubCalls` raised.

### 2) IBC
- ibc-go ships no depinject module configs, so IBC is wired manually in `app/ibc.go` through
  `runtime.App.RegisterStores` / `RegisterModules`, between `appBuilder.Build` and `app.Load`.
- ibc-go v10 has no capability module. The light clients are routes of the client keeper; `allowed_clients` is `*`.
- The authority for IBC and transfer messages is the **x/vote** module account, as for every other module.
- The `transfer` module account is declared in `app/app.yaml` with `minter` and `burner` permissions.
- **IBC v2 (Eureka) is not enabled**: packets of IBC v2 fail their transaction. Classic IBC channels work as usual.
- The initial module version map includes the manually wired modules, so future upgrades do not re-run their
  `InitGenesis`.
- x/staking also serves the upstream `cosmos.staking.v1beta1.Query/Params` (unbonding time, historical entries, bond
  denom and the other upstream fields): IBC relayers read the unbonding period and historical entries only there.
  The same params answer over REST at `/cosmos/staking/v1beta1/params`, where wallets, explorers and chain
  registries read them. The other upstream staking queries are not served; use `axiome.staking.v1beta1`.
- Relayers need ibc-go v10 support. Hermes v1.13.1 or later and Go relayer v2.5.2 open channels and relay transfers,
  timeouts and the error acknowledgements of the rate limits. `hermes health-check` finds the chain healthy; Hermes
  takes its trusting period from the staking params, and its key from a mnemonic with
  `--hd-path "m/44'/546'/0'/0/0"`. `rly q balance` fails: it asks for denom traces, which ibc-go v10 replaced with
  denoms (`axmd q ibc-transfer denoms`).
- **Rate limits of transfers**: `x/ratelimit` of ibc-apps v10.7.0 stands between transfer and the channels, as on the
  Cosmos Hub (send: transfer → ratelimit → IBC core; receive, acknowledgements and timeouts: IBC core → ratelimit →
  transfer). A limit is a pair of a denom and a channel with `max_percent_send`, `max_percent_recv` and
  `duration_hours`:
  - the net flow of the denom through the channel in the window (out minus in, and in minus out) may not exceed the
    percent of the supply of the denom, taken when the window starts;
  - a transfer over the limit fails for its sender (`ratelimit` code 4, the tokens stay); a packet that would bring
    too much in gets an error acknowledgement, and the sending chain refunds it;
  - a transfer that fails on the other chain or times out leaves the flow again;
  - the hour epochs follow the block time, so a window of 24 hours ends at 00:00 UTC.

  Limits are added, changed, reset and removed by x/vote (`MsgAddRateLimit`, `MsgUpdateRateLimit`,
  `MsgResetRateLimit`, `MsgRemoveRateLimit` of `ratelimit.v1`); `axmd q ratelimit list-rate-limits` and
  `rate-limit <channel> --denom <denom>` show them with their flows. **The genesis has no limits**: a limit names a
  channel, and the new network has none. **A channel without a limit is not limited**, and anyone can open a channel
  (as on the Cosmos Hub), so limits protect the channels they are set on. The Cosmos Hub (`cosmoshub-4`, 7 December
  2026) limits `uatom` on seven channels, each over 24 hours: 5% out and 5% in on its channel to Osmosis, 1% and 1% on
  the other six.

### 3) State Migration
The new network starts from the export of the halted network with these changes and no others:
- distribution `burn_rate` and `validator_commission_rate` are set to `0.3` (section 4);
- staking `min_commission_rate` is set to `0.05`, and every validator, jailed and unbonded ones included, gets a
  commission of 30% with a 70% max rate and a 1% max daily change, with the genesis time of the new network as update
  time (section 5);
- `ibc`, `transfer` and `ratelimit` start from their default genesis: empty client, connection and channel sets, the
  transfer port bound, transfers enabled in both directions, no rate limits. Without these sections the SDK skips
  their `InitGenesis` and IBC stays uninitialized;
- the block gas limit (`consensus.params.block.max_gas`) is set to 75 000 000 if the export has none (`-1`, as
  mainnet so far); a limit voted on `axiome-1` before the halt is kept (section 8);
- the bank module gets the metadata of the native tokens, which `axiome-1` does not have and no message can set:
  `uaxm` (display unit `axm`, 6 decimals, name Axiome, symbol AXM) and `uret` (display unit `ret`, 6 decimals, symbol
  RET). These are two new records in the bank store; no balance, supply or other record changes.

The chain-id changes from `axiome-1` to `axiome-3`. The genesis is built by `scripts/migrate-genesis-axiome-3.py`
(Python 3, standard library only):
```bash
python3 scripts/migrate-genesis-axiome-3.py export.json --genesis-time <YYYY-MM-DDTHH:MM:SSZ> --output genesis.json
```
It refuses an export that is not of `axiome-1` made by v2.2.1 or that was migrated already, and prints the
sha256 of the result. The wasm params are carried over as they are. `--max-gas` sets another block gas limit. The new network continues the block numbering of the export
(`--initial-height` is for tests only). The output depends only on the export and the arguments, byte for byte across
Python versions, so anyone can rebuild the published genesis from their own export and compare the hashes. For the
mainnet export at height 14229430 it takes about 5 seconds and 1.6 GB of memory; a node initializes the new network
from the result in about a minute, most of it spent compiling the contract code.

The script writes the genesis the way Go's `encoding/json` writes it: compact, with `&`, `<` and `>` inside strings
escaped. A node stores the genesis re-encoded on its first start and reads that copy on every later start, and the
wasm module keeps the init message of a contract byte for byte. With a file written otherwise, a node restarted
before its first block gets a different state from a node started once.

The v2.3.0 release page includes the `axiome-3` genesis built from the export at block 15 407 424. Its genesis time is `2026-12-09T13:45:00Z`,
its initial height is 15 407 425, and its SHA-256 is `4d67b0c26bac9aff8b485f78abaccc663e411141081e64bdc3271f8256585228`.

For networks that upgrade in place, the `v2.3.0` upgrade handler in `app/upgrades.go` makes the same changes except
the bank metadata, with a store loader that adds the two new stores. It also moves the voting flags of pending stake move requests to the key
prefix v2.3.0 reads (`0x81` → `0x91`), so a request under voting at the upgrade keeps blocking the undelegation of
its stake.

### 4) Distribution Rates
- The December 2025 vote "Update validators commission rate to 30%" stored `burn_rate` and `validator_commission_rate`
  as `300000000000000000` instead of `0.3`, because the params validation only checked the community tax. Since then
  `GetBurnRate` / `GetValidatorCommissionRate` ignored the stored values and hard-coded `0.3`.
- `Params.ValidateBasic` now requires both rates to be within `[0, 1]`, so `MsgUpdateParams` rejects such values, and
  `InitGenesis` fails fast on invalid params.
- The burn rate is read from the stored params again, so it can be changed through governance. The commission moved
  to the validators (section 5), which leaves `validator_commission_rate` **deprecated**: it is no longer used, may be
  left out of `MsgUpdateParams` (the stored value is kept) and is validated only when given.
- The migration (section 3) stores `0.3` for both rates. These are the rates already applied, so burning is
  unchanged; `axmd q distribution params` now reports the real values.

### 5) Validator Commission
- Every validator has its own commission on **fee rewards**, as in the standard Cosmos SDK. The emission share is not
  affected: it stays the chain-wide `validator_emission_rate` staking param.
- `MsgCreateValidator` carries the commission (`rate`, `max_rate`, `max_change_rate`); `MsgEditValidator` takes an
  optional new `commission_rate`. The minimum self-delegation stays a chain-wide param.
- Rules: the rate is at least the new staking param `min_commission_rate` (**5%**) and never above the validator's
  `max_rate`, which cannot be changed; the rate changes at most once per 24 hours and rises by at most
  `max_change_rate` per change (decreases are not limited).
- Raising `min_commission_rate` through a vote lifts every validator charging less to the new minimum (and its
  `max_rate` too where it is lower), so no validator stays below the minimum.
- The migration (section 3) gives every existing validator a rate of **30%** (the rate all validators charged so far),
  a max rate of **70%** and a max daily change of **1%**, with the genesis time of the new network as update time. Fee
  distribution does not change; validators can change their rate 24 hours after the start of the new network.
- CLI: `axmd tx staking edit-validator --commission-rate <rate>`; `create-validator` JSON takes `commission-rate`,
  `commission-max-rate` and `commission-max-change-rate`; `axmd genesis gentx` takes the same as flags
  (defaults 0.1 / 0.2 / 0.01).
- Contracts (`StakingQuery::Validator`) see the real commission instead of zero.

### 6) CosmWasm Contracts: Staking and Referral
- Staking and distribution messages from contracts are routed to the forked `axiome.*` modules: `Delegate`,
  `Redelegate`, `Undelegate`, `WithdrawDelegatorReward`, `SetWithdrawAddress`. Previously wasmd encoded them as
  `cosmos.*` messages that this chain does not route, so every staking operation of a contract failed.
- `IbcMsg`, `IbcQuery` and custom messages are rejected with `ErrUnsupportedForContract`.
- Capabilities: `iterator`, `staking`, `stargate`, `cosmwasm_1_1` to `cosmwasm_1_4` and **`cosmwasm_2_0` to
  `cosmwasm_2_2`**. Messages and queries of other modules are limited to allowlists:
  - messages (`CosmosMsg::Stargate`, `CosmosMsg::Any`): `/axiome.referral.v1beta1.MsgRegisterReferral`,
    `/axiome.referral.v1beta1.MsgBurnPartnerFee` (every signer must be the contract itself);
  - queries (`QueryRequest::Stargate`, `QueryRequest::Grpc`): all `axiome.referral.v1beta1.Query` methods — `Get`,
    `Coins`, `CheckStatus`, `Params`, `Children`, `Exists`.
- Contracts are regular referral participants: a contract registers itself in the referral tree before delegating;
  its delegations pay the referral fee and count towards activation and statuses like any account.
- Code with IBC entry points is rejected at `StoreCode`: the wasm module is not connected to IBC.
- **x/vote can govern the wasm module**: its authority was the module name `vote` instead of the module address, so
  every wasm message of a passed proposal failed with "invalid authority".

### 7) Amino-JSON Signing
- **Contract messages signed with `SIGN_MODE_LEGACY_AMINO_JSON` were always rejected** ("signature verification
  failed"): wasmd v0.50.0 lacked the amino annotations, so the chain signed `msg` as base64 and empty `funds` as
  `null`, while Keplr, Ledger and CosmJS sign inline JSON and `[]`. In Keplr no CW20 token could be sent. wasmd v0.60
  carries the annotations, and the chain now signs `MsgExecuteContract`, `MsgInstantiateContract(2)`,
  `MsgMigrateContract`, `MsgSudoContract`, `MsgStoreAndInstantiateContract`, `MsgStoreAndMigrateContract`, wasm authz
  funds limits and legacy proposals as the wallets do. Direct signing (Axiome Wallet) was not affected.
- The messages of a wasm authz `AcceptedMessagesFilter` are signed as inline JSON too, as by the legacy amino codec:
  the amino-JSON encoder of the SDK renders inline JSON only for a single field, and axmd extends it to the list.
- `MsgBurnPartnerFee` gets the amino name `axiome/MsgBurnPartnerFee`; before, amino-JSON signing used its type URL.
  All referral messages are registered in the legacy amino codec, so `/cosmos/tx/v1beta1/encode/amino` handles them,
  and `uret_mode` is always present in the amino JSON of referral params, as in the legacy codec.

### 8) Contracts on wasmvm v2
- **Existing contracts keep working.** Their code is stored in the genesis and compiled by the new VM when the new
  network starts; on a fork of the mainnet state all 3 938 stable query answers of the 597 contracts that answer
  queries were byte for byte the same as on v2.2.1, and transactions with mainnet pools, tokens, staking contracts and
  NFT collections give the same results.
- **Gas changes.** wasmvm v2 prices host functions differently, loading a cached code costs 2 000 gas instead of 0,
  and unpacking a `Stargate`/`Any` message of a contract costs gas: the gas of contract transactions shifts slightly.
- **Calls between contracts are limited to a depth of 100**, replies included; deeper calls fail with
  `max call depth exceeded` (codespace `wasm`, code 30).
- **Blocks have a gas limit of 75 000 000**, the limit of the Cosmos Hub (`cosmoshub-4`, December 2026). A
  transaction with a gas limit above it is rejected at `CheckTx` (`tx gas limit … exceeds block max gas`, code 41);
  the heaviest mainnet transactions want up to 20 500 000 and use up to 14 600 000. The migration and the upgrade handler set the limit only where there is none.
- **Simulations have a gas limit**: the block gas limit, or 100 000 000 while it is not set. A simulated code upload
  only validates the code and writes nothing; it reports no required capabilities, and in a simulation code with IBC
  entry points is accepted (the transaction rejects it).
- **The node does not start with another libwasmvm.** Release binaries load `/lib/libwasmvm.x86_64.so`; the library
  computes the gas of contracts, so a node with another version would leave consensus on the first contract
  transaction. v2.3.0 stops at the start instead: `libwasmvm 1.5.0 is loaded, this binary needs 2.3.7`. CLI commands,
  including `axmd q wasm libwasmvm-version`, still work.
- Pinned contract codes are pinned again on every start (wasmvm does not persist them).
- **A node no longer grows with every contract query.** On v2.2.1 each smart query leaves about 0.33 MB of native
  memory (outside the Go heap) that is never released: on a fork of the mainnet state a node went from 5.5 GB to
  107 GB of RSS and swap in 291 000 smart queries, three minutes of load. The same node on v2.3.0 stays at 5.1 GB
  after 733 000 queries (smart, raw and whole contract state, contract and code info, bank and auth), and answers
  them twice as fast. Queries that run no contract did not grow v2.2.1 either.

### 9) State Sync
- Contract code lives in the wasm directory, outside the IAVL stores, and was never included in state sync
  snapshots: a node restored from a snapshot passed the app hash check, then failed every contract call and halted on
  the first block with a contract transaction (`wrong Block.Header.LastResultsHash`). The wasm snapshot extension is
  now registered, so snapshots carry the code.
- Snapshots with the wasm extension can be restored only by v2.3.0 or later. On mainnet state sync becomes usable with
  the new network: snapshots of v2.2.1 nodes carry no contract code.

### 10) Builds
- Release binaries are built with **Go 1.26.11** (`make build-all`, `make build-all-ff`); building from source needs
  Go 1.25 or later.
- `make build-all` builds on Debian bookworm: `builds/linux_amd64/axmd` needs glibc 2.34 or later (Ubuntu 22.04+,
  Debian 12+). `make build-all-ff` builds on Ubuntu 20.04: `builds/linux_amd64-glibc2.31/axmd` runs on Ubuntu 20.04.
- Both load libwasmvm **v2.3.7** from `/lib/libwasmvm.x86_64.so`: the `libwasmvm.x86_64.so` of the wasmvm v2.3.7
  release, which needs glibc 2.30 or later.

### 11) Gas of Queries
- A node reports the gas each query consumed: the reads of the state at the prices of a transaction, and the gas of
  the contract smart queries in it, which wasmd meters on a meter of their own. Nobody pays it; it shows what the
  same query would cost inside a transaction and how close it comes to the query gas limits of the node.
  - gRPC: the response header `x-cosmos-gas-used`;
  - REST: the header `Grpc-Metadata-X-Cosmos-Gas-Used`, when the gRPC server is enabled (the default);
  - CometBFT `abci_query`: `info` of the response, `gas_used=<gas>`.
- Queries of gRPC services only. For `Simulate` the header holds the gas of the query; the gas of the transaction
  is in the response. Answers, errors and `query-gas-limit` are unchanged.
- The reporting is local to the node and does not touch consensus: nodes with and without it run in one network.
- The gas limit of a contract smart query is read from `app.toml`, `[wasm] query_gas_limit` (3 000 000 by default;
  0 is rejected at start, as it would fail every smart query). It was fixed at the default before. It limits only the
  smart queries of clients (gRPC, REST, `abci_query`), not the queries of contracts in transactions, so each node
  may set its own. `axmd init` writes the section; an existing `app.toml` without it keeps the default.

---

## Breaking Changes for Clients
- **The chain-id changes from `axiome-1` to `axiome-3`.** Wallets, exchanges, SDK clients and every other signer must
  switch to it: a transaction signed for `axiome-1` is not valid on `axiome-3`. Accounts keep their addresses, account
  numbers and sequences.
- Gas consumption changes with the SDK and CosmWasm upgrades; re-check hard-coded gas limits.
- A transaction with a gas limit above 75 000 000 is rejected (`tx gas limit … exceeds block max gas`, code 41):
  lower hard-coded gas limits, split large batches. Simulations stop at the same limit.
- Contract calls nested deeper than 100 levels fail (`wasm` code 30).
- A transaction with a `timeout_timestamp` is not accepted into the mempool (`sdk` code 37, `timeout_timestamp is not
  accepted on this chain`); set `timeout_height`. `axmd` sets the timestamp only for unordered transactions, which are
  not enabled.
- Validator objects in queries and genesis now include `commission`; `MsgCreateValidator` requires it.
- **Polls of x/vote are disabled**: `MsgStartPoll` is refused (`vote` code 12, `polls are disabled`) and
  `axmd tx vote start-poll` is gone. A poll could not be started, answered or ended on `axiome-1` either: the message
  stored it where nothing read it. Proposals and votes of the government are not affected.
- `axmd q distribution rewards` takes only the delegator address and returns total rewards; rewards from a single
  validator moved to `axmd q distribution rewards-by-validator <delegator> <validator>`.
- Amino-JSON sign documents change for contract messages (`msg` as inline JSON, empty `funds` as `[]`), for wasm
  authz grants with an `AcceptedMessagesFilter` (messages as inline JSON), for `MsgBurnPartnerFee` (type
  `axiome/MsgBurnPartnerFee`) and for referral `MsgUpdateParams` (`uret_mode: false` is included). Wallets and CosmJS
  already sign this form; custom signers that reproduced the old chain behaviour must switch. Direct signing is
  unchanged.
- IBC transfer denominations are queried with `denom` / `denoms` (`axmd q ibc-transfer denoms`); ibc-go v10 has no
  denom traces queries.
- Nodes of the new network have no blocks or transactions from before the migration; that history stays on an archive
  node of the old network. Indexers and explorers keep what they have already indexed.
- Genesis files exported **before** v2.3.0 do not pass `genesis validate` or `InitGenesis` of v2.3.0 (broken
  distribution rates, validators without a commission, no IBC sections); the script of section 3 converts them
  (`--source-chain-id` and `--source-version` for exports of other networks).

---

## Notes for Contract Developers
- Register the contract before delegating: send `MsgRegisterReferral{referral_address: <contract>, referrer_address: …}`
  as `CosmosMsg::Stargate` (or `CosmosMsg::Any` with CosmWasm 2). Delegations from unregistered contracts fail with
  "account is out of the referral structure".
- With `uret_mode` disabled the referral fee (up to 15%) is taken out of the delegated amount; with `uret_mode` enabled
  (as on mainnet) the full amount is delegated and ancestors receive minted `uret`. Completed unbondings burn 10%.
- Referral queries answer `QueryRequest::Stargate` with JSON (proto3 JSON of the response type) and
  `QueryRequest::Grpc` with protobuf.
- Contracts built for CosmWasm 2.0–2.2 can be stored. New code must not use WebAssembly reference types or bulk
  memory operations (Rust enables them by default for wasm targets since 1.82 and 1.87) and must not have functions
  with more than 100 locals; such code is rejected at `StoreCode`. Build with `cosmwasm/optimizer`. Codes already on
  chain are not checked again: their contracts work, new instances can be made and contracts migrate to and from
  them. But 50 of the 410 codes of mainnet would be refused if the same file were uploaded again (36 for reference
  types, 14 for the locals) and have to be rebuilt first.
- `tests/contracts/axm-probe` is a contract for this chain with the referral messages and queries written out, and a
  use of every capability; the tests of the node run it.
- `BankQuery::DenomMetadata` answers for `uaxm` and `uret` on `axiome-3`, and `AllDenomMetadata` lists them (and the
  vouchers of IBC tokens, once there are any). On `axiome-1` the first is an error and the second an empty list.

---

## Notes for Wallet and dApp Developers
- **Denom metadata.** `axiome-3` has bank metadata for `uaxm` (display `axm`, 6 decimals, symbol AXM) and `uret`
  (display `ret`, 6 decimals, symbol RET): `/cosmos/bank/v1beta1/denoms_metadata` lists them and
  `/cosmos/bank/v1beta1/denoms_metadata/uaxm` answers instead of `NotFound`. Balances, supply and every other query
  answer as before, in `uaxm` and `uret`. With `SIGN_MODE_TEXTUAL` amounts are shown in `axm` and `ret`.
- **Amino JSON (Keplr, Ledger, CosmJS).** The staking and distribution messages of this chain have their own type URLs
  (`/axiome.staking.v1beta1.MsgDelegate`, `/axiome.distribution.v1beta1.MsgWithdrawDelegatorReward`, …) and the amino
  names and fields of the Cosmos SDK messages (`cosmos-sdk/MsgDelegate`, `cosmos-sdk/MsgWithdrawDelegationReward`, …).
  CosmJS takes one type URL per amino name: register converters for the Axiome type URLs and remove the default ones
  of `cosmos.staking` and `cosmos.distribution`, or signing fails with "Multiple types are registered with Amino type
  identifier". The other names: `axiome/MsgRegisterReferral`, `axiome/MsgBurnPartnerFee`,
  `axiome/staking/MsgRequestStakeMove`, `axiome/v1beta1/MsgVote` (a false `agree` is left out, like every default
  value).
- Contract messages are signed as `@cosmjs/cosmwasm-stargate` signs them: `msg` as inline JSON, `funds` always a list.
  In a wasm authz grant the limit and the filter are `{type: "wasm/MaxFundsLimit", value: …}` objects, and the
  messages of an `AcceptedMessagesFilter` are inline JSON too.
- **Event attributes.** The events of the referral module (`status_updated`, `status_will_be_downgraded`,
  `status_downgrade_canceled`), of the vote module (`proposal_created`, `proposal_vote`, `vote_finished`, the poll
  events) and its `message` event list their attributes sorted by key, the same on every node. Before, each node
  kept its own order (that of a Go map), and `block_results` of the same block differed between nodes. Read
  attributes by key.
- An IBC transfer over the rate limit of its channel fails with `ratelimit` code 4 (`quota exceeded`); the tokens
  stay with the sender. `axmd q ratelimit rate-limit <channel> --denom <denom>`
  (`/Stride-Labs/ibc-rate-limiting/ratelimit/ratelimit/{channel}/by_denom?denom=…` over REST) shows the quota and what
  is used of it.
- The key derivation path is `m/44'/546'/0'/0/0`.
- All of this is exercised by CosmJS 0.32 wallets against a running network: 17 kinds of transactions, each signed
  with `SIGN_MODE_DIRECT` and with `SIGN_MODE_LEGACY_AMINO_JSON`.

---

## Known Limitations
- **CosmWasm contracts cannot use IBC**: the wasm keeper is not connected to IBC channels and ports; code with IBC
  entry points is rejected at `StoreCode`, `IbcMsg` at execution and `IbcQuery` when queried.
- **IBC v2 (Eureka) is not enabled.**
- **A new IBC channel has no rate limit** until an x/vote proposal sets one (section 2).
- **`axmd tx authz grant <grantee> delegate|unbond|redelegate` does not work**: the command of the Cosmos SDK builds
  the authorization of `cosmos.staking`, which this chain does not have. A `generic` grant for a message of
  `axiome.staking.v1beta1` (`--msg-type /axiome.staking.v1beta1.MsgDelegate`) works.
- **Stake move requests pending at the halt are not carried over**: their voting flags are not part of the genesis, so
  a request confirmed on `axiome-3` must be submitted again.
- **Exports with IBC vouchers fail `genesis validate`**: ibc-go stores voucher metadata whose first denom unit is the
  base denom of the source chain (`uaxm`), not the `ibc/…` hash, and x/bank rejects it. Starting a network from such an
  export works; to validate it, fix the metadata first:
  ```bash
  jq '.app_state.bank.denom_metadata |= map(if (.base | startswith("ibc/")) and .denom_units[0].denom != .base
      then .denom_units = [{denom: .base, exponent: 0, aliases: []}] + .denom_units[1:] | .display = .base else . end)'
  ```

---

## Migration Through an Export

### Why Not an In-Place Upgrade
- **The IAVL legacy goes away.** Until v2.0.2 (April 2026) the state was written by IAVL v1.0.0, which stored
  references to unchanged tree roots in a format replaced in v1.0.2 (cosmos/iavl#911); later versions read such records
  through compatibility code that needed further fixes (cosmos/iavl#928, #1007). The data are correct and all nodes
  agree on the app hash, but the records stay in the databases. An export carries only the data, and the new database
  is written from scratch by IAVL v1.2.8.
- **Every node starts the way v2.3.0 was tested**: from an export on an empty database, whatever the history and the
  pruning settings of its old database.
- **The changes can be checked before the start**: all of them are in the genesis (section 3), the rest equals the
  export.
- **A simple fallback**: the old network stays halted with its data in place; if the new network does not start,
  validators restart v2.2.1 on the old data.
- **The networks do not mix**: with the new chain-id `axiome-3`, transactions and validator votes of one network are
  not valid on the other, so neither can be replayed, and votes on the new network cannot count as double signing on
  the old one if the fallback is needed after the new network has produced blocks.
- **New nodes need one binary**: they start from the new genesis or through state sync instead of replaying the blocks
  of every past upgrade with its binary.

The cost is a longer pause than with an in-place upgrade, and new nodes have no history from before the migration.

## State Sync
Nodes serving snapshots (at least two, with RPC reachable) set in `app.toml`:
```toml
[state-sync]
snapshot-interval = 1000   # 0 (the default) disables snapshots
snapshot-keep-recent = 2
```
A new node starts with empty `data/` and `wasm/` directories and sets in `config.toml`:
```toml
[statesync]
enable = true
rpc_servers = "https://rpc1:443,https://rpc2:443"
trust_height = <recent height>
trust_hash = "<block hash at that height>"
trust_period = "168h0m0s"  # below the 30-day unbonding time
```
plus peers that serve snapshots. Snapshots come from nodes of the new network; the blocks of the old network are not
needed.

## Checks After the Start
```bash
axmd status | jq -r .node_info.network     # axiome-3
axmd version --long | grep -E "cosmos_sdk_version|cometbft"
axmd q wasm libwasmvm-version              # 2.3.7
axmd q upgrade module-versions
axmd q distribution params                 # burn_rate, validator_commission_rate: 0.3
axmd q staking params                      # min_commission_rate: 0.05
axmd q staking validator <valoper address>  # commission: 0.3 / 0.7 / 0.01
axmd q ibc client states
axmd q ibc-transfer params
axmd q ratelimit list-rate-limits          # an empty list
```

---

## Acknowledgements
IBC integration contributed by **@anillusory** (github.com/axiome-pro/axm-node pull request #2), who also found and
diagnosed the amino-JSON signing failure of contract messages.
Staking and distribution message encoders for contracts contributed by **@InlineDev** (pull request #1).
The REST route of the standard staking params and the rate limits of IBC transfers were proposed by **@Kaparin**
(pull request #4, on top of pull request #3 by **@marselzaripov1988**).

---

# Axiome Chain — Release Notes v2.2.1

This release raises the account activation threshold and enforces compliance across all existing accounts.
The upgrade requires a planned **in-place state upgrade** via a governance **Software Upgrade** proposal named **v2.2.1**.

---

## Summary

- **Activation threshold increased** from 100 AXM to 1 000 AXM (self-delegation).
- Accounts that no longer meet the new threshold are **automatically deactivated** during the upgrade.
- Accounts whose referral status requirements are no longer satisfied receive a **scheduled status downgrade** (1 hour after upgrade + staggered by 1 second per account).

---

## Changes

### 1) Activation Threshold — 100 → 1 000 AXM
- The minimum self-delegation required to keep an account active has been raised from **100 AXM** (100 000 000 uaxm) to **1 000 AXM** (1 000 000 000 uaxm).
- Affected file: `x/referral/keeper/keeper.go` — `OnBalanceChanged` now uses the new threshold for future activations.

### 2) Upgrade Handler (`v2.2.1`)
- A new upgrade handler is registered in `app/upgrades.go`.
- It calls `UpgradeDeactivateBelowThreshold`, which performs two phases:
  - **Phase 1 — Deactivation:** iterates over all referral accounts and deactivates those with `SelfDelegated < 1 000 AXM`.
  - **Phase 2 — Status downgrade scheduling:** checks every account with a non-trivial status; if requirements are no longer met and no downgrade is already scheduled, a downgrade is scheduled and an `EventStatusWillBeDowngraded` event is emitted.

### 3) New File
- `x/referral/keeper/upgrade_v221.go` — contains the `UpgradeDeactivateBelowThreshold` migration logic.

---

## Backward Compatibility
- Accounts that already meet the 1 000 AXM threshold are not affected.
- No new KV stores or module migrations are required.
- The upgrade is a one-time state correction; after it completes, the chain continues with the new threshold enforced at runtime.

---

# Axiome Chain — Release Notes v2.0.0
*(compared to v1.0.4)*

**Release date:** 2025-12-22

This release introduces new protocol-level modules and functionality.  
The upgrade requires a planned **in-place state upgrade** and adds new KV stores.  
Nodes must prepare for the upgrade via a governance **Software Upgrade** proposal named **v2.0.0**.

---

## Summary
- Added the **CosmWasm** module (WASM smart-contract execution).
- Added **Authz** and **Feegrant** modules from the Cosmos SDK.
- Added new KV stores: **wasm**, **authz**, **feegrant** (store migration required at upgrade height).
- CosmWasm parameters are initialized with default values in the upgrade handler.
- New CLI commands for smart-contract interaction (`axmd tx/query wasm …`), authorization delegation (authz), and fee grants (feegrant).

---

## Major Changes

### 1) CosmWasm
- Integrated the **wasmd** module: imports, keeper, and `AppModule` wired into the application.
- Enabled the following CosmWasm features:
  - `iterator`
  - `staking`
  - `distribution`
  - `cosmwasm_1_1`
  - `cosmwasm_1_2`
  - `cosmwasm_1_3`
  - `cosmwasm_1_4`
- In the **v2.0.0 upgrade handler**, CosmWasm parameters are set to default values (`wasmtypes.DefaultParams()`).

**Files:**
- `app/app.go` — store and module wiring, `StoreUpgrades` configuration for v2.0.0.
- `app/upgrades.go` — v2.0.0 upgrade handler, CosmWasm parameter initialization.
- `x/wasm/*` — module and Keeper initialization.

---

### 2) Authz and Feegrant
- Added modules:
  - **Authz** — delegation of message execution permissions.
  - **Feegrant** — grants for transaction fee payments.
- KV stores added for both modules and migrations enabled.

---

### 3) Store Migrations and Load Order
- When an upgrade plan named **v2.0.0** is present, the application adds new KV stores:
  - `wasm`
  - `authz`
  - `feegrant`
- The upgraded store is loaded via `UpgradeStoreLoader`.

---

## Compatibility and Protocol Changes
- A coordinated network upgrade at a fixed height via governance is required.
- This is a **state-breaking upgrade**:
  - new KV stores are added,
  - new transaction execution logic is enabled.
- New RPC and CLI endpoints become available for CosmWasm, Authz, and Feegrant.

---

## Upgrade Procedure for Validators and Node Operators

### 1. Vote (Governance)
- Vote for and pass a **Software Upgrade** proposal with:
  - **Name:** `v2.0.0`
  - **Upgrade height:** specified in the proposal

### 2. Before Upgrade Height
- Build or install the **v2.0.0** binary.
- Stop the node at the upgrade height  
  (or let it halt automatically if auto-halt is enabled).

### 3. At Upgrade Height
- Start the new **v2.0.0** binary.
- The node will:
  - run migrations,
  - add new KV stores: `wasm`, `authz`, `feegrant`.

### 4. After Upgrade
- Wait for synchronization.
- Verify API and CLI functionality.

---

## Post-Upgrade Checks
```bash
axmd q wasm params
axmd q wasm libwasmvm-version
axmd q authz grants
axmd q feegrant grants
```

---

## New CLI Capabilities

### CosmWasm
```bash
axmd tx wasm store <file.wasm> ...
axmd tx wasm instantiate <code-id> '{...}' ...
axmd tx wasm execute <contract-address> '{...}' ...
axmd q wasm contract-state smart <contract-address> '{...}'
```

### Authz
```bash
axmd tx authz ...
axmd q authz ...
```

### Feegrant
```bash
axmd tx feegrant ...
axmd q feegrant ...
```

> **Note:** The exact set of commands may depend on the Cosmos SDK and wasmd versions shipped with this release.

---

## Changes for Developers and Integrators
- New CosmWasm protobuf types and services are enabled.
- OpenAPI / Swagger generation includes additional WASM-related schemas and endpoints.
- Application initialization (`app/app.go`) respects upgrade info.
- Local upgrades must use the upgrade name **v2.0.0**.

---

## Backward Compatibility
- Existing module behavior is preserved.
- New modules are added as extensions.
- A one-time store migration is required.

---

## Acknowledgements
Thanks to all community members and contributors who helped prepare the **v2.0.0** release.
