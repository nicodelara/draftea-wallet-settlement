# Operations
<!-- Limit: 3 pages -->

## Compute

| Workload | Runs on | Why |
|---|---|---|
| Placement and wallet API | ECS Fargate, long-lived Go services | ADR-004 needs each node to hold the odds feed in memory; no cold start inside the 400 ms p99; no servers to patch |
| Coordinator, settlement workers, event translator, late-bet consumer | Lambda with SQS and Kinesis event sources | Bursty work that is idle most of the time; managed checkpoints, retries and DLQs |

- **Rejected:** Lambda for placement (each environment would need its own feed subscription or an external odds cache on the critical path); EKS (a cluster is real load for 6 engineers with no concrete gain); Fargate for workers (idle tasks or scaling from zero while the 60-second clock runs).
- **Settlement rate cap on Lambda:** the event source mapping's maximum concurrency times goroutines per invocation (for example 12 x 10 = 120 in flight) replaces the in-memory token bucket from ADR-005. The ceiling is approximate because it depends on transaction latency.
- **Risk:** how fast Lambda scales on SQS at the start of a big settlement is not verified. The load test decides it. The fallback is Fargate workers.

## SLOs

| SLO | Target | Counts as failure |
|---|---|---|
| Placement availability, live events | 99.95% per month (about 21.6 minutes) | 5xx, timeouts, responses over 400 ms, and stale-odds rejections caused by our own lag |
| Placement latency | p99 < 400 ms server side | - |
| Settlement | 95% of a market in 60 s, 100% in 5 min | Market not `settled` 5 minutes after the result |

- **What does not count:** business rejections (insufficient funds, worse odds) and markets the provider suspended.
- **Stale odds, measured only with our clocks.** We do not use the provider's timestamps, which we ruled unreliable in ADR-006. Each odds update is stamped when it enters our ingestion and again when it reaches a placement node's cache. If that internal lag was over the freshness threshold (A-17) when a placement was rejected as stale, the rejection counts against our SLO. Otherwise the provider was late, and the rejection counts against a separate **market availability** SLI, reported against the provider's SLA.
- Question for Draftea: is the availability that matters the system's, or what the user sees including suspended markets?

## Cost formula

Volume is unknown (A-10), so cost is a function of the average placement rate `V` (bets per second). No volume is assumed here. Prices are to be taken from the AWS pricing pages for the chosen region at the time of estimation.

Bets per month: `B = V x 2.63 x 10^6`.

| Component | Monthly cost |
|---|---|
| DynamoDB writes (on-demand) | `B x 14 x P_wru`: 7 write units to place and 7 to settle, GSI included. Deposits, withdrawals and corrections are a small addition. |
| DynamoDB reads | `B x 20 x 0.5 x P_rru`: 20 balance reads per bet at eventually consistent cost, plus settlement GSI queries, which are small |
| DynamoDB storage | `GB_hot x P_storage`: ledger, bets and the GSI for the hot window `H` |
| Pre-warming | One-off charge for raising warm throughput (see below) |
| CDC (Kinesis Data Streams for DynamoDB) | `B x 14 x P_cdc` change data capture units (1 KB items), plus `shards x hours x P_shard`, 7-day retention and enhanced fan-out per consumer |
| Public events stream | Same structure as CDC, 5 consumers with enhanced fan-out |
| Fargate | `tasks x hours x (vCPU x P_vcpu + GB x P_gb)`, sized for the burst during live events and smaller outside them |
| Lambda | `invocations x P_inv + GB-seconds x P_gbs` |
| S3, Firehose, Athena | `GB_archive x P_s3 + GB_ingested x P_firehose + TB_scanned x P_athena` |

Expected shape, to check with real prices: DynamoDB writes grow linearly with `B` at 14 write units per bet, so we expect them to be the largest line. Fargate is sized by peak, not by `V`. If writes turn out unaffordable at the real volume, ADR-001 and ADR-002 name that as the reason to revisit.

## Pre-warming and quotas (verified in the AWS docs)

- **Warm throughput** is the rate a table or GSI can absorb instantly. It can be raised in advance for planned peaks, for the table and each GSI separately, without changing the billing mode. Raising it is charged. **Once raised it cannot be lowered**, so pre-warming is a one-off, not a step before every match: we raise it once to about 140k write units/s (84k placement plus 55k settlement) on the table and the `by_market` GSI. The GSI matters because a GSI short on write capacity throttles writes to the base table.
- **Quotas:** the default on-demand quota is 40,000 read and 40,000 write request units per table. It is adjustable, and we must raise it above about 140k writes. Reads too: 240k balance reads/s in a burst at eventually consistent cost is about 120k read units.
- **Fargate** is pre-scaled before scheduled big matches (A-15), because autoscaling does not react within a 60-second burst.

## Load test (rollout validation, not part of this submission)

- 12k placements/s for 60 s while one 500k-bet market settles, about 140k write units/s (P-07).
- Measure:
  - p99 of placement;
  - settlement time to 95% and 100%;
  - `TransactionConflict` and throttling rates;
  - Lambda scale-up time on SQS;
  - with `ReturnConsumedCapacity`, whether the GSI write inside a transaction costs 1 or 2 units (P-18).
- Break tests: kill workers mid-batch, duplicate results, results out of order, a correction during a settlement.

## Alarms

| Alarm | Pages on-call | Origin |
|---|---|---|
| Market not `settled` 5 minutes after its result | Yes | P-15 |
| Settlement DLQ not empty | Yes | P-15 |
| CDC or public stream `IteratorAge` above 1 minute | Yes | P-15 |
| Daily reconciliation: postings do not sum to zero, or a projection differs from its postings | Yes | ADR-001 |
| Deposit with a known provider ID and a different amount | Yes | P-13 |
| Result with a known version and different content | Yes | P-13 |
| Re-settlement not finished | Yes | P-17 |
| Number and total of negative balances | No, dashboard and risk | P-17 |
| Internal odds lag over threshold | No, burns SLO budget and shows on the dashboard | SLO |
| Error budget burn rate | Yes, at fast burn | SLO |

## Retention (P-02)

- Kinesis CDC and public streams keep 7 days, which is enough to recover a consumer that was down (ADR-003).
- Firehose and table exports write to S3 with Object Lock in compliance mode for 5 years, so records are immutable and kept for the period the regulator requires.
- DynamoDB keeps a hot window `H` of ledger and bets for statements and corrections. The size of `H` depends on the maximum correction window and on how far back users read their statements, both questions for Draftea (A-02, A-14). Older items leave DynamoDB only after they are confirmed in the archive.
