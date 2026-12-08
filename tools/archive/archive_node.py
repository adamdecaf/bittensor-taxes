"""Low-level reads from a public Subtensor archive node (no API key).

Uses raw JSON-RPC so we can read historical state at any block hash:
  * coldkey stake per (hotkey, netuid) via StakeInfoRuntimeApi_get_stake_info_for_coldkey
  * free balance and nonce via System.Account
  * subnet alpha price in TAO via SubtensorTAO / SubnetAlphaIn
  * the last block of each UTC day (Taostats' daily-income convention)

The runtime API is used instead of raw storage because the stake storage
layout changed during 2026 (Alpha -> AlphaV2); the runtime API hides that.

Not tax advice.
"""
from __future__ import annotations

import datetime as dt
import hashlib
import json
import os
import threading
import time

ARCHIVE_URL = os.environ.get("ARCHIVE_URL", "wss://archive.chain.opentensor.ai:443")
CACHE_DIR = os.environ.get("BTX_CACHE", ".cache/archive")

_tl = threading.local()


def cache_path(name: str) -> str:
    os.makedirs(CACHE_DIR, exist_ok=True)
    return os.path.join(CACHE_DIR, name)


def rpc(method: str, params: list):
    """JSON-RPC with retries and exponential backoff for rate limits/timeouts."""
    from substrateinterface import SubstrateInterface

    delay = 5.0
    last = None
    for _ in range(10):
        try:
            if not hasattr(_tl, "s"):
                _tl.s = SubstrateInterface(url=ARCHIVE_URL)
            return _tl.s.rpc_request(method, params)["result"]
        except Exception as e:  # rate limit (-32004), timeouts, dropped sockets
            last = e
            if hasattr(_tl, "s"):
                del _tl.s
            time.sleep(delay)
            delay = min(delay * 2, 300)
    raise RuntimeError(f"archive node failed after retries: {last!r}")


def _pfx(pallet: str, item: str) -> str:
    from substrateinterface.utils.hasher import xxh128

    return xxh128(pallet.encode()).hex() + xxh128(item.encode()).hex()


def _b2_128_concat(b: bytes) -> str:
    return hashlib.blake2b(b, digest_size=16).hexdigest() + b.hex()


def block_hash(n: int) -> str:
    return rpc("chain_getBlockHash", [n])


def _storage(key: str, h: str):
    v = rpc("state_getStorage", ["0x" + key, h])
    return bytes.fromhex(v[2:]) if v else None


def timestamp_ms(h: str) -> int:
    return int.from_bytes(_storage(_pfx("Timestamp", "Now"), h), "little")


def head_number() -> int:
    return int(rpc("chain_getHeader", [])["number"], 16)


def read_compact(b: bytes, i: int):
    m = b[i] & 3
    if m == 0:
        return b[i] >> 2, i + 1
    if m == 1:
        return int.from_bytes(b[i:i + 2], "little") >> 2, i + 2
    if m == 2:
        return int.from_bytes(b[i:i + 4], "little") >> 2, i + 4
    n = (b[i] >> 2) + 4
    return int.from_bytes(b[i + 1:i + 1 + n], "little"), i + 1 + n


def decode_stake_info(data: bytes):
    """Decode Vec<StakeInfo> -> [(hotkey_hex, netuid, stake_rao)]."""
    cnt, i = read_compact(data, 0)
    out = []
    for _ in range(cnt):
        hk = data[i:i + 32].hex()
        i += 64  # coldkey + hotkey
        netuid, i = read_compact(data, i)
        stake, i = read_compact(data, i)
        for _f in range(4):  # locked, emission, tao_emission, drain
            _, i = read_compact(data, i)
        i += 1  # is_registered
        out.append((hk, netuid, stake))
    if i != len(data):
        raise ValueError(f"stake info decode mismatch: consumed {i} of {len(data)} bytes")
    return out


def stake_info(pk_hex: str, h: str):
    r = rpc("state_call", ["StakeInfoRuntimeApi_get_stake_info_for_coldkey", "0x" + pk_hex, h])
    return decode_stake_info(bytes.fromhex(r[2:]))


def account(pk_hex: str, h: str):
    """(nonce, free_rao) from System.Account."""
    b = _storage(_pfx("System", "Account") + _b2_128_concat(bytes.fromhex(pk_hex)), h)
    if not b:
        return 0, 0
    return int.from_bytes(b[0:4], "little"), int.from_bytes(b[16:32], "little")


def has_staking_hotkeys(pk_hex: str, h: str) -> bool:
    """Cheap storage read: False means the coldkey has never staked as of block h,
    so the (much costlier) stake-info runtime call can be skipped."""
    return _storage(_pfx("SubtensorModule", "StakingHotkeys") + _b2_128_concat(bytes.fromhex(pk_hex)), h) is not None


def alpha_price_tao(netuid: int, h: str) -> float:
    if netuid == 0:
        return 1.0
    k = int(netuid).to_bytes(2, "little").hex()
    t = _storage(_pfx("SubtensorModule", "SubnetTAO") + k, h)
    a = _storage(_pfx("SubtensorModule", "SubnetAlphaIn") + k, h)
    t = int.from_bytes(t, "little") if t else 0
    a = int.from_bytes(a, "little") if a else 0
    return t / a if a else 0.0


def day_end_blocks(start: dt.date, end: dt.date) -> dict:
    """{YYYY-MM-DD: block} = last block whose timestamp is before the next UTC midnight."""
    fn = cache_path("dayblocks.json")
    cache = json.load(open(fn)) if os.path.exists(fn) else {}
    head = head_number()
    head_ts = timestamp_ms(block_hash(head))
    d, guess = start, None
    while d <= end:
        key = d.isoformat()
        nxt = dt.datetime(d.year, d.month, d.day, tzinfo=dt.timezone.utc) + dt.timedelta(days=1)
        target = int(nxt.timestamp() * 1000)
        if target > head_ts:
            break  # day not finished
        if key not in cache:
            g = guess or head - (head_ts - target) // 12000
            for _ in range(8):
                diff = (target - timestamp_ms(block_hash(g))) // 12000
                if abs(diff) <= 2:
                    break
                g += diff
            while timestamp_ms(block_hash(g)) >= target:
                g -= 1
            while timestamp_ms(block_hash(g + 1)) < target:
                g += 1
            cache[key] = g
            json.dump(cache, open(fn, "w"))
        guess = cache[key] + 7200
        d += dt.timedelta(days=1)
    return cache
