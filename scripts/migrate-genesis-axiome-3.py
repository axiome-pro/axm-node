#!/usr/bin/env python3
"""Builds the genesis of axiome-3 (v2.3.0) from an export of axiome-1 (v2.2.1).

    python3 migrate-genesis-axiome-3.py export.json --genesis-time 2026-12-01T12:00:00Z --output genesis.json

Mainnet moves to v2.3.0 through an export: the network halts, its state is exported with `axmd export` of the
version it halted on, and a new network starts on v2.3.0 from the result of this script. The upgrade handler of v2.3.0 does not
run on that path, so the script makes the changes the handler makes in an in-place upgrade:

- distribution: `burn_rate` and `validator_commission_rate` are 0.3 (the December 2025 vote stored 3e17);
- staking: `min_commission_rate` is 0.05, and every validator gets a commission of 30% with a max rate of 70% and a
  max daily change of 1%, updated at the genesis time;
- ibc, transfer and ratelimit start from their default genesis (that of `axmd init` of v2.3.0: ibc-go v10, which
  has no capability module; no rate limits: a limit names a channel, and the new network has none yet);
- the block gas limit is 75 000 000 if the export has none (`max_gas` -1); a limit the export has, voted on
  axiome-1 before the halt, stays. `--max-gas` sets another one;
- the chain-id, the genesis time and, if given, the initial height of the new network.

And one the handler does not make, because only a genesis can: the bank metadata of the native tokens, `uaxm`
(display unit `axm`, 6 decimals, symbol AXM) and `uret` (`ret`, 6 decimals, symbol RET). axiome-1 has none, and no
message sets it. Nothing in the state machine depends on it; it is what `cosmos.bank.v1beta1.Query/DenomMetadata`
and `DenomsMetadata` answer, what a contract gets from `BankQuery::DenomMetadata`, and the unit in which
`SIGN_MODE_TEXTUAL` shows amounts.

Everything else stays as exported, the wasm params too.

The output depends only on the export and the arguments, so anyone can rebuild the published genesis from their
own export and compare its sha256. Only the Python standard library is used.
"""

import argparse
import datetime
import hashlib
import json
import re
import sys

SOURCE_VERSIONS = ("v2.2.1",)
BURN_RATE = "0.300000000000000000"
VALIDATOR_COMMISSION_RATE = "0.300000000000000000"
MIN_COMMISSION_RATE = "0.050000000000000000"
COMMISSION_RATES = {
    "rate": "0.300000000000000000",
    "max_rate": "0.700000000000000000",
    "max_change_rate": "0.010000000000000000",
}
# V230BlockMaxGas of app/upgrades.go
MAX_GAS = 75_000_000

# The genesis is written the way Go's encoding/json writes it: compact, with these characters escaped inside
# strings (they occur nowhere else in JSON). CometBFT stores the genesis in its database on the first start,
# re-encoded by encoding/json, and reads it from there on every later start. x/wasm keeps the init message of a
# contract byte for byte, so a node restarted before its first block would initialise another state than a node
# started once ("&" in the file, "\u0026" in the database) unless the file already is what Go writes.
GO_ESCAPES = (
    ("&", "\\u0026"),
    ("<", "\\u003c"),
    (">", "\\u003e"),
    ("\u2028", "\\u2028"),
    ("\u2029", "\\u2029"),
)

# The bank metadata of the native tokens, in the field order of `axmd export` and sorted by the base denom as the
# bank module stores it. Metadata the export already has for a denom is kept.
DENOM_METADATA = json.loads("""[
{"description":"The native token of Axiome Chain: staking and transaction fees",
"denom_units":[{"denom":"uaxm","exponent":0,"aliases":[]},{"denom":"axm","exponent":6,"aliases":[]}],
"base":"uaxm","display":"axm","name":"Axiome","symbol":"AXM","uri":"","uri_hash":""},
{"description":"The referral token of Axiome Chain",
"denom_units":[{"denom":"uret","exponent":0,"aliases":[]},{"denom":"ret","exponent":6,"aliases":[]}],
"base":"uret","display":"ret","name":"RET","symbol":"RET","uri":"","uri_hash":""}
]""")

