#!/usr/bin/env python3
"""Lists the differences between two genesis files, grouped by path.

    genesis_diff.py <old.json> <new.json>

Prints one line per path pattern (array indices replaced by [*]): the kind of difference (changed, added, removed)
and how many places it affects. Exit status 0. Used to check that a migrated genesis differs from its export only
where it should, independently of the script that built it.
"""

import collections
import json
import sys


def walk(old, new, path, out):
    if isinstance(old, dict) and isinstance(new, dict):
        for key in old.keys() | new.keys():
            sub = f"{path}.{key}"
            if key not in new:
                out[(sub, "removed")] += 1
            elif key not in old:
                out[(sub, "added")] += 1
            else:
                walk(old[key], new[key], sub, out)
    elif isinstance(old, list) and isinstance(new, list):
        if len(old) != len(new):
            out[(f"{path} (length {len(old)} -> {len(new)})", "changed")] += 1
        for a, b in zip(old, new):
            walk(a, b, f"{path}[*]", out)
    elif old != new or type(old) is not type(new):
        out[(path, "changed")] += 1


def main():
    old, new = (json.load(open(p, encoding="utf-8")) for p in sys.argv[1:3])
    out = collections.Counter()
    walk(old, new, "", out)
    for (path, kind), n in sorted(out.items()):
        print(f"{kind:8} {n:6}  {path}")


if __name__ == "__main__":
    main()
