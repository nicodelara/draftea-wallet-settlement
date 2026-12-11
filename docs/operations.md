# Operations
<!-- Limit: 3 pages -->

## Compute

| Workload | Runs on | Why |
|---|---|---|
| Placement and wallet API | ECS Fargate, long-lived Go services | ADR-004 needs each node to hold the odds feed in memory; no cold start inside the 400 ms p99; no servers to patch |
| Coordinator, settlement workers, event translator, late-bet consumer | Lambda with SQS and Kinesis event sources | Bursty work that is idle most of the time; managed checkpoints, retries and DLQs |

- **Rejected:** Lambda for placement (a feed subscription per environment, or an odds cache on the critical path); EKS (real load for 6 engineers, no concrete gain); Fargate for workers (idle tasks or scaling from zero inside the 60 seconds).
- **Settlement rate cap on Lambda:** the event source mapping's maximum concurrency times goroutines per invocation (for example 12 x 10 = 120 in flight) replaces the in-memory token bucket from ADR-005. The ceiling is approximate because it depends on transaction latency.
- **Risk:** how fast Lambda scales on SQS at the start of a big settlement is not verified. The load test decides it. The fallback is Fargate workers.

## SLOs

| SLO | Target | Counts as failure |
|---|---|---|
| Placement availability, live events | 99.95% per month (about 21.6 minutes) | 5xx, timeouts, responses over 400 ms, and stale-odds rejections caused by our own lag |
| Placement latency | p99 < 400 ms server side | - |
| Settlement | 95% of a market in 60 s, 100% in 5 min | Market not `settled` 5 minutes after the result |

- **What does not count:** business rejections (insufficient funds, worse odds) and markets the provider suspended.
- **Stale odds, measured only with our clocks** (provider timestamps are unreliable, ADR-006). Each odds update is stamped at ingestion and at the placement node's cache. If that internal lag exceeded the freshness threshold (A-17) for a stale rejection, it counts against our SLO; otherwise the provider was late, and it counts against a separate **market availability** SLI, reported against the provider's SLA.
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

### Illustrative monthly cost (an example, not a forecast)

Assumptions: average `V = 100` placements/s, chosen only to show the arithmetic because real volume is unknown (A-10), not a claim about Draftea; every bet settled once; us-east-1; DynamoDB Standard on-demand at $0.625 per million write request units and $0.125 per million read request units (AWS DynamoDB on-demand pricing page, Standard table class, read 2026-12-10).

| Line | Units per month | USD per month |
|---|---|---|
| Bets, `B = 100 x 2.63 x 10^6` | 263 million | - |
| Writes, 14 per bet | 3.68 billion WRU | about 2,300 |
| Balance reads, 20 x 0.5 per bet | 2.63 billion RRU | about 330 |
| `user_seq` strongly consistent reads, 2 per bet (ADR-003) | 0.53 billion RRU | about 66 |
| **DynamoDB requests** | | **about 2,700** |

Storage, pre-warming, Kinesis, Fargate, Lambda and S3 are not priced here; look them up at estimation time. The estimate breaks if the GSI write inside a transaction costs 2 units (P-18: 16 per bet, +14% on writes), if reads per bet differ from 20, or if items exceed 1 KB.

### What breaks at 10x

- **10x average volume:** DynamoDB request cost grows linearly (about $27,000/month in the example). That is the trigger ADR-001 and ADR-002 name to compare against PostgreSQL, which would need sharding at 10x.
- **10x burst:** about 1.4M WRU/s instead of the planned 140k floor, plus about 1.2M RRU/s of balance reads: quota raises and warm throughput far beyond today's plan.
- **Settlement:** the 8k/s cap and about 120 in flight become about 80k/s and 1,200; Lambda concurrency and per-user conflicts are untested there.
- **Fargate:** peak pre-scaling grows 10x.

## Pre-warming and quotas (verified in the AWS docs)

- **Warm throughput** is the rate a table or GSI absorbs instantly. It is raised in advance, per table and per GSI, without changing the billing mode, and raising it is charged. **It cannot be lowered**, so pre-warming is one-off: about 140k write units/s (84k placement plus 55k settlement) on the table and the `by_market` GSI, because a GSI short on write capacity throttles the base table.
- **Quotas:** the default on-demand quota is 40,000 read and 40,000 write request units per table. It is adjustable, and we must raise it above about 140k writes. Reads too: 240k balance reads/s in a burst at eventually consistent cost is about 120k read units.
- **Fargate** is pre-scaled before scheduled big matches (A-15), because autoscaling does not react within a 60-second burst.

## Load test (rollout validation, not part of this submission)

- 12k placements/s for 60 s while a 500k-bet market settles, about 140k write units/s (P-07).
- Measure:
  - p99 of placement;
  - settlement time to 95% and 100%;
  - `TransactionConflict` and throttling rates;
  - Lambda scale-up time on SQS;
  - with `ReturnConsumedCapacity`, whether the GSI write inside a transaction costs 1 or 2 units (P-18).
- Break tests: kill workers mid-batch, duplicate results, results out of order, a correction during a settlement.

## Failure modes

| Failure | Handling |
|---|---|
| Worker crash mid-batch | SQS redelivers after the visibility timeout; settled bets fail the version condition with no effect (ADR-005) |
| Poison batch | DLQ, pages on-call |
| CDC or public stream lag | `IteratorAge` alarm; late bets settle when the stream catches up |
| Crash between money write and event | No dual write: events come from CDC on the ledger (ADR-003) |
| Our odds lag over the threshold | Stale-odds rejections burn the SLO budget |
| Pre-warming falls short | SDK backoff slows placement and settlement (ADR-005) |

## Rollout

1. Raise on-demand quotas and warm throughput once, for the table and the `by_market` GSI.
2. Run the load and break tests above before production traffic.
3. Enable the alarms below before the first live event.
4. Pre-scale Fargate before each scheduled big match.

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
- DynamoDB keeps a hot window `H` of ledger and bets for statements and corrections; its size depends on the correction window and statement depth (A-02, A-14). Older items leave DynamoDB only once confirmed in the archive.
