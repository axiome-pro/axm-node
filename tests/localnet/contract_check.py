#!/usr/bin/env python3
"""Checks that contracts answer the same before and after the migration through an export.

    contract_check.py discover <rpc> <genesis.json> <queries.json> [--height N] [--extra <contract>]...
    contract_check.py query    <rpc> <queries.json> <results.json> [--height N]
    contract_check.py compare  <base1.json> <base2.json> <new.json>
    contract_check.py wasm-diff <export-a.json> <export-b.json>
    contract_check.py exec-compare <exec-a.jsonl> <exec-b.jsonl>

discover finds the smart queries of every contract of a genesis or export (and of the --extra contracts): a query with an unknown variant fails with the
list of the variants the contract knows, and each variant is tried without arguments, as a unit variant, and with
the required fields filled with the contract's creator (addresses), "uaxm" (denoms) or small numbers. The queries
that succeed are kept. query runs them at one height through CometBFT abci_query. compare takes two runs on the old
network (base1, base2, some blocks apart) and one on the new network: the answers that did not change between base1
and base2 must be identical on the new network; the ones that changed depend on the block time or height and are
only counted. wasm-diff lists the contracts whose stored state or info differs between two exports.

exec-compare compares the recorded results of the same contract transactions on two networks (lines of
{step, code, events} or {step, data}, written by the harness): step by step the codes, event types, attribute keys
and values, and the query answers must be equal, except the values of the keys a step lists in "volatile" (they
depend on the block time or on randomness). An {"alias": name, "value": v} line replaces the string v by name
everywhere in its file: a token id picked at random is then compared by its role.
"""

import argparse
import base64
import concurrent.futures
import json
import re
import sys
import urllib.request

SMART = "/cosmwasm.wasm.v1.Query/SmartContractState"
PROBE = '{"__probe__":{}}'
ADDRESS_FIELDS = {"address", "addr", "owner", "user", "account", "spender", "holder", "wallet", "staker",
                  "recipient", "sender", "player", "member", "voter", "delegator", "referral", "referrer"}
FILL = {"denom": "uaxm", "limit": 10, "id": 1, "code_id": 1, "token_id": "1", "round": 1, "page": 1}


def varint(n):
    out = bytearray()
    while True:
        b = n & 0x7F
        n >>= 7
        out.append(b | (0x80 if n else 0))
        if not n:
            return bytes(out)


def field(num, data):
    return varint(num << 3 | 2) + varint(len(data)) + data


def read_varint(buf, i):
    shift = n = 0
    while True:
        b = buf[i]
        i += 1
        n |= (b & 0x7F) << shift
        shift += 7
        if not b & 0x80:
            return n, i


def first_bytes_field(buf):
    i = 0
    while i < len(buf):
        key, i = read_varint(buf, i)
        if key & 7 != 2:
            raise ValueError("unexpected wire type")
        size, i = read_varint(buf, i)
        if key >> 3 == 1:
            return buf[i:i + size]
        i += size
    return b""


def smart(rpc, contract, query, height=None):
    """(ok, answer): the JSON answer of the contract, or the error log."""
    params = {"path": SMART, "data": field(1, contract.encode()).hex() + field(2, query.encode()).hex(), "prove": False}
    if height:
        params["height"] = str(height)
    body = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "abci_query", "params": params}).encode()
    req = urllib.request.Request(rpc, body, {"Content-Type": "application/json"})
    for attempt in range(3):
        try:
            res = json.load(urllib.request.urlopen(req, timeout=30))["result"]["response"]
            break
        except Exception:
            if attempt == 2:
                raise
    if res.get("code", 0) != 0:
        return False, res.get("log", "")
    return True, first_bytes_field(base64.b64decode(res.get("value") or "")).decode()


def variants(log):
    m = re.search(r"unknown variant `[^`]*`, expected (?:one of )?(.*?)(?:: query wasm|$)", log)
    return re.findall(r"`([^`]+)`", m.group(1)) if m else []


