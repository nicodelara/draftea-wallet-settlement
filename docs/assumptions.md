# Assumptions
<!-- Limit: 1 page -->

Where the brief is silent; all Proposed until Draftea answers.

| ID | Assumption | Question for Draftea |
|----|------------|----------------------|
| A-01 | Single bets only; the bet model does not block parlays | Parlays soon? |
| A-02 | Corrections any time, re-settled by compensating entries; clawback may leave a negative balance, recovered from future credits | Correction window? Negative balance allowed? Provider versions? Bad debt owner? |
| A-03 | Accept equal or better odds; the odds service pushes prices | Tolerance when odds move? Feed SLA? |
| A-04 | One balance per user and currency, MXN only today; no bonuses | Bonus balance? Several currencies per user? |
| A-05 | Withdrawal reserves funds, then completes or is released on provider callback | Withdrawal states, failure callbacks? |
| A-06 | Deposits carry a stable unique provider ID; chargebacks are reversals | Stable ID? Reversible deposits? |
| A-07 | Provider or operator voids; no dead heat or partial voids | Who voids? Dead heat? |
| A-08 | Displayed balance may lag about 1 s; placement reads are strongly consistent | How stale may the display be? |
| A-09 | Regulatory reporting reads events asynchronously; currency in the balance key | Regulator needs? Data residency? |
| A-10 | Daily volume unknown; size for peak and burst | Daily volume? How is 99.95% measured? |
| A-11 | Consumers need order per (user, currency) and per market | Global order? Replay depth? |
| A-12 | Bets per user per market unknown; same-user credits can coalesce (N-01) | Typical bets per user per market? |
| A-13 | Payouts rounded down to the centavo | Rounding rule? Who keeps the remainder? |
| A-14 | 5-year retention: hot ledger plus immutable archive | Accepted archive formats? |
| A-15 | Big matches are scheduled; warm throughput is a permanent floor; Fargate pre-scales for them | Event calendar? Unscheduled spikes? |
| A-16 | No in-play bet delay; suspension and odds freshness prevent past-posting | Bet delay today? |
| A-17 | Odds freshness threshold per market type, set by Draftea | Max odds age, live and pre-match? |
| A-18 | Exact house balance daily; intraday approximate | Real-time house exposure? |
| A-19 | Odds below 1.0000 are rejected | Minimum odds accepted? |

## Conflicts in the brief (quotes: `ai/decision-log.md`)

- **C-01** Fast settlement vs corrections: resolved by D-06 (ADR-006); A-02.
- **C-02** Fresh odds vs latency and availability: resolved by D-04 (ADR-004).
- **C-03** Immutable records vs corrections: resolved by D-01 (ADR-001).
- **C-04** Burst and settlement on the same wallets: resolved by D-05 (ADR-005).
- **C-05** Balance reads vs consistency and cost: resolved by A-08 and `docs/data-and-events.md`.
- **C-06** 99.95% vs a team of 6 and cost: resolved by O-1 to O-3 (`docs/operations.md`).
- **C-07** Withdrawals vs corrections: resolved by D-06 (negative balance as debt); A-02, A-05.
