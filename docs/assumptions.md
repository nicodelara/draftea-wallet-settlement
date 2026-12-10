# Assumptions
<!-- Limit: 1 page -->

These are assumptions we made where the brief is silent; each lists what we would ask Draftea, and all are Proposed until Draftea confirms.

| ID | Assumption | Used in | Question for Draftea |
|----|------------|---------|----------------------|
| A-01 | Single bets only; parlays out of scope, but the bet model does not block them | ADR-006 | Offer parlays/accumulators today or soon? |
| A-02 | Corrections can arrive any time; re-settled with compensating entries; a clawback may leave a negative balance, recovered from future credits | ADR-006, operations.md | Max correction window? May we claw back paid winnings? Negative balance allowed? Provider version per result? Unrecovered debt: who absorbs it, when written off? Cancel a pending withdrawal to cover a correction? |
| A-03 | Accept equal or better odds, reject worse; odds service pushes prices | ADR-004 | Rule when odds move? Tolerance? Push or request/response, and its SLA? |
| A-04 | One real-money balance per user and currency (`balance#<currency>`), only MXN today; bonuses out of scope | ADR-001 | Bonus separate, consumed in what order? More than one currency per user? |
| A-05 | Withdrawal reserves funds (pending), then completes or is released on provider callback | ADR-006, data-and-events.md | Withdrawal states? Failure callbacks? Withdraw winnings right after settlement? |
| A-06 | Deposit confirmations carry a stable unique provider ID; chargebacks are reversal entries | ADR-003 | Stable unique confirmation ID? Deposits reversible later? |
| A-07 | Voids from results provider or operator; no dead heat or partial voids; risk enforces stake and payout limits | — | Who can void? Dead heat or partial voids? Who enforces limits? |
| A-08 | Displayed balance may lag about 1 s; balance at placement is strongly consistent | data-and-events.md | Stale displayed balance acceptable? How stale? |
| A-09 | Regulatory reporting consumes our events asynchronously; currency is in the balance key (`balance#<currency>`, decided 2026-12-10), so a second currency is a new item, not a migration; placement and settlement reject a currency mismatch | ADR-001, ADR-002, data-and-events.md | What does the regulator need, how fast? Second currency = new country with data residency? |
| A-10 | Daily volume unknown; size for peak and burst; several popular markets may resolve together | operations.md | Daily volume? Popular markets resolving at once? How is 99.95% measured? |
| A-11 | Consumers need per-(user, currency) and per-market order, not global; replay of recent history | data-and-events.md | Global order needed? How far back to replay? |
| A-12 | Bets per user per market unknown; same-user credits in one market can be coalesced | decision log (N-01) | Typical bets per user per market? |
| A-13 | Payouts rounded down to the centavo | ADR-001, ADR-004 | Rounding rule, and who keeps the remainder? |
| A-14 | 5-year retention via hot ledger plus immutable archive | operations.md | Daily volume to plan for? Accepted archive formats? |
| A-15 | Big matches are scheduled, so capacity can be pre-warmed; DynamoDB warm throughput is a permanent floor, so unscheduled spikes up to it are covered; Fargate pre-scaling covers only scheduled matches | ADR-002, operations.md | Calendar of high-traffic events? Frequency of unscheduled spikes? |
| A-16 | No in-play bet delay; suspension plus odds freshness prevents past-posting | ADR-004 | In-play bet delay today? How long, and does p99 400 ms exclude it? |
| A-17 | Odds freshness threshold configurable per market type; value set by Draftea | ADR-004, operations.md | Max odds age for live and pre-match? |
| A-18 | Exact house balance daily; intraday figures approximate | data-and-events.md | Exact real-time house exposure needed? |
| A-19 | Odds below 1.0000 (10^4) are rejected, so winnings are never negative | ADR-004, specs | Minimum odds accepted? |
