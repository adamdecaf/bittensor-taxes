#!/usr/bin/env python3
"""Find the coldkey's own extrinsics and decode their events (archive node).

The account nonce only changes when the coldkey itself signs an extrinsic, so
between two daily snapshots whose nonce differs we bisect to the exact blocks.
Incoming transfers from others do NOT change the nonce and are not found here.

Usage:
  python tools/archive/events.py --label coldkey-a [--wallets wallets.json]

Reads  .cache/archive/snap-<label>.json (from snapshot.py)
Writes .cache/archive/events-<label>.json (gitignored)

Not tax advice.
"""
import argparse
import json
import os

from archive_node import ARCHIVE_URL, account, block_hash, cache_path
from coldkeys import resolve


def nonce_at(pk, n):
    return account(pk, block_hash(n))[0]


def find_nonce_blocks(pk, lo, hi, n_lo, n_hi, out):
    """Collect blocks b in (lo, hi] where nonce(b) > nonce(b-1)."""
    if n_lo == n_hi:
        return
    if hi - lo == 1:
        out.append(hi)
        return
    m = (lo + hi) // 2
    n_m = nonce_at(pk, m)
    find_nonce_blocks(pk, lo, m, n_lo, n_m, out)
    find_nonce_blocks(pk, m, hi, n_m, n_hi, out)


def mentions(attrs, ss58, pk_hex):
    js = json.dumps(attrs, default=str).lower()
    return ss58 in js or pk_hex in js.replace("0x", "")


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--label", required=True)
    p.add_argument("--coldkey")
    p.add_argument("--wallets", default="wallets.json")
    a = p.parse_args()

    from scalecodec.utils.ss58 import ss58_decode
    from substrateinterface import SubstrateInterface

    ss58 = resolve(a.label, a.wallets, a.coldkey)
    pk = ss58_decode(ss58)
    snaps = json.load(open(cache_path(f"snap-{a.label}.json")))
    days = sorted(snaps)
    fn = cache_path(f"events-{a.label}.json")
    out = json.load(open(fn)) if os.path.exists(fn) else {}
    s = SubstrateInterface(url=ARCHIVE_URL)
    for prev, day in zip(days, days[1:]):
        A, B = snaps[prev], snaps[day]
        if A["nonce"] == B["nonce"] or day in out:
            continue
        blocks = []
        find_nonce_blocks(pk, A["block"], B["block"], A["nonce"], B["nonce"], blocks)
        evs = []
        for blk in blocks:
            h = block_hash(blk)
            for e in s.get_events(block_hash=h):
                ev = e.value
                if mentions(ev["attributes"], ss58, pk):
                    evs.append({"block": blk, "extrinsic_idx": ev.get("extrinsic_idx"),
                                "module": ev["module_id"], "event": ev["event_id"],
                                "attrs": ev["attributes"]})
        out[day] = evs
        json.dump(out, open(fn, "w"), default=str)
        print(day, len(blocks), "extrinsic blocks,", len(evs), "events", flush=True)


if __name__ == "__main__":
    main()
