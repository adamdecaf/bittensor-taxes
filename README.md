# bittensor-taxes

Compute US federal and Iowa tax figures for Bittensor (TAO and dTAO subnet alpha) activity. Inputs are [Taostats tax reports](https://taostats.io/docs/understanding-taostats/taostats-pro/bittensor-tax-reporting).

**Not tax advice.** See the [disclaimer](#disclaimer) and [docs/TAX_LAW_2026.md](docs/TAX_LAW_2026.md).

## What it does

- Fetches every transaction and daily-income row for each of your coldkeys from `GET https://api.taostats.io/v1/tax/report`, in chunks of up to 12 months.
- Builds FIFO tax lots per wallet and token (TAO, SNn alpha).
  - Daily emissions are ordinary income on receipt, valued at the Taostats USD amount.
  - TAO↔alpha swaps are taxable exchanges by default.
  - Transfers between your own wallets carry basis and holding period.
  - Fees are dispositions, and swap fees are split 50/50 between the two sides.
- Prints:
  - ordinary income (Schedule 1, or Schedule C for `--business` wallets)
  - net short-term and long-term gains
  - simplified 2026 federal tax: brackets, LTCG stacking, NIIT, SE tax, $3k loss limit
  - Iowa 3.8% with a school-surtax sensitivity table
  - tax-loss harvest candidates
  - a list of data gaps
- Optionally writes CSVs: income by day, Form 8949-shaped disposals, open lots, harvest candidates, transfers out of tracked wallets, and gaps.

## Setup

```
cp wallets.example.json wallets.json   # gitignored; put your real coldkeys here
export TAOSTATS_API_KEY=...            # Taostats Pro key; never written to disk
```

`wallets.json`:

```json
{"wallets": [
  {"label": "coldkey-a", "coldkey": "<your SS58 coldkey>"},
  {"label": "miner-b",   "coldkey": "<your SS58 coldkey>", "business": true}
]}
```

Labels are the only wallet identifiers that appear in output, logs, and errors.

## Usage

```
go run ./cmd/bittensor-taxes --wallets wallets.json --year 2026 \
  --filing-status single --other-income 85000 --w2-ss-wages 85000 \
  --business miner-b --school-surtax 0 --out out/
```

| Flag | Default | Meaning |
|---|---|---|
| `--wallets` | `wallets.json` | label → coldkey map (gitignored) |
| `--year` | `2026` | tax year (tables are 2026) |
| `--filing-status` | `single` | `single`, `mfj`, `mfs`, or `hoh` |
| `--other-income` | — | non-Bittensor income in AGI. If omitted, prints Bittensor-only figures at each marginal rate |
| `--w2-ss-wages` | `0` | W-2 Social Security wages (SE wage-base cap, 0.9% Medicare threshold) |
| `--business` | empty | labels treated as a trade or business: Schedule C, SE tax, burns deductible, QBI flagged |
| `--school-surtax`, `--ems-surtax` | `0` | Iowa surtax percent |
| `--niit-staking` | `true` | count investment staking income as NII (unsettled; conservative) |
| `--dtao-stake-as-exchange` | `true` | TAO↔alpha swap is a taxable exchange. `false` carries basis over (aggressive) |
| `--defer-until-sale` | `false` | **illustration only**: no income until sale (not the IRS position) |
| `--external-basis` | `zero` | basis for coins arriving from untracked addresses (`zero` or `fmv`) |
| `--basis-overrides` | — | CSV `label,token,date,quantity,basis_usd,acquired_date` for those arrivals |
| `--since` | `2025-01-01` | history start, so earlier lots carry basis into `--year` |
| `--tokens` | — | extra tokens to fetch, e.g. `SN8,SN64` |
| `--apikey` | env `TAOSTATS_API_KEY` | Taostats key |
| `--cache-dir` | `.cache/taostats` | raw API responses (gitignored; contains addresses) |
| `--snapshots` | `.cache/snapshots` | saved account JSON `<label>.json` (estimate mode and token discovery) |
| `--csv-dir` | — | offline: read Taostats CSV exports named `tax-report-<label>-<TOKEN>-<start>-<end>.csv` |
| `--out` | — | directory for CSV output |

Offline example using the synthetic files in `examples/`:

```
go run ./cmd/bittensor-taxes --csv-dir examples --year 2025
```

### Token discovery

The tool first tries `GET /v1/tax/active-tokens?coldkey=`. If that fails, it builds the token list from three places:
- subnets in a saved snapshot
- `--tokens`
- every `SNn` named in a `token_swap` row, repeated until no new tokens turn up

Taostats returns 404 for a token with no rows, and that is treated as empty.

### Without an API key (ESTIMATE)

Without a key, the tool reads saved account snapshots from `--snapshots/<label>.json`. These are the account JSON Taostats shows for an address. From each one it:
- derives a daily growth rate from the current balance and the balance 24 hours earlier
- back-solves the year's staking income

The output is labeled **ESTIMATE** and is a lower bound. It is wrong if stake was added, removed, or moved. Realized gains and basis are reported as **unknown**, never as zero, and Form 8949-shaped CSVs are refused.

### Free alternative: public archive node

If you don't want a paid Taostats plan, [`tools/archive/`](tools/archive/README.md)
has Python scripts that rebuild daily staking income, stake/unstake swap legs,
and transfers from the public archive node `wss://archive.chain.opentensor.ai:443`
(no key). The archive node rate-limits historical reads, so run one wallet at a
time; runs are resumable.

Taostats also has a **free** API key (sign in at <https://taostats.io/pro/>, then
Create API key; 5 credits/minute, 10,000 credits/month), but free-plan tax data
only covers the last 6 months. The **Power** plan ($9/month) covers 24 months of
tax reports. See the tools README for details and the known gaps.

### Exit codes

`0` ok, `1` error, `2` bad flags, `3` unknown Taostats transaction type (a hard data gap; the results are unreliable).

## Privacy

- Never commit `wallets.json`, `.cache/`, `out/`, Taostats CSVs with real addresses, or API keys. `.gitignore` covers these.
- Before committing, this must print nothing:
  ```
  git diff --cached | grep -E '\b5[1-9A-HJ-NP-Za-km-z]{47}\b'
  ```
- Tests and examples use synthetic labels such as `coldkey-a`. Fake keys are built at runtime.

## Development

```
gofmt -l . && go vet ./... && go test ./...
```

Standard library only. Daily TAO/USD prices live in `internal/pricehistory/tao-usd-max.csv` (CoinGecko historical_data through 2026-01-10, CoinGecko market_chart through 2026-12-08).

## DISCLAIMER

This project, including all code, calculations, documentation, and outputs, is provided for informational and educational purposes only. Outputs include estimated income, capital gains and losses, and tax amounts from Bittensor activity.

**It is not tax advice, legal advice, financial advice, investment advice, or professional guidance of any kind.**

Cryptocurrency taxation is complex, changes often, and depends on your own facts. Relevant facts include:
- holding periods and cost-basis method
- how emissions are classified
- whether you are in a trade or business
- state and local rules

The IRS, other tax authorities, and courts have not issued definitive guidance on many parts of Bittensor and dTAO mechanics. Examples:
- whether a TAO↔alpha stake is a taxable exchange
- whether staking income is net investment income

The tool makes conservative default choices, and they may not fit your situation.

Numbers this tool produces are approximations. They rest on simplified assumptions and on third-party data (Taostats and price feeds), which may be wrong or incomplete. It does not model:
- itemized deductions or credits
- AMT
- the QBI deduction
- state alternate taxes
- many other provisions

**Do not rely on this project or its output for tax reporting, filing decisions, audit defense, or financial planning.** Before acting, consult a qualified tax professional, CPA, or attorney who knows cryptocurrency taxation in your jurisdiction.

The authors, contributors, and maintainers disclaim all liability for any loss, damage, penalty, or other consequence arising from use or misuse of this software. Use at your own risk.
