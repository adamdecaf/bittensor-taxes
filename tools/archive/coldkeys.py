"""Resolve a coldkey from a gitignored wallets file or a CLI argument.

Never hard-code real addresses. wallets.json is gitignored at the repo root;
only wallets.example.json (with placeholder strings) is committed.
"""
from __future__ import annotations

import json


def resolve(label: str, wallets_path: str = "wallets.json", coldkey: str | None = None) -> str:
    if coldkey:
        return coldkey.strip()
    with open(wallets_path) as f:
        data = json.load(f)
    for w in data.get("wallets", []):
        if w.get("label") == label:
            ck = w.get("coldkey", "")
            if not ck or ck.startswith("REPLACE_"):
                raise SystemExit(f"wallet {label!r} has no coldkey in {wallets_path}")
            return ck
    raise SystemExit(f"label {label!r} not found in {wallets_path}")
