#!/usr/bin/env python3
"""Daily end-of-UTC-day snapshots of a coldkey from a public archive node.

Usage:
  python tools/archive/snapshot.py --label coldkey-a --start 2025-12-31 --end 2026-12-31
  python tools/archive/snapshot.py --coldkey <SS58> --label coldkey-a --start ... --end ...

Writes .cache/archive/snap-<label>.json (gitignored). Resumable: days already
saved are skipped. The archive node rate-limits historical reads
("Historical work rate limit exceeded", -32004); this retries with backoff.

Not tax advice.
"""
import argparse
import datetime as dt
import json
import os
import time

from archive_node import account, alpha_price_tao, block_hash, cache_path, day_end_blocks, has_staking_hotkeys, stake_info
from coldkeys import resolve


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--label", required=True, help="wallet label (used for file names)")
    p.add_argument("--coldkey", help="SS58 coldkey (prefer --wallets so it stays out of shell history)")
    p.add_argument("--wallets", default="wallets.json", help="gitignored label->coldkey file")
    p.add_argument("--start", required=True, help="first UTC day, YYYY-MM-DD (use the day before the tax year for an opening balance)")
    p.add_argument("--end", required=True, help="last UTC day, YYYY-MM-DD")
    a = p.parse_args()

    from scalecodec.utils.ss58 import ss58_decode

    pk = ss58_decode(resolve(a.label, a.wallets, a.coldkey))
    start, end = dt.date.fromisoformat(a.start), dt.date.fromisoformat(a.end)
    blocks = day_end_blocks(start, end)
    fn = cache_path(f"snap-{a.label}.json")
    snaps = json.load(open(fn)) if os.path.exists(fn) else {}
    d = start
    while d <= end:
        k = d.isoformat()
        if k in blocks and k not in snaps:
            n = blocks[k]
            try:
                h = block_hash(n)
                t = time.time()
                si = stake_info(pk, h) if has_staking_hotkeys(pk, h) else []
                nonce, free = account(pk, h)
                prices = {str(nu): alpha_price_tao(nu, h) for nu in sorted({x[1] for x in si})}
            except Exception as e:  # keep going; rerun to fill gaps
                print(k, "skipped:", repr(e)[:200], flush=True)
            else:
                snaps[k] = {"block": n, "nonce": nonce, "free": free,
                            "stake": [[hk, nu, st] for hk, nu, st in si], "price": prices}
                json.dump(snaps, open(fn, "w"))
                print(k, n, "positions", len(si), "%.1fs" % (time.time() - t), flush=True)
        d += dt.timedelta(days=1)


if __name__ == "__main__":
    main()