def try_variant(rpc, contract, creator, variant, height):
    """the first form of the query that succeeds, or None"""
    args = {}
    for _ in range(6):
        q = json.dumps({variant: args}, separators=(",", ":"))
        ok, ans = smart(rpc, contract, q, height)
        if ok:
            return q
        m = re.search(r"missing field `([^`]+)`", ans)
        if m:
            name = m.group(1)
            if name in ADDRESS_FIELDS or name.endswith("_address") or name.endswith("_addr"):
                args[name] = creator
            elif name in FILL:
                args[name] = FILL[name]
            else:
                return None
            continue
        if "invalid type: map" in ans and "expected a string" in ans and not args:
            q = json.dumps(variant)
            return q if smart(rpc, contract, q, height)[0] else None
        return None
    return None


def discover(a):
    g = json.load(open(a.genesis))
    contracts = [(c["contract_address"], c["contract_info"]["code_id"], c["contract_info"]["creator"])
                 for c in g["app_state"].get("wasm", {}).get("contracts", [])]
    contracts += [(c, "", c) for c in a.extra]

    def one(c):
        addr, code, creator = c
        ok, log = smart(a.rpc, addr, PROBE, a.height)
        found = []
        for v in ([] if ok else variants(log)):
            q = try_variant(a.rpc, addr, creator, v, a.height)
            if q:
                found.append({"contract": addr, "code_id": code, "variant": v, "query": q})
        return addr, found

    queries, silent = [], 0
    with concurrent.futures.ThreadPoolExecutor(16) as ex:
        for addr, found in ex.map(one, contracts):
            queries += found
            silent += not found
    json.dump(queries, open(a.out, "w"), indent=1)
    print(f"{len(contracts)} contracts, {len(queries)} queries, {silent} contracts without a query that answers")


def run_queries(a):
    queries = json.load(open(a.queries))

    def one(q):
        ok, ans = smart(a.rpc, q["contract"], q["query"], a.height)
        return f"{q['contract']} {q['query']}", {"ok": ok, "answer": ans}

    with concurrent.futures.ThreadPoolExecutor(16) as ex:
        results = dict(ex.map(one, queries))
    json.dump(results, open(a.out, "w"), indent=1)
    print(f"{len(results)} queries, {sum(not r['ok'] for r in results.values())} failed")


def compare(a):
    b1, b2, new = (json.load(open(p)) for p in (a.base1, a.base2, a.new))
    moving = [k for k in b2 if b1.get(k) != b2[k]]
    stable = [k for k in b2 if b1.get(k) == b2[k]]
    differ = [k for k in stable if new.get(k) != b2[k]]
    contracts = {k.split(" ", 1)[0] for k in stable}
    print(f"{len(stable)} stable answers of {len(contracts)} contracts, {len(differ)} differ on the new network; "
          f"{len(moving)} answers change with the block (not compared)")
    for k in differ[:20]:
        print(f"  {k}\n    old: {b2[k]['answer'][:300]}\n    new: {new.get(k, {}).get('answer', '<missing>')[:300]}")
    for k in moving[:5]:
        print(f"  changes with the block: {k[:120]}\n    old: {b2[k]['answer'][:200]}\n    new: {new.get(k, {}).get('answer', '<missing>')[:200]}")
    sys.exit(1 if differ else 0)


def wasm_diff(a):
    def load(p):
        w = json.load(open(p))["app_state"]["wasm"]
        return w, {c["contract_address"]: c for c in w["contracts"]}

    (wa, ca), (wb, cb) = load(a.a), load(a.b)
    out = []
    for addr in sorted(ca.keys() | cb.keys()):
        if addr not in cb:
            out.append(f"removed {addr}")
        elif addr not in ca:
            out.append(f"added   {addr} code {cb[addr]['contract_info']['code_id']}")
        else:
            x, y = ca[addr], cb[addr]
            sa = {m["key"]: m["value"] for m in x["contract_state"]}
            sb = {m["key"]: m["value"] for m in y["contract_state"]}
            if sa != sb:
                keys = {k for k in sa.keys() | sb.keys() if sa.get(k) != sb.get(k)}
                out.append(f"state   {addr} ({len(keys)} keys)")
            for part in ("contract_info", "contract_code_history"):
                if x.get(part) != y.get(part):
                    out.append(f"{part.split('_')[1]:7} {addr}")
    if [c["code_id"] for c in wa["codes"]] != [c["code_id"] for c in wb["codes"]] or \
            any(c1 != c2 for c1, c2 in zip(wa["codes"], wb["codes"])):
        out.append("codes differ")
    print("\n".join(out))


