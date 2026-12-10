#!/usr/bin/env python3
"""Turn a mainnet export into a local fork with several validators.

usage: fork_genesis.py <export.json> <out.json> <chain-id> <pubkeys,...> <government> <users,...>

The largest bonded validators, one per local consensus key, keep their stake and get the
local keys; every other bonded validator becomes unbonded and jailed. The bonded and not
bonded pools follow the new statuses. The government account and the users get 1 000 000
AXM each and join the referral tree at the top level; proposals last one minute, the
unbonding time is one hour and downtime is not slashed.
"""
import base64
import datetime
import hashlib
import json
import sys

CHARSET = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
DENOM = "uaxm"
POWER_REDUCTION = 10**6
FUNDS = 1_000_000 * 10**6


def bech32_polymod(values):
    gen = [0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3]
    chk = 1
    for v in values:
        b = chk >> 25
        chk = (chk & 0x1FFFFFF) << 5 ^ v
        for i in range(5):
            chk ^= gen[i] if ((b >> i) & 1) else 0
    return chk


def bech32_encode(hrp, data8):
    acc, bits, data5 = 0, 0, []
    for b in data8:
        acc = (acc << 8) | b
        bits += 8
        while bits >= 5:
            bits -= 5
            data5.append((acc >> bits) & 31)
    if bits:
        data5.append((acc << (5 - bits)) & 31)
    hrp_exp = [ord(x) >> 5 for x in hrp] + [0] + [ord(x) & 31 for x in hrp]
    polymod = bech32_polymod(hrp_exp + data5 + [0] * 6) ^ 1
    return hrp + "1" + "".join(CHARSET[d] for d in data5 + [(polymod >> 5 * (5 - i)) & 31 for i in range(6)])


def valcons(pubkey_b64):
    return bech32_encode("axmvalcons", hashlib.sha256(base64.b64decode(pubkey_b64)).digest()[:20])


def module_address(name):
    return bech32_encode("axm", hashlib.sha256(name.encode()).digest()[:20])


def main():
    src, dst, chain_id, pubkeys, government, users = sys.argv[1:7]
    pubkeys = pubkeys.split(",")
    accounts = [government] + users.split(",")

    g = json.load(open(src))
    a = g["app_state"]
    g["chain_id"] = chain_id
    g["genesis_time"] = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    g["consensus"]["validators"] = []  # the app returns the validator set from staking genesis

    st = a["staking"]
    vals = st["validators"]
    bonded = sorted((v for v in vals if v["status"] == "BOND_STATUS_BONDED"), key=lambda v: -int(v["tokens"]))
    kept = bonded[: len(pubkeys)]
    renamed = {}
    for v, pk in zip(kept, pubkeys):
        renamed[valcons(v["consensus_pubkey"]["key"])] = valcons(pk)
        v["consensus_pubkey"] = {"@type": "/cosmos.crypto.ed25519.PubKey", "key": pk}
    for v in bonded[len(pubkeys):]:
        v["status"] = "BOND_STATUS_UNBONDED"
        v["jailed"] = True
    powers = [int(v["tokens"]) // POWER_REDUCTION for v in kept]
    st["last_validator_powers"] = [{"address": v["operator_address"], "power": str(p)} for v, p in zip(kept, powers)]
    st["last_total_power"] = str(sum(powers))
    st["params"]["unbonding_time"] = "3600s"

    bonded_tokens = sum(int(v["tokens"]) for v in kept)
    not_bonded_tokens = sum(int(v["tokens"]) for v in vals if v["status"] != "BOND_STATUS_BONDED")
    not_bonded_tokens += sum(int(e["balance"]) for u in st.get("unbonding_delegations", []) for e in u["entries"])

    bank = a["bank"]
    balances = {b["address"]: b for b in bank["balances"]}

    def set_denom(addr, amount):
        b = balances.get(addr)
        if b is None:
            b = {"address": addr, "coins": []}
            bank["balances"].append(b)
            balances[addr] = b
        before = next((int(c["amount"]) for c in b["coins"] if c["denom"] == DENOM), 0)
        b["coins"] = sorted([c for c in b["coins"] if c["denom"] != DENOM] + [{"denom": DENOM, "amount": str(amount)}],
                            key=lambda c: c["denom"])
        return before

    moved = bonded_tokens + not_bonded_tokens
    moved -= set_denom(module_address("bonded_tokens_pool"), bonded_tokens)
    moved -= set_denom(module_address("not_bonded_tokens_pool"), not_bonded_tokens)
    if moved != 0:
        sys.exit(f"pool recalculation moved {moved} {DENOM}")

    auth = a["auth"]
    number = max(int(acc.get("account_number", acc.get("base_account", {}).get("account_number", 0))) for acc in auth["accounts"])
    known = {acc.get("address") for acc in auth["accounts"]}
    for addr in accounts:
        set_denom(addr, FUNDS)
        if addr not in known:
            number += 1
            auth["accounts"].append({"@type": "/cosmos.auth.v1beta1.BaseAccount", "address": addr, "pub_key": None,
                                     "account_number": str(number), "sequence": "0"})
    for s in bank["supply"]:
        if s["denom"] == DENOM:
            s["amount"] = str(int(s["amount"]) + FUNDS * len(accounts))

    a["referral"]["top_level_accounts"] += [{"address": addr, "status": "STATUS_NEW"} for addr in accounts]
    a["vote"]["government"] = [government]
    a["vote"]["params"]["vote_period"] = 1
    sp = a["slashing"]["params"]
    sp.update(signed_blocks_window="1000", downtime_jail_duration="60s", slash_fraction_downtime="0")
    for si in a["slashing"].get("signing_infos", []):
        if si["address"] in renamed:
            si["address"] = si["validator_signing_info"]["address"] = renamed[si["address"]]
    for mb in a["slashing"].get("missed_blocks", []):
        if mb["address"] in renamed:
            mb["address"] = renamed[mb["address"]]
    a["genutil"]["gen_txs"] = []

    json.dump(g, open(dst, "w"))
    total = sum(powers)
    for v, p in zip(kept, powers):
        print(f"  {v['description']['moniker']:<24} {v['operator_address']} power {p} ({100 * p / total:.1f}%)")


if __name__ == "__main__":
    main()
