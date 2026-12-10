#!/usr/bin/env python3
"""Find blocks where the coldkey's nonce or free balance changed, and decode their events.

The account nonce only changes when the coldkey itself signs an extrinsic. The
free balance also changes when TAO is received from another account. Between
two daily snapshots whose (nonce, free) differ we bisect to the exact blocks,
so the coldkey's own extrinsics AND incoming TAO transfers are found.
Incoming alpha stake moved in from another coldkey changes neither value and
is not found here (income.py cannot tell it from emission; see the README).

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


def state_at(pk, n):
    """(nonce, free_rao) at block n."""
    return account(pk, block_hash(n))


def find_change_blocks(pk, lo, hi, s_lo, s_hi, out):
    """Collect blocks b in (lo, hi] where (nonce, free)(b) != (nonce, free)(b-1)."""
    if s_lo == s_hi:
        return
    if hi - lo == 1:
        out.append(hi)
        return
    m = (lo + hi) // 2
    s_m = state_at(pk, m)
    find_change_blocks(pk, lo, m, s_lo, s_m, out)
    find_change_blocks(pk, m, hi, s_m, s_hi, out)


def mentions(attrs, ss58, pk_hex):
    """True if the event attributes mention the coldkey (ss58 or 32-byte public key).

    The comparison is case-insensitive: the attributes JSON is lowercased, so the
    needles are lowercased too. Comparing the mixed-case ss58 against the
    lowercased JSON never matched, which produced empty events files.
    """
    js = json.dumps(attrs, default=str).lower()
    if ss58 and ss58.lower() in js:
        return True
    if isinstance(pk_hex, (bytes, bytearray)):
        pk_hex = pk_hex.hex()
    pk = (pk_hex or "").lower()
    if pk.startswith("0x"):
        pk = pk[2:]
    return bool(pk) and pk in js.replace("0x", "")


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
        if (A["nonce"], A["free"]) == (B["nonce"], B["free"]) or day in out:
            continue
        blocks = []
        find_change_blocks(pk, A["block"], B["block"], (A["nonce"], A["free"]), (B["nonce"], B["free"]), blocks)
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
        print(day, len(blocks), "changed blocks,", len(evs), "events", flush=True)


if __name__ == "__main__":
    main()
