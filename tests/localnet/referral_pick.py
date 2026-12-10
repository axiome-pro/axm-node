#!/usr/bin/env python3
"""Picks the account of the referral tree a test account registers under.

usage: referral_pick.py <genesis.json> [levels]

Prints "<address> <depth> <ancestor,ancestor,...>": the account with the most
ancestors above the lowest status among the `levels` (14) accounts that get a
share of a delegation made below it, the deeper the better. The ancestors start
with the account itself. Accounts with a status downgrade scheduled are avoided:
the old and the new network reach the time of a downgrade at different heights.
"""
import json
import sys


def main():
    genesis = json.load(open(sys.argv[1]))
    levels = int(sys.argv[2]) if len(sys.argv) > 2 else 14
    ref = genesis["app_state"]["referral"]
    parent, status = {}, {}
    for top in ref.get("top_level_accounts", []):
        status[top["address"]] = top.get("status", "STATUS_NEW")
    for group in ref.get("other_accounts", []):
        for child in group["referrals"]:
            parent[child["address"]] = group["referrer"]
            status[child["address"]] = child.get("status", "STATUS_NEW")
    unstable = {d["account"] for d in ref.get("downgrades", [])}

    def chain(addr):
        out = [addr]
        while out[-1] in parent and len(out) < levels:
            out.append(parent[out[-1]])
        return out

    def depth(addr):
        n = 0
        while addr in parent:
            addr = parent[addr]
            n += 1
        return n

    best = None
    for addr in sorted(status):
        ancestors = chain(addr)
        if unstable & set(ancestors):
            continue
        key = (sum(1 for a in ancestors if status[a] != "STATUS_NEW"), len(ancestors), depth(addr))
        if best is None or key > best[0]:
            best = (key, addr, ancestors)
    if best is None:
        sys.exit("no account without a scheduled downgrade among its ancestors")
    print(best[1], depth(best[1]), ",".join(best[2]))


if __name__ == "__main__":
    main()
