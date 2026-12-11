# ADR-005: Normal settlement fan-out and bets in flight at suspension

**Status:** Accepted. The settlement guard was amended by ADR-006.

## Context

When a market resolves, every open bet is settled: 95% of up to 500,000 bets within 60 seconds, all within 5 minutes, about 7.9k settlements/s (N-01). Each is a 3-item `TransactWriteItems` plus the GSI update, about 7 write units, so about 55k WRU/s. A goal can trigger the 12,000 bets/s burst at the same time (C-04): worst case about 140k WRU/s on the same table.

The market GSI (ADR-002) is eventually consistent: a bet accepted just before suspension may be missing from the coordinator's query (P-09).

Out of scope here and moved to ADR-006: result corrections, negative balances, out-of-order results (P-12).

## Options considered

| Concern | Options |
|---|---|
| Fan-out and crash recovery | (1) Single sequential worker; (2) coordinator + SQS + worker pool; (3) Step Functions Distributed Map |
| Coexisting with the placement burst | (1) Fixed rate cap with capacity sized for the sum; (2) adaptive brake giving placement priority; (3) separate table or region |
| Bets in flight at suspension | (1) Fixed grace period before reading the GSI; (2) per-shard bet counters in the placement transaction; (3) stream safety net plus a second GSI pass |

## Decision

- **Coordinator + SQS + worker pool.** The coordinator reads each GSI shard of the market and enqueues batches of about 100 bet IDs. Workers settle each bet in its own transaction (`settle#<bet>#<version>`, ADR-003) under the `effective_version` guard (ADR-006). At an assumed 15 ms per transaction (P-07), 7.9k/s needs about 120 in flight. Same-user bets in a batch run serially, avoiding self-conflicts on `user_seq` (U-1).
- **No cursor.** The bet's `effective_version` is the checkpoint: a redelivered message or a restarted coordinator hits settled bets with no effect. Messages that keep failing go to a DLQ with an alarm.
- **Fixed rate cap plus a minimal brake.** Settlement is capped at about 8k/s and pre-warmed capacity covers about 140k WRU/s (ADR-002, P-06). Once 95% of the market is settled, settlement drops to 50% of the cap if placement is being throttled.
- **Stream safety net for bets in flight.** A CDC consumer settles any bet committed on an already resolved market, with the same idempotent ID.
- **A market becomes `settled` only at 0 open bets,** checked by a second GSI pass. If not reached 5 minutes after the result, an alarm fires.

Sequence: [`docs/architecture.md`](../architecture.md). Rate cap on Lambda and alarms: [`docs/operations.md`](../operations.md).

## Deviation: no adaptive brake

An adaptive brake protects the 400 ms p99 better, but the 60-second target leaves almost no room to slow down, and a feedback loop can oscillate, which is hard for 6 engineers on call to debug. The minimal brake acts only on the last 5%, which has 5 minutes.

## What we give up

- We pay for the combined peak through pre-warming, even if a goal rarely lands on a resolution.
- If pre-warming falls short, SDK backoff slows placement and settlement equally during the first 95%.
- Completeness depends on stream health: lag over 5 minutes breaks "all within 5 minutes", but no bet is lost; the alarm fires and the bet settles when the stream catches up.

## What would make us change our mind

- The load test shows settlement contention pushing placement p99 over 400 ms: revisit the adaptive brake.
- Stream lag regularly approaches 5 minutes, or Draftea requires proof of completeness at resolution time: switch to per-shard counters (option 2), whose cost is known.