# The sections `axmd init` of v2.3.0 writes for the modules that are new in v2.3.0 (ibc-go v10 and the rate limits
# of transfers). Without them the SDK skips their InitGenesis: no transfer port, no IBC params, no hour epoch of
# the rate limits. A test of the app compares them with its default genesis.
NEW_SECTIONS = json.loads("""{
"ibc":{"client_genesis":{"clients":[],"clients_consensus":[],"clients_metadata":[],"params":{"allowed_clients":["*"]},
"create_localhost":false,"next_client_sequence":"0"},"connection_genesis":{"connections":[],
"client_connection_paths":[],"next_connection_sequence":"0","params":{"max_expected_time_per_block":"30000000000"}},
"channel_genesis":{"channels":[],"acknowledgements":[],"commitments":[],"receipts":[],"send_sequences":[],
"recv_sequences":[],"ack_sequences":[],"next_channel_sequence":"0"},"client_v2_genesis":{"counterparty_infos":[]},
"channel_v2_genesis":{"acknowledgements":[],"commitments":[],"receipts":[],"async_packets":[],"send_sequences":[]}},
"transfer":{"port_id":"transfer","denoms":[],"params":{"send_enabled":true,"receive_enabled":true},
"total_escrowed":[]},
"ratelimit":{"params":{},"rate_limits":[],"whitelisted_address_pairs":[],"blacklisted_denoms":[],
"pending_send_packet_sequence_numbers":[],"hour_epoch":{"epoch_number":"0","duration":"3600s",
"epoch_start_time":"0001-01-01T00:00:00Z","epoch_start_height":"0"},"pending_recv_packet_sequence_numbers":[]}
}""")


def fail(msg):
    sys.exit(f"migrate-genesis-axiome-3: {msg}")


def no_floats(value):
    # every number of a genesis is an integer; a float would not survive the round trip unchanged
    fail(f"unexpected non-integer number {value} in the export")


def parse_args():
    p = argparse.ArgumentParser(description="Build the v2.3.0 genesis (axiome-3) from an export of axiome-1 (v2.2.1).")
    p.add_argument("export", help="output of `axmd export` of the version the network halted on")
    p.add_argument("--genesis-time", required=True, help="start of the new network, UTC: YYYY-MM-DDTHH:MM:SSZ")
    p.add_argument("--output", "-o", default="genesis.json", help="default: genesis.json")
    p.add_argument("--chain-id", default="axiome-3", help="chain-id of the new network (default: axiome-3)")
    p.add_argument("--initial-height", type=int, help="initial height of the new network (default: as exported)")
    p.add_argument("--source-chain-id", default="axiome-1", help="expected chain-id of the export (default: axiome-1)")
    p.add_argument("--source-version", help=f"expected app_version of the export (default: {' or '.join(SOURCE_VERSIONS)})")
    p.add_argument("--max-gas", type=int, help=f"block gas limit (default: that of the export, {MAX_GAS} if it has none)")
    return p.parse_args()


def check_time(value):
    if not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", value):
        fail(f"--genesis-time {value!r}: expected YYYY-MM-DDTHH:MM:SSZ")
    try:
        datetime.datetime.strptime(value, "%Y-%m-%dT%H:%M:%SZ")
    except ValueError as e:
        fail(f"--genesis-time {value!r}: {e}")


def check_export(g, args):
    if g.get("chain_id") != args.source_chain_id:
        fail(f"the export is of chain {g.get('chain_id')!r}, expected {args.source_chain_id!r}")
    versions = (args.source_version,) if args.source_version else SOURCE_VERSIONS
    if g.get("app_version") not in versions:
        fail(f"the export was made by {g.get('app_version')!r}, expected {' or '.join(map(repr, versions))}")
    app = g.get("app_state")
    if not isinstance(app, dict) or "staking" not in app or "distribution" not in app or "bank" not in app:
        fail("no app_state with bank, staking and distribution: not an export")
    present = [name for name in NEW_SECTIONS if name in app]
    if present:
        fail(f"the export already has {', '.join(present)}: it is not an export of axiome-1 or was migrated already")
    block = g.get("consensus", {}).get("params", {}).get("block")
    if not isinstance(block, dict) or not re.fullmatch(r"-?[0-9]+", str(block.get("max_gas"))):
        fail("no consensus.params.block.max_gas in the export")
    staking = app["staking"]
    if "min_commission_rate" in staking["params"] or any("commission" in v for v in staking["validators"]):
        fail("staking already has commissions: the export was migrated already")


