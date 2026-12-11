# ADR-005: Normal settlement fan-out and bets in flight at suspension

**Status:** Accepted. The settlement guard was amended by ADR-006.

## Context

Every open bet of a resolved market settles: 95% of up to 500,000 within 60 seconds, all within 5 minutes, about 7.9k/s (N-01), at about 7 write units each (3-item transaction plus GSI): about 55k WRU/s. A goal can trigger the 12,000 bets/s burst at the same time (C-04): about 140k WRU/s on one table. The market GSI (ADR-002) is eventually consistent: a bet accepted just before suspension may be missing from the coordinator's query (P-09).

## Options considered

| Concern | Options |
|---|---|
| Fan-out and crash recovery | (1) Single sequential worker; (2) coordinator + SQS + worker pool; (3) Step Functions Distributed Map |
| Coexisting with the placement burst | (1) Fixed rate cap with capacity sized for the sum; (2) adaptive brake giving placement priority; (3) separate table or region |
| Bets in flight at suspension | (1) Fixed grace period before reading the GSI; (2) per-shard bet counters in the placement transaction; (3) stream safety net plus a second GSI pass |

## Decision

- **Coordinator + SQS + worker pool.** The coordinator reads each GSI shard and enqueues batches of about 100 bet IDs. Workers settle each bet in its own transaction under the `effective_version` guard (ADR-006). At an assumed 15 ms each (P-07), that is about 120 in flight. Same-user bets in a batch run serially (U-1).
- **No cursor.** `effective_version` is the checkpoint: redeliveries and restarts hit settled bets harmlessly; repeated failures go to a DLQ with an alarm.
- **Fixed rate cap plus a minimal brake.** Settlement is capped at about 8k/s; pre-warmed capacity covers about 140k WRU/s. After 95% settles, it drops to 50% of the cap if placement is throttled.
- **Stream safety net.** A CDC consumer settles any bet committed on an already resolved market, with the same ID.
- **A market is `settled` only at 0 open bets** (second GSI pass), with an alarm at 5 minutes.

## Deviation: no adaptive brake

An adaptive brake protects the p99 better, but the 60-second target leaves little room to slow down and feedback loops are hard for 6 engineers on call to debug. The minimal brake acts only on the last 5%, which has 5 minutes.

## What we give up

- We pre-warm for the combined peak even if goals rarely coincide with a resolution.
- If pre-warming falls short, SDK backoff slows both equally during the first 95%.
- Completeness depends on stream health: lag over 5 minutes breaks "all within 5 minutes", but no bet is lost and it settles on catch-up.

## What would make us change our mind

- Load tests show settlement contention pushing placement p99 over 400 ms: revisit the adaptive brake.
- Stream lag regularly nears 5 minutes, or Draftea needs proof of completeness at resolution: switch to per-shard counters (option 2), whose cost is known.
