# Archive-node fetcher (free alternative to the Taostats tax report)

Small Python scripts that rebuild daily staking income, stake/unstake swap legs,
and transfers for a coldkey from a **public Subtensor archive node**, with no
Taostats key. This is a cross-check for the CPA, not a filing-ready report and
not tax advice.

## Where the data comes from

| Data | Source | Method |
|---|---|---|
| Stake per (hotkey, netuid) at a past block | archive node | `state_call StakeInfoRuntimeApi_get_stake_info_for_coldkey` |
| Free balance, nonce | archive node | `state_getStorage System.Account` |
| Subnet alpha price in TAO | archive node | `SubtensorModule.SubnetTAO / SubnetAlphaIn` |
| Last block of each UTC day | archive node | `Timestamp.Now` binary search |
| The coldkey's own extrinsics and incoming TAO | archive node | bisect on nonce / free-balance changes, then decode block events |
| TAO/USD per UTC day | repo | `internal/pricehistory/tao-usd-max.csv` |

The runtime API is used instead of raw stake storage because the storage layout
changed during 2026 (`Alpha` → `AlphaV2`).

## Archive-node rate limit

`wss://archive.chain.opentensor.ai:443` (the default; override with `ARCHIVE_URL`)
keeps full history. The regular `entrypoint-finney` endpoint prunes old state, so
it cannot serve historical reads.

The archive node limits historical work and answers with
`Historical work rate limit exceeded` (code `-32004`, budget
`historical_references`). Simple storage reads are fast (well under a second),
but stake-info calls on older blocks take a few seconds each, and after a few
hundred of them the budget runs out. After that, throughput can drop to roughly
one sampled day per minute. Running calls in parallel makes it worse (request
timeouts).

So: run one wallet at a time, sequentially. `snapshot.py` is resumable (it skips
days already saved) and `archive_node.rpc` retries rate-limit errors with
exponential backoff (up to 5 minutes). Expect an overnight run for a full year
of daily samples for one wallet.

## Taostats API: free vs Power

- Every `https://api.taostats.io/v1/...` endpoint needs an API key
  (`Authorization: <key>` header, no `Bearer`). The old `/api/...` endpoints are retired.
- **Free plan:** sign in at <https://taostats.io/pro/> (Google, GitHub, or email), then
  **Create API key**. No payment. 1 key, 5 credits/minute, 10,000 credits/month.
  Useful endpoints for this job: `/v1/alpha/history` (daily stake positions),
  `/v1/subnets/stake-events`, `/v1/subnets/trades`, `/v1/transfers?address=`,
  `/v1/price/history`, `/v1/subnets/pools/history`. The free plan's tax data covers
  only the last 6 months.
- **Power plan ($9/month):** 24 months of tax data and more API credits
  (20/minute, 20,000/month), so it can serve `/v1/tax/report` for a whole tax year.
  Pull it after the year ends so December 31 is included.

## Usage

```
python3 -m venv .venv && . .venv/bin/activate
pip install -r tools/archive/requirements.txt
cp wallets.example.json wallets.json     # gitignored; put your coldkeys here

# 1. daily snapshots (use the day before the tax year as the opening balance)
python tools/archive/snapshot.py --label coldkey-a --start 2025-12-31 --end 2026-12-31
# 2. the coldkey's own extrinsics and their events
python tools/archive/events.py   --label coldkey-a
# 3. daily income, swap legs, transfers
python tools/archive/income.py   --label coldkey-a --year 2026

python -m unittest discover -s tools/archive -p 'test_*.py'
```

Coldkeys come from the gitignored `wallets.json` (same format as the Go CLI) or
from `--coldkey <SS58>`. Nothing is hard-coded.

Intermediate files go to `.cache/archive/`, CSVs to `out/archive/`. Both are
gitignored. They contain addresses and balances, so never commit them.

## Method

For each UTC day, daily income per (hotkey, netuid) is

```
stake(end of day) - stake(end of previous day) - own StakeAdded + own StakeRemoved
```

valued at the subnet alpha price (in TAO) on the day's last block × that day's
TAO/USD. On days with no own extrinsics, positions are summed per subnet so that
a hotkey change is not mistaken for income plus a loss. `Balances.Transfer`
events that belong to the same extrinsic as a stake event are TAO moving into or
out of a subnet pool and are dropped from the transfers list.

## Known gaps vs the Taostats tax report

- `events.py` bisects on the coldkey's nonce **and** free balance, so its own
  extrinsics and incoming TAO transfers are found. Alpha stake moved in from
  another coldkey (for example miner payouts sent as stake transfers) changes
  neither, so it is not found by `events.py`. `income.py` counts it as income
  because it is stake not explained by own events. Cross-check it with the
  Taostats `/v1/subnets/stake-events` rows where `is_transfer` is true if you have a key.
- Snapshots skip the costly stake-info call while the coldkey has never staked
  (cheap `StakingHotkeys` storage check), so empty periods are fast.
- Unclaimed root rewards (root validator baskets) are not counted.
- Transaction fees and swap fees are captured in the events cache but not yet
  written as separate fee rows.
- Registration burns, liquidity events, and dust are not classified.
- TAO/USD comes from CoinGecko (the repo table), not CoinMarketCap's daily close
  as Taostats uses.
- Cost basis for positions opened before the start date is not reconstructed.
- Output is not yet converted to the Taostats `tax-report-*.csv` layout.