def with_commission(validator, commission):
    # in the field order of axiome.staking.v1beta1.Validator: commission (10) comes before min_self_delegation (11)
    out = {}
    for key, value in validator.items():
        if key == "min_self_delegation":
            out["commission"] = commission
        out[key] = value
    out.setdefault("commission", commission)
    return out


def migrate(g, args):
    g["chain_id"] = args.chain_id
    g["genesis_time"] = args.genesis_time
    if args.initial_height is not None:
        g["initial_height"] = args.initial_height

    app = g["app_state"]
    distribution = app["distribution"]["params"]
    distribution["burn_rate"] = BURN_RATE
    distribution["validator_commission_rate"] = VALIDATOR_COMMISSION_RATE

    staking = app["staking"]
    staking["params"]["min_commission_rate"] = MIN_COMMISSION_RATE
    commission = {"commission_rates": COMMISSION_RATES, "update_time": args.genesis_time}
    staking["validators"] = [with_commission(v, commission) for v in staking["validators"]]

    block = g["consensus"]["params"]["block"]
    exported = int(block["max_gas"])
    if args.max_gas is not None:
        block["max_gas"], source = str(args.max_gas), "--max-gas"
    elif exported > 0:
        source = "kept from the export"
    else:
        block["max_gas"], source = str(MAX_GAS), f"the export has {exported}"

    bank = app["bank"]
    metadata = {m["base"]: m for m in bank.get("denom_metadata") or []}
    added = [m["base"] for m in DENOM_METADATA if m["base"] not in metadata]
    for m in DENOM_METADATA:
        metadata.setdefault(m["base"], m)
    bank["denom_metadata"] = [metadata[base] for base in sorted(metadata)]

    app.update(NEW_SECTIONS)
    # `axmd export` writes the modules in alphabetical order
    g["app_state"] = {name: app[name] for name in sorted(app)}
    upload = app.get("wasm", {}).get("params", {}).get("code_upload_access", {}).get("permission", "?")
    return len(staking["validators"]), f"{block['max_gas']} ({source})", upload, added


def main():
    args = parse_args()
    check_time(args.genesis_time)
    if args.initial_height is not None and args.initial_height < 1:
        fail("--initial-height must be at least 1")
    if args.max_gas is not None and args.max_gas < 1:
        fail("--max-gas must be at least 1")
    with open(args.export, encoding="utf-8") as f:
        g = json.load(f, parse_float=no_floats, parse_constant=no_floats)
    check_export(g, args)
    validators, max_gas, upload, metadata = migrate(g, args)

    text = json.dumps(g, ensure_ascii=False, separators=(",", ":"))
    for char, escaped in GO_ESCAPES:
        text = text.replace(char, escaped)
    data = text.encode("utf-8")
    with open(args.output, "wb") as f:
        f.write(data)

    print(f"chain-id        {g['chain_id']}", file=sys.stderr)
    print(f"genesis time    {g['genesis_time']}", file=sys.stderr)
    print(f"initial height  {g['initial_height']}", file=sys.stderr)
    print(f"validators      {validators} (commission 30% / 70% / 1%)", file=sys.stderr)
    print(f"block max gas   {max_gas}", file=sys.stderr)
    print(f"source          {args.source_chain_id} on {g['app_version']}", file=sys.stderr)
    print(f"code upload     {upload} (as exported)", file=sys.stderr)
    print(f"denom metadata  {', '.join(metadata) or 'as exported'} (added)", file=sys.stderr)
    print(f"written         {args.output}", file=sys.stderr)
    print(f"sha256          {hashlib.sha256(data).hexdigest()}", file=sys.stderr)
    print(f"check it with   axmd genesis validate {args.output}  (v2.3.0)", file=sys.stderr)


if __name__ == "__main__":
    main()
