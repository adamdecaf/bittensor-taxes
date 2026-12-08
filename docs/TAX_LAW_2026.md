# Bittensor and US / Iowa tax law, tax year 2026: summary

**Not tax advice.** This is a public summary written to explain the defaults in `bittensor-taxes`. It may contain errors or be out of date. Items marked *unverified* were not confirmed against a primary source. Confirm everything with a CPA.

Status as of 2026-12-08.

## Federal: core rules

- **Property, not currency.** Digital assets are property (Notice 2014-21, as modified by Notice 2023-34). Exchanging one digital asset for another is a disposition. §1031 like-kind treatment applies only to real property after the TCJA, so TAO↔alpha does not qualify.
- **Staking rewards.** Under Rev. Rul. 2023-14 (2023-33 I.R.B. 484), a cash-method taxpayer includes the fair market value of staking rewards in gross income when they gain dominion and control. Basis equals the amount included, and the holding period starts then.
  - *Paschall v. Commissioner*, T.C. Memo. 2026-46 (filed 2026-06-04), held custodial staking rewards includible on receipt. It is a nonprecedential memorandum opinion with pro se, stipulated facts, and it relied on §61 and *Glenshaw Glass*, not on Rev. Rul. 2023-14. Treat it as support only.
  - *Jarrett* (second suit filed 2024-10-10, M.D. Tenn.) and *Rogovy v. Commissioner* argue that rewards are not income until sold. Both are *unverified status / pending*. The tool's `--defer-until-sale` flag only illustrates that position. It is **not** the IRS position.
- **Mining and validating.** FMV at receipt is gross income (Notice 2014-21, Q-8). If the activity is a trade or business, net earnings are subject to self-employment tax (Q-9).
  - Taostats reports one combined `daily_income` per coldkey and token, summing staking, owner, validating, and mining income. Sources cannot be separated.
  - The tool therefore treats a coldkey as either investment (Schedule 1) or business (Schedule C) as a whole. `--business` is opt-in per wallet.
- **Basis and lots.** From 2025-01-01, basis is tracked per wallet or account (Treas. Reg. §1.1012-1(j)). FIFO applies unless specific identification is documented by the time of sale.
  - Transfers between your own wallets are not taxable, and basis and holding period carry over.
  - The Rev. Proc. 2024-28 transition safe harbor matters only for holdings from before 2025.
- **Transaction fees** (T.D. 10000; §1.1001-7, §1.1012-1(h)). Paying a fee in a digital asset is itself a disposition of the units used. In a digital-for-digital exchange, the fee is split 50/50: half reduces the amount realized on the asset given up, and half increases basis in the asset received. *(Paragraph citations from memory; CPA to confirm.)*
- **Holding period.** Long-term means held more than one year. The holding period starts the day after acquisition. For a February 29 acquisition, the tool conservatively treats March 1 as the anniversary.
- **Capital losses.** Net losses offset up to $3,000 of ordinary income ($1,500 MFS). The rest carries forward.
- **Wash sales.** §1091 currently covers stock and securities, not property such as TAO.
  - **H.R. 10357** (Digital Asset Tax Certainty Act) was ordered reported by Ways & Means 38–5 on 2026-09-16. As reported, it would apply wash-sale rules to digital-asset dispositions after 2026-09-14, excluding qualified USD stablecoins.
  - It is **not enacted**. Harvesting losses now carries retroactivity risk if it passes.
- **1099-DA.** Brokers report gross proceeds for 2025 sales, and basis for covered assets acquired from 2026. On-chain staking and mining usually produce no 1099.
- **NIIT (§1411), 3.8%.** Applies above MAGI of $200k single/HOH, $250k MFJ, and $125k MFS. These thresholds are not indexed.
  - Gains on dispositions are NII.
  - Whether staking rewards are NII is **unsettled**, since they are not clearly listed in §1411(c)(1)(A)(i). The tool includes them by default; `--niit-staking=false` excludes them.
  - Schedule C trade-or-business income is not NII.

## Federal: 2026 amounts (Rev. Proc. 2025-32)

