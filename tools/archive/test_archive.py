import csv
import os
import tempfile
import unittest

from archive_node import decode_stake_info, read_compact
from income import event_effects, load_tao_usd

# Obviously fake 32-byte keys (not real SS58 addresses).
FAKE_HOTKEY = bytes([0x11]) * 32
FAKE_COLDKEY = bytes([0x22]) * 32


def compact(n):
    if n < 1 << 6:
        return bytes([n << 2])
    if n < 1 << 14:
        return ((n << 2) | 1).to_bytes(2, "little")
    if n < 1 << 30:
        return ((n << 2) | 2).to_bytes(4, "little")
    b = n.to_bytes((n.bit_length() + 7) // 8, "little")
    return bytes([((len(b) - 4) << 2) | 3]) + b


class TestDecode(unittest.TestCase):
    def test_compact_roundtrip(self):
        for n in (0, 1, 63, 64, 16383, 16384, 1 << 29, (1 << 30) + 5, 10**15):
            b = compact(n)
            v, i = read_compact(b, 0)
            self.assertEqual((v, i), (n, len(b)))

    def test_stake_info(self):
        rec = (compact(2) + FAKE_HOTKEY + FAKE_COLDKEY + compact(9) + compact(5_000_000_000)
               + compact(0) * 4 + b"\x01"
               + FAKE_HOTKEY + FAKE_COLDKEY + compact(0) + compact(7)
               + compact(0) * 4 + b"\x00")
        out = decode_stake_info(rec)
        self.assertEqual(out, [(FAKE_HOTKEY.hex(), 9, 5_000_000_000), (FAKE_HOTKEY.hex(), 0, 7)])

    def test_stake_info_mismatch(self):
        with self.assertRaises(ValueError):
            decode_stake_info(compact(0) + b"\x00")


class TestIncome(unittest.TestCase):
    def test_event_effects(self):
        evs = [
            {"block": 10, "extrinsic_idx": 1, "module": "SubtensorModule", "event": "StakeAdded",
             "attrs": ["cold", "hk1", 1_000_000_000, 40_000_000_000, 9, 1_000]},
            {"block": 12, "extrinsic_idx": 2, "module": "SubtensorModule", "event": "StakeRemoved",
             "attrs": ["cold", "hk1", 500_000_000, 20_000_000_000, 9, 500]},
            {"block": 10, "extrinsic_idx": 1, "module": "Balances", "event": "Transfer",
             "attrs": {"from": "me", "to": "pool", "amount": 1_000_000_000}},
            {"block": 20, "extrinsic_idx": 3, "module": "Balances", "event": "Transfer",
             "attrs": {"from": "other", "to": "me", "amount": 2_000_000_000}},
        ]
        delta, swaps, transfers = event_effects(evs, "me")
        self.assertEqual(delta, {("hk1", 9): 20_000_000_000})
        self.assertEqual(len(swaps), 2)
        self.assertEqual([(t["direction"], t["amount_tao"]) for t in transfers], [("in", 2.0)])

    def test_load_tao_usd(self):
        with tempfile.TemporaryDirectory() as d:
            fn = os.path.join(d, "p.csv")
            with open(fn, "w", newline="") as f:
                w = csv.writer(f)
                w.writerow(["snapped_at", "price", "market_cap", "total_volume"])
                w.writerow(["2026-03-01 00:00:00 UTC", "200.5", "0", "0"])
            self.assertEqual(load_tao_usd(fn), {"2026-03-01": 200.5})


if __name__ == "__main__":
    unittest.main()


class TestMentions(unittest.TestCase):
    """Regression: mentions() lowercased the attrs JSON but compared the mixed-case ss58."""

    # Well-known public development account (Substrate "Alice"), not a real wallet.
    ALICE = "5GrwvaEF5zXb26Fz9rcQpDWS57CtERHpNehXCPcNoHGKutQY"
    ALICE_PK = "d43593c715fdd31c61141abd04a99fd6822c8558854ccde39a5684e7a56da27d"

    def setUp(self):
        from events import mentions
        self.mentions = mentions

    def test_mixed_case_ss58_in_dict_attrs(self):
        self.assertTrue(any(c.isupper() for c in self.ALICE))
        attrs = {"from": "5SomeoneElse", "to": self.ALICE, "amount": 1}
        self.assertTrue(self.mentions(attrs, self.ALICE, self.ALICE_PK))

    def test_mixed_case_ss58_in_list_attrs(self):
        self.assertTrue(self.mentions([self.ALICE, "hotkey", 1, 2, 9], self.ALICE, self.ALICE_PK))

    def test_pk_hex_case_insensitive(self):
        attrs = {"who": "0x" + self.ALICE_PK.upper()}
        self.assertTrue(self.mentions(attrs, "5NoMatch", self.ALICE_PK))
        self.assertTrue(self.mentions(attrs, "5NoMatch", "0x" + self.ALICE_PK))

    def test_not_mentioned(self):
        self.assertFalse(self.mentions({"from": "5SomeoneElse"}, self.ALICE, self.ALICE_PK))
        self.assertFalse(self.mentions({"from": "5SomeoneElse"}, "", ""))