def load_exec(path):
    records = [json.loads(line) for line in open(path, encoding="utf-8")]
    aliases = {r["value"]: r["alias"] for r in records if "alias" in r}
    steps = []
    for rec in (r for r in records if "alias" not in r):
        def sub(x):
            if isinstance(x, dict):
                return {k: sub(v) for k, v in x.items()}
            if isinstance(x, list):
                return [sub(v) for v in x]
            return aliases.get(x, x) if isinstance(x, str) else x

        rec = sub(rec)
        for value, name in aliases.items():  # the step of a query names its arguments
            rec["step"] = rec["step"].replace(f'"{value}"', f'"{name}"')
        steps.append(rec)
    return steps


def same(a, b, volatile, path, out):
    """appends to out the paths where a and b differ outside the volatile keys"""
    if isinstance(a, dict) and isinstance(b, dict):
        if list(a) != list(b):
            out.append(f"{path}: keys {list(a)} != {list(b)}")
            return
        for k in a:
            if k not in volatile:
                same(a[k], b[k], volatile, f"{path}.{k}", out)
    elif isinstance(a, list) and isinstance(b, list):
        if len(a) != len(b):
            out.append(f"{path}: {len(a)} != {len(b)} items")
            return
        for i, (x, y) in enumerate(zip(a, b)):
            same(x, y, volatile, f"{path}[{i}]", out)
    elif a != b:
        out.append(f"{path}: {str(a)[:120]!r} != {str(b)[:120]!r}")


def exec_compare(a):
    sa, sb = load_exec(a.a), load_exec(a.b)
    diffs, volatile_values = [], 0
    if [s["step"] for s in sa] != [s["step"] for s in sb]:
        diffs.append(f"steps differ: {[s['step'] for s in sa]} != {[s['step'] for s in sb]}")
    for x, y in zip(sa, sb):
        vol = set(x.get("volatile", []))
        if "events" in x:
            # attributes as key -> value maps, so that volatile keys can be skipped
            ex = [{"type": e["type"], "attributes": {at["key"]: at["value"] for at in e["attributes"]}} for e in x["events"]]
            ey = [{"type": e["type"], "attributes": {at["key"]: at["value"] for at in e["attributes"]}} for e in y.get("events", [])]
            same({"code": x.get("code"), "events": ex}, {"code": y.get("code"), "events": ey}, vol, x["step"], diffs)
            volatile_values += sum(1 for e in ex for k in e["attributes"] if k in vol)
        else:
            same({k: v for k, v in x.items() if k != "volatile"}, {k: v for k, v in y.items() if k != "volatile"}, vol,
                 x["step"], diffs)
    print(f"{len(sa)} steps, {len(diffs)} differences, {volatile_values} volatile event values not compared")
    for d in diffs[:20]:
        print(f"  {d}")
    sys.exit(1 if diffs else 0)


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="cmd", required=True)
    d = sub.add_parser("discover")
    d.add_argument("rpc"), d.add_argument("genesis"), d.add_argument("out"), d.add_argument("--height", type=int)
    d.add_argument("--extra", action="append", default=[])
    q = sub.add_parser("query")
    q.add_argument("rpc"), q.add_argument("queries"), q.add_argument("out"), q.add_argument("--height", type=int)
    c = sub.add_parser("compare")
    c.add_argument("base1"), c.add_argument("base2"), c.add_argument("new")
    w = sub.add_parser("wasm-diff")
    w.add_argument("a"), w.add_argument("b")
    e = sub.add_parser("exec-compare")
    e.add_argument("a"), e.add_argument("b")
    a = p.parse_args()
    {"discover": discover, "query": run_queries, "compare": compare, "wasm-diff": wasm_diff,
     "exec-compare": exec_compare}[a.cmd](a)


if __name__ == "__main__":
    main()
