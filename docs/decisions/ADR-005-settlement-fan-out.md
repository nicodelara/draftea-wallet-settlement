# ADR-005: Normal settlement fan-out and bets in flight at suspension

**Status:** Accepted. The settlement guard was amended by ADR-006.

## Context

When a market resolves, every open bet on it is settled. The brief sets 95% of a market's bets within 60 seconds of the result and all within 5 minutes, for up to 500,000 open bets. That means about 7.9k settlements/s (N-01). Each settlement is one `TransactWriteItems` with 3 items (balance item, ledger transaction, bet), plus the market GSI update, about 7 write units, so about 55k WRU/s. A goal can resolve a market and trigger the 12,000 bets/s burst at the same time (conflict C-04), so the worst case is about 140k WRU/s on the same table (84k for placement plus 55k for settlement).

The per-market GSI (`market_id#shard`, ADR-002) is eventually consistent: a bet accepted just before suspension may not appear in the coordinator's query yet (P-09).

Out of scope here and moved to ADR-006: result corrections, negative balances, out-of-order results (P-12).

## Options considered

| Concern | Options |
|---|---|
| Fan-out and crash recovery | (1) Single sequential worker; (2) coordinator + SQS + worker pool; (3) Step Functions Distributed Map |
| Coexisting with the placement burst | (1) Fixed rate cap with capacity sized for the sum; (2) adaptive brake giving placement priority; (3) separate table or region |
| Bets in flight at suspension | (1) Fixed grace period before reading the GSI; (2) per-shard bet counters in the placement transaction; (3) stream safety net plus a second GSI pass |

## Decision

- **Coordinator + SQS + worker pool.** The coordinator reads each GSI shard of the market and enqueues batches of about 100 bet IDs (about 5,000 messages). Workers settle each bet in its own transaction with the ID `settle#<bet>#<version>` and the version condition on the bet: `effective_version` must be absent; if it is not, the worker follows the re-settlement rules of ADR-006 (ADR-003). At an assumed 15 ms per transaction (to be measured, P-07), 7.9k/s needs about 120 transactions in flight. Within a batch, bets of the same user are settled serially and bets of different users concurrently, so a worker does not conflict with itself on `user_seq` (U-1, ADR-003); conflicts across batches are handled by the retry loop.
  - Crash recovery needs no cursor: the bet's `effective_version` is the checkpoint. A dead worker's message is redelivered after the visibility timeout. A dead coordinator re-enqueues from the start. In both cases bets already settled fail the condition with no effect. Messages that keep failing go to a DLQ with an alarm.
- **Fixed rate cap plus a minimal brake.** Settlement workers share a token bucket capped at about 8k/s, and pre-warmed capacity (ADR-002, P-06) covers about 140k WRU/s. One brake only: once 95% of the market is settled, settlement drops to 50% of the cap if placement is being throttled. A user who places a bet while an earlier one settles can hit `TransactionConflict`; both paths retry briefly.
- **Stream safety net for bets in flight.** Every committed bet leaves through the Kinesis CDC stream (ADR-003). A consumer that sees a bet on an already resolved market settles it immediately with the same idempotent ID. This consumer works even after the market is marked settled.
- **A market becomes `settled` only when it has 0 open bets.** A second GSI pass checks this. If the market has not reached 0 open bets 5 minutes after the result, an alarm fires: that is the brief's "all within 5 minutes" limit.

## Deviation: why not the adaptive brake

An adaptive brake (slow settlement when placement throttling or p99 rises) protects the 400 ms p99 better. We rejected it because:

- the 60-second target for 95% leaves almost no room to slow down;
- a feedback loop has to be tuned and can oscillate, which is a hard thing for 6 engineers on call to debug.

The minimal brake keeps the useful part: it only acts on the last 5%, which has 5 minutes.

## What we give up

- We pay for the combined peak through pre-warming, even if a goal rarely lands on a market resolution.
- If pre-warming falls short, SDK backoff slows placement and settlement equally during the first 95%.
- Completeness depends on the stream's health. If the stream lags more than 5 minutes, we break "all within 5 minutes", but a bet is never lost: the alarm fires and the bet is settled when the stream catches up.

## Why not the others

- **A single worker** takes 83 to 166 minutes at 10 to 20 ms per transaction.
- **Step Functions** adds a service to operate and a per-transition cost (price to verify) without adding correctness: idempotency is still what makes retries safe.
- **A separate table** does not help: the user's balance item is the same for placing and settling.
- **A grace period** is a guess: AWS gives no bound on GSI lag, and the wait eats into the 60 seconds.
- **Per-shard counters** prove completeness but add a 4th item to every placement, 9 write units instead of 7 (+29%), exactly during the burst.

## What would make us change our mind

- The load test shows settlement contention pushing placement p99 over 400 ms: revisit the adaptive brake.
- Stream lag regularly approaches 5 minutes, or Draftea requires proof of completeness at resolution time: switch to per-shard counters (option 2), whose cost is known.
