#!/usr/bin/env python3
"""Daily income and swap legs from archive-node snapshots and events.

Daily income for a UTC day = change in staked alpha per (hotkey, netuid) between
the previous day's last block and this day's last block, minus alpha added or
removed by the coldkey's own StakeAdded / StakeRemoved events that day. It is
valued at the subnet's alpha price in TAO on the day's last block, times the
TAO/USD price for that UTC day.

On days with no own extrinsics, positions are summed per subnet so a hotkey
change does not show up as income plus a loss.

Usage:
  python tools/archive/income.py --label coldkey-a [--tao-usd-csv internal/pricehistory/tao-usd-max.csv]

Writes (gitignored):
  out/archive/<label>-daily-income-<year>.csv
  out/archive/<label>-swaps-<year>.csv
  out/archive/<label>-transfers-<year>.csv

Gaps: incoming transfers/stake from others, unclaimed root rewards, fee legs,
registration burns and liquidity events are not classified yet. Treat results
as a cross-check, not a filing figure. Not tax advice.
"""
import argparse
import csv
import datetime as dt
import glob
import json
import os

from archive_node import cache_path

RAO = 1e9


def load_tao_usd(path):
    """Repo price table (snapped_at,price,...), keyed by the UTC date in snapped_at,
    the same way internal/pricehistory reads it."""
    out = {}
    with open(path) as f:
        for row in csv.DictReader(f):
            s = row["snapped_at"].replace(" UTC", "")
            t = dt.datetime.fromisoformat(s)
            day = t.date()
            out[day.isoformat()] = float(row["price"])
    return out


def event_effects(day_events, ss58):
    delta, swaps, transfers = {}, [], []
    for e in day_events:
        a, n = e["attrs"], e["event"]
        base = {"block": e["block"], "extrinsic_idx": e["extrinsic_idx"]}
        if n in ("StakeAdded", "StakeRemoved") and isinstance(a, (list, tuple)) and len(a) >= 5:
            # (coldkey, hotkey, tao_rao, alpha_rao, netuid, fee_rao, ...)
            sign = 1 if n == "StakeAdded" else -1
            key = (a[1], int(a[4]))
            delta[key] = delta.get(key, 0) + sign * int(a[3])
            swaps.append({**base, "event": n, "hotkey": a[1], "netuid": int(a[4]),
                          "tao": int(a[2]) / RAO, "alpha": int(a[3]) / RAO,
                          "fee_tao": (int(a[5]) / RAO) if len(a) > 5 else ""})
        elif n == "Transfer" and isinstance(a, dict):
            direction = "in" if a.get("to") == ss58 else ("out" if a.get("from") == ss58 else "")
            transfers.append({**base, "direction": direction, "amount_tao": int(a.get("amount", 0)) / RAO,
                              "from": a.get("from", ""), "to": a.get("to", "")})
    stake_x = {(x["block"], x["extrinsic_idx"]) for x in swaps}
    transfers = [t for t in transfers if (t["block"], t["extrinsic_idx"]) not in stake_x]
    return delta, swaps, transfers


def agg_by_subnet(m):
    out = {}
    for (_, nu), v in m.items():
        out[("*", nu)] = out.get(("*", nu), 0) + v
    return out


def write_csv(fn, rows, fields):
    with open(fn, "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=fields)
        w.writeheader()
        w.writerows(rows)


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--label", required=True)
    p.add_argument("--coldkey", help="SS58 coldkey, used to label transfer direction")
    p.add_argument("--wallets", default="wallets.json")
    p.add_argument("--year", type=int, default=2026)
    p.add_argument("--tao-usd-csv", default="internal/pricehistory/tao-usd-max.csv")
    p.add_argument("--out", default="out/archive")
    a = p.parse_args()

    from scalecodec.utils.ss58 import ss58_encode
    from coldkeys import resolve

    ss58 = resolve(a.label, a.wallets, a.coldkey)
    snaps = {}
    for f in glob.glob(cache_path(f"snap-{a.label}.json")):
        snaps.update(json.load(open(f)))
    days = sorted(d for d in snaps if str(a.year - 1) <= d <= f"{a.year}-12-31")
    ev_fn = cache_path(f"events-{a.label}.json")
    evs = json.load(open(ev_fn)) if os.path.exists(ev_fn) else {}
    usd = load_tao_usd(a.tao_usd_csv)

    rows, swaps, transfers = [], [], []
    for prev, day in zip(days, days[1:]):
        if not day.startswith(str(a.year)):
            continue
        A, B = snaps[prev], snaps[day]
        sa = {(ss58_encode(hk, 42), nu): st for hk, nu, st in A["stake"]}
        sb = {(ss58_encode(hk, 42), nu): st for hk, nu, st in B["stake"]}
        d, sw, tr = event_effects(evs.get(day, []), ss58)
        swaps += [{"date": day, **x} for x in sw]
        transfers += [{"date": day, **x} for x in tr]
        if not evs.get(day):
            sa, sb = agg_by_subnet(sa), agg_by_subnet(sb)
        px_usd = usd.get(day)
        for k in set(sa) | set(sb):
            inc = sb.get(k, 0) - sa.get(k, 0) - d.get(k, 0)
            if inc == 0:
                continue
            price = (B["price"] if k in sb else A["price"]).get(str(k[1]), 0)
            inc_tao = inc / RAO * price
            rows.append({"date": day, "hotkey": k[0], "netuid": k[1], "income_alpha": inc / RAO,
                         "alpha_price_tao": price, "income_tao": inc_tao,
                         "tao_usd": px_usd if px_usd is not None else "",
                         "income_usd": inc_tao * px_usd if px_usd is not None else ""})

    os.makedirs(a.out, exist_ok=True)
    pre = os.path.join(a.out, a.label)
    write_csv(f"{pre}-daily-income-{a.year}.csv", rows,
              ["date", "hotkey", "netuid", "income_alpha", "alpha_price_tao", "income_tao", "tao_usd", "income_usd"])
    write_csv(f"{pre}-swaps-{a.year}.csv", swaps,
              ["date", "block", "extrinsic_idx", "event", "hotkey", "netuid", "tao", "alpha", "fee_tao"])
    write_csv(f"{pre}-transfers-{a.year}.csv", transfers,
              ["date", "block", "extrinsic_idx", "direction", "amount_tao", "from", "to"])
    total = sum(r["income_usd"] for r in rows if isinstance(r["income_usd"], float))
    print(f"{a.label}: {len(days)} snapshots, income rows {len(rows)}, income USD {total:.2f}, "
          f"swap legs {len(swaps)}, transfers {len(transfers)} (output in {a.out}/)")


if __name__ == "__main__":
    main()
