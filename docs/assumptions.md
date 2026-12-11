# Assumptions
<!-- Limit: 1 page -->

Assumptions where the brief is silent. All are Proposed until Draftea answers the question.

| ID | Assumption | Question for Draftea |
|----|------------|----------------------|
| A-01 | Single bets only; the bet model does not block parlays | Parlays today or soon? |
| A-02 | Corrections arrive any time, re-settled with compensating entries; a clawback may leave a negative balance, recovered from future credits | Correction window? Clawback allowed? Negative balance? Provider version per result? Who absorbs bad debt? |
| A-03 | Accept equal or better odds; the odds service pushes prices | Rule and tolerance when odds move? Feed SLA? |
| A-04 | One balance per user and currency, MXN only today; bonuses out of scope | Bonus balance? Several currencies per user? |
| A-05 | Withdrawal reserves funds, then completes or is released on provider callback | Withdrawal states and failure callbacks? |
| A-06 | Deposits carry a stable unique provider ID; chargebacks are reversals | Stable ID? Reversible deposits? |
| A-07 | Provider or operator voids; no dead heat or partial voids; risk enforces limits | Who voids? Dead heat? |
| A-08 | Displayed balance may lag about 1 s; balance at placement is strongly consistent | How stale may the display be? |
| A-09 | Regulatory reporting reads events asynchronously; currency is in the balance key (decided 2026-12-10) | Regulator needs, how fast? Data residency? |
| A-10 | Daily volume unknown; size for peak and burst | Daily volume? How is 99.95% measured? |
| A-11 | Consumers need order per (user, currency) and per market, not global | Global order needed? Replay depth? |
| A-12 | Bets per user per market unknown; same-user credits can be coalesced (N-01) | Typical bets per user per market? |
| A-13 | Payouts rounded down to the centavo | Rounding rule; who keeps the remainder? |
| A-14 | 5-year retention: hot ledger plus immutable archive | Accepted archive formats? |
| A-15 | Big matches are scheduled; warm throughput is a permanent floor; Fargate pre-scales only for scheduled matches | Event calendar? Unscheduled spikes? |
| A-16 | No in-play bet delay; suspension plus odds freshness prevent past-posting | Bet delay today? |
| A-17 | Odds freshness threshold per market type, value set by Draftea | Max odds age, live and pre-match? |
| A-18 | Exact house balance daily; intraday approximate | Real-time house exposure needed? |
| A-19 | Odds below 1.0000 are rejected | Minimum odds accepted? |

## Conflicts in the brief

Quotes and reasoning in `ai/decision-log.md`.

- **C-01** Fast settlement vs result corrections: resolved by D-06 (ADR-006); rules in A-02.
- **C-02** Fresh odds vs placement latency and availability: open (resolved by D-04, ADR-004).
- **C-03** Immutable records vs corrections: open (shapes D-01, ADR-001).
- **C-04** Goal burst and settlement hit the same wallets: resolved by D-05 (ADR-005).
- **C-05** Constant balance reads vs consistency and cost: open.
- **C-06** 99.95% vs a team of 6 and cost: open.
- **C-07** Withdrawals vs corrections: resolved by D-06 (negative balance as debt); A-02, A-05.
