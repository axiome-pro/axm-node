# Test contracts

## axm-probe

A contract written for this chain, used by the tests of the node (`app/wasm_probe_test.go`, S33 of
`tests/localnet`). It is built with cosmwasm-std 2.3.7 and the `cosmwasm_2_2` feature, so its code requires every
capability the chain announces: `iterator`, `staking`, `stargate`, `cosmwasm_1_1` to `cosmwasm_1_4`, `cosmwasm_2_0` to
`cosmwasm_2_2`.

It also shows how a contract works with the referral module (`src/lib.rs`):

- it joins the referral tree with `MsgRegisterReferral` sent as `CosmosMsg::Any` (as `CosmosMsg::Stargate` for
  contracts on CosmWasm 1). The contract can register only itself, and has to before it delegates;
- it burns a partner fee with `MsgBurnPartnerFee`;
- it reads the tree with `QueryRequest::Grpc` (the answer is protobuf, decoded in `referral`) and with
  `QueryRequest::Stargate` (the answer is JSON). All six queries of `axiome.referral.v1beta1.Query` are allowed;
  the messages and the queries of other modules are not.

The messages and the queries are protobuf written by hand: two string fields need no code generator.

What it uses of each capability:

| Capability | Used |
|---|---|
| `iterator` | `Storage::range` |
| `staking` | `StakingMsg`, `DistributionMsg`, `StakingQuery` |
| `stargate` | `CosmosMsg::Stargate`, `QueryRequest::Stargate` |
| `cosmwasm_1_1` | `BankQuery::Supply` |
| `cosmwasm_1_2` | `WasmQuery::CodeInfo`, `WasmMsg::Instantiate2` with `instantiate2_address` |
| `cosmwasm_1_3` | `BankQuery::DenomMetadata`, `AllDenomMetadata`, `DistributionQuery::DelegatorWithdrawAddress` |
| `cosmwasm_1_4` | `DistributionQuery::DelegationRewards`, `DelegationTotalRewards`, `DelegatorValidators`; `range_keys`, `range_values` |
| `cosmwasm_2_0` | `CosmosMsg::Any`, `QueryRequest::Grpc`, payloads of submessages, `SubMsgResponse::msg_responses` |
| `cosmwasm_2_1` | BLS12-381 (`hash_to_g1`, `hash_to_g2`, `aggregate_g1`, `aggregate_g2`, `pairing_equality`), `secp256r1_verify`, `secp256r1_recover_pubkey` |
| `cosmwasm_2_2` | `migrate` with `MigrateInfo` and `#[migrate_version]` |

The IBC features of `stargate`, `cosmwasm_2_1` and `cosmwasm_2_2` are not used: contracts of this chain have no IBC
(code with IBC entry points is refused when it is stored), and neither is `DistributionMsg::FundCommunityPool`, which
the chain refuses.

## Build

```sh
./build.sh   # cargo with the wasm32-unknown-unknown target, wasm-opt (binaryen), python3
```

writes `app/testdata/axm_probe.wasm.gz` and prints the checksum of the code. The file is in git, so the tests of the
node need no Rust.

CosmWasm 2 refuses code with bulk memory operations or reference types, which Rust emits by default since 1.87 and
1.82. Contracts for a network are built with `cosmwasm/optimizer`. `build.sh` needs no container: it compiles for the
MVP CPU and replaces the few `memory.copy` and `memory.fill` of the precompiled standard library with loops.
