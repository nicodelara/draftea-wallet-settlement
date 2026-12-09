# Decision Log

Working log for the Draftea "Wallet and Bet Settlement" design. Every item ends as a **decision**, an explicit **"not solving, because..."**, or an **assumption** with what we would have asked the authors. Nothing stays "uncertain".

- `D-xx` design decisions
- `C-xx` conflicts found in the brief
- `A-xx` assumptions (gaps in the brief)
- `N-xx` analysis notes (numbers we derived and reuse)

Status values: `Open`, `Proposed` (options or an assumption written, waiting for Nicolás), `Decided`, `Not solving`.

Entry template (decisions): Question · Options and implications · AI recommendation and confidence · Decision (Nicolás) · Rationale (Nicolás's words) · Weakest point · What an interviewer may ask.

---

## Decisions

| ID | Question | Status | Depends on |
|----|----------|--------|------------|
| D-01 | What is the source of truth for money? (double-entry append-only ledger vs balance row + journal vs event sourcing) | Open | - |
| D-02 | How are stake debit and bet creation made atomic under concurrency? (conditional write vs row lock vs per-user serialization); drives the database choice | Open | D-01 |
| D-03 | Idempotency model across placement, deposits, result ingestion and per-bet settlement | Open | D-01, D-02 |
| D-04 | Odds acceptance policy: where the price is validated and what happens when it moved | Open | A-03 |
| D-05 | Settlement and corrections: fan-out, checkpointing, result versioning, re-settlement via compensating entries, negative balance policy | Open | D-01, D-03, A-02 |

Next after D-01..D-05: events and outbox guarantees, database choice (derived from D-01 and D-02).

---

## Conflicts in the brief

| ID | Conflict | Quotes | Status |
|----|----------|--------|--------|
| C-01 | Fast settlement vs result corrections | "95% of a market's bets within 60 seconds of the result" vs "the provider occasionally corrects a result it already sent" and "Money is never lost, created, or paid twice" | Open (resolved by D-05, A-02) |
| C-02 | Fresh odds vs placement latency and availability | "An external odds service is the source of truth for prices, and prices change many times per second" vs "p99 under 400 ms" and "99.95%" | Open (resolved by D-04) |
| C-03 | Immutable records vs corrections | "Records are immutable" means corrections must be compensating entries, never updates | Open (shapes D-01) |
| C-04 | Goal burst and settlement hit the same wallets at the same time | "12,000 per second for about 60 seconds" after a goal; a goal also resolves live markets; see N-01 | Open |
| C-05 | Constant balance reads vs consistency and cost | "roughly 20 for every bet placed": 80k reads/s sustained, 240k reads/s in a burst | Open |
| C-06 | Availability target vs team size and cost | "99.95%" (about 21.6 min/month) vs "6 backend engineers build and run this" and "Infrastructure cost matters"; "during live events" is not defined | Open |
| C-07 | Withdrawals vs corrections | Withdrawing freshly settled winnings makes C-01 worse | Open (resolved by D-05, A-05) |

---

## Assumptions (gaps in the brief)

Ordered by impact on the design. Each assumption is **Proposed** until Nicolás confirms it.

| ID | Gap | Proposed assumption | What we would have asked | Status |
|----|-----|---------------------|--------------------------|--------|
| A-01 | Bet types | Single bets only; parlays out of scope, but the bet model must not block them (a bet references a list of selections) | Do you offer parlays/accumulators today or soon? | Proposed |
| A-02 | Correction policy | Corrections can arrive at any time; we re-settle with compensating ledger entries; a user balance may go negative after a clawback and is recovered from future credits | Is there a maximum correction window? May we claw back paid winnings? Is a negative balance allowed? Does the provider send a version or sequence number per result? | Proposed |
| A-03 | Odds acceptance | Reject when the price moved against the user beyond the quoted price; accept when equal or better. The odds service pushes prices (stream) | What is the business rule when odds move between quote and acceptance? Is there a tolerance? Is the odds service push or request/response, and what is its SLA? | Proposed |
| A-04 | Balance composition | One real-money balance per user, single currency per user; bonus funds out of scope but the ledger supports more account types | Is bonus money separate from real money, and in what order is it consumed? Can a user hold more than one currency? | Proposed |
| A-05 | Withdrawal flow | Withdrawal reserves funds immediately (pending), then completes or is released on provider callback | What are the withdrawal states? Do we get failure callbacks? Can winnings be withdrawn right after settlement? | Proposed |
| A-06 | Deposit reversals | Each confirmation carries a stable unique provider ID; chargebacks exist and are posted as reversal entries | Does the confirmation carry a unique stable ID? Can deposits be reversed later? | Proposed |
| A-07 | Void rules and limits | Voids come from the results provider or an operator action; no dead heat or partial voids; stake and payout limits are enforced by risk before or at placement | Who can void? Do dead heat or partial voids exist? Who enforces stake and max payout limits? | Proposed |
| A-08 | Displayed balance freshness | Displayed balance may lag by up to about 1 second; the balance used at placement is always strongly consistent | Is a slightly stale displayed balance acceptable? How stale? | Proposed |
| A-09 | Regulation and second currency | Regulatory reporting is consumed asynchronously from our events; the second country may require its own data residency, so currency and jurisdiction are part of the account key | What does the regulator need and how fast? Does the second currency mean a new country with data residency rules? | Proposed |
| A-10 | Traffic shape | Daily volume unknown; we size for peak and burst figures; several popular markets can resolve at the same time at full time | What is daily volume? How many popular markets resolve at once? How is 99.95% measured? | Proposed |
| A-11 | Consumer guarantees | Consumers need per-user and per-market ordering, not global ordering, and want replay of recent history | Does any consumer need global order? How far back do they need to replay? | Proposed |
| A-12 | Bets per user per market | Unknown; credits for the same user in the same market can be coalesced into one balance write | How many bets does a typical user hold on one market? | Proposed |

---

## Analysis notes

### N-01: Settlement write rate for one popular market

- Open bets: 500,000. SLO: 95% within 60 s, so 475,000 bets in 60 s ≈ **7.9k bet state writes/s**, regardless of outcome.
- User balance credits only for winners and voids:
  - 50% winners: ≈ 4.0k balance writes/s.
  - Favourite wins, 80% winners: ≈ 6.3k balance writes/s.
  - Whole market voided: 100% refunds, ≈ **7.9k balance writes/s** (worst case).
- Losers do not touch the available balance, but if stakes are held in a pending account they still produce a ledger posting (pending to house).
- Conclusion: size settlement for the full-void case, not the average. Winner ratio reduces wallet contention, not total write throughput. Per-user coalescing (A-12) can reduce balance writes further.
- This can overlap with the goal burst (12k placements/s), see C-04.