| | Single | MFJ | MFS | HOH |
|---|---|---|---|---|
| Standard deduction | 16,100 | 32,200 | 16,100 | 24,150 |
| 10% up to | 12,400 | 24,800 | 12,400 | 17,700 |
| 12% up to | 50,400 | 100,800 | 50,400 | 67,450 |
| 22% up to | 105,700 | 211,400 | 105,700 | 105,700 |
| 24% up to | 201,775 | 403,550 | 201,775 | 201,750 |
| 32% up to | 256,225 | 512,450 | 256,225 | 256,200 |
| 35% up to | 640,600 | 768,700 | 384,350 | 640,600 |
| LTCG 0% up to | 49,450 | 98,900 | 49,450 | 66,200 |
| LTCG 15% up to | 545,500 | 613,700 | 306,850 | 579,600 |
| §199A QBI threshold | 201,750 | 403,500 | 201,775 | 201,750 |

Single, MFJ, MFS, and HOH brackets, standard deductions, and LTCG 0%/15% breakpoints were checked against quoted tables from Rev. Proc. 2025-32 (IRS newsroom 2026 inflation release; KPMG TaxNewsFlash Oct 2025; behindthetaxdata.com transcription of the procedure, including HOH 10/12/22/24/32/35 tops of $17,700 / $67,450 / $105,700 / $201,750 / $256,200 / $640,600, HOH standard deduction $24,150, and HOH LTCG 0%/15% tops of $66,200 / $579,600). MFS LTCG 15% top is $306,850.

The QBI phase-in range is $75k ($150k MFJ) after OBBBA. The tool flags QBI as possible and does not compute the deduction.

**Self-employment tax.**
- Rate is 15.3% on 92.35% of net profit. The 12.4% Social Security part applies only up to the **$184,500** 2026 wage base, reduced by W-2 Social Security wages.
- Additional Medicare tax of 0.9% applies above $200k ($250k MFJ, $125k MFS), reduced by wages.
- Half of SE tax is deductible.

**OBBBA (signed 2025-07-04)** made the TCJA rates permanent. It enacted no staking deferral and no de minimis crypto exemption.

## Iowa

- Flat **3.8%** individual rate from tax year 2025 (SF 2442). The 4.3% alternate tax for some taxpayers is not modeled.
- Iowa is understood to start from federal taxable income from tax year 2023 (HF 2317). *Unverified; confirm with IDR.* Capital gains are taxed at the same flat rate.
- **School district surtax** is a percent of Iowa tax, based on the district where you live on December 31. **EMS surtax** applies only in some counties. Both default to 0 in the tool, which prints a 0–20% sensitivity table.
- Estimated-tax threshold and due dates: *unverified*. Check IDR.

## Bittensor events and the tool's defaults

| Event (Taostats row) | Default treatment |
|---|---|
| Daily income (`daily_income_usd`) | Ordinary income that UTC day; new lot at that USD value |
| `token_swap` TAO→SNn (stake) | Disposition of TAO at the FMV of the alpha received; new alpha lot |
| `token_swap` SNn→TAO (unstake), SNa→SNb | Disposition of alpha; new lot at FMV |
| Root (TAO↔SN0) stake/unstake | Not a disposition |
| `transfer_out` → `transfer_in` on another tracked wallet | Not taxable; basis and holding period move |
| Unmatched `transfer_out` | Not treated as a sale. Lots are exported for matching against a later 1099-DA |
| Unmatched `transfer_in` | Data gap; basis zero (or FMV, or an override) |
| `fee`, `tip` | Disposition. When tied to a swap, split 50/50 onto that swap |
| `burned_register`, `subnet_registration_cost` | Disposition at FMV. Schedule C expense for business wallets; otherwise flagged for CPA |
| `liquidity_fees_claimed` | Ordinary income |
| `liquidity_added` / `liquidity_removed` | Moved into or out of an LP holding; flagged as possibly a disposition |
| `coldkey_swap` | Same taxpayer; not taxable |
| `dust_lost` | Disposition with $0 proceeds |
| Unknown type | Hard error |

**TAO↔alpha swaps.**
- dTAO staking into a subnet goes through an AMM, which converts TAO into alpha. The tool treats this as a taxable exchange by default.
- `--dtao-stake-as-exchange=false` instead treats it like a deposit, carrying basis over. That position is aggressive; disclose it to your CPA if used.

## Sources

- IRS Notice 2014-21; Notice 2023-34; Rev. Rul. 2023-14; Rev. Proc. 2024-28; Rev. Proc. 2025-32; T.D. 10000.
- *Paschall v. Commissioner*, T.C. Memo. 2026-46, with commentary from EY, Jones Day, and Bloomberg Tax.
- H.R. 10357 committee summaries (Forvis Mazars, PwC).
- SSA 2026 wage base.
- Iowa SF 2442 (LSA fiscal note).
- Taostats tax report API docs.
