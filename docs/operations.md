# Operations
<!-- Limit: 3 pages -->

## Compute

| Workload | Runs on | Why |
|---|---|---|
| Placement and wallet API | ECS Fargate, long-lived Go services | ADR-004 needs each node to hold the odds feed in memory; no cold start in the 400 ms p99 |
| Coordinator, settlement workers, event translator, late-bet consumer | Lambda with SQS and Kinesis event sources | Bursty, mostly idle; managed checkpoints, retries, DLQs |

- **Rejected:** Lambda for placement (feed subscription or a cache on the critical path); EKS (load for 6 engineers); Fargate for workers (idle tasks, or scaling from zero in 60 seconds).
- **Settlement rate cap on Lambda:** event source mapping maximum concurrency times goroutines per invocation (for example 12 x 10 = 120 in flight) replaces ADR-005's in-memory token bucket; approximate, depending on transaction latency.
- **Risk:** Lambda scale-up on SQS at a big settlement's start is unverified; the load test decides. Fallback: Fargate workers.

## SLOs

| SLO | Target | Counts as failure | How we measure |
|---|---|---|---|
| Placement availability, live events | 99.95% per month (about 21.6 minutes) | 5xx, timeouts, responses over 400 ms, and stale-odds rejections caused by our own lag | Monthly: 1 - failed / ALB `RequestCount`. Failed: `HTTPCode_Target_5XX` + `HTTPCode_ELB_5XX` plus responses over 400 ms and our stale-odds rejections (internal odds lag), from app metrics |
| Placement latency | p99 < 400 ms server side | - | p99 of ALB `TargetResponseTime` |
| Settlement | 95% of a market in 60 s, 100% in 5 min | Market not `settled` 5 minutes after the result | Per market and `result_version`: `occurred_at` of `market.settled` (100%, at 0 open bets) or of the `bet.settled` reaching 95% of the market's bets, minus `occurred_at` of `market.result_received`, joined by `market_id` and `result_version` (`market.settled` has no result time). Over 60 s misses 95%; over 5 min fails |

- **What does not count:** business rejections (insufficient funds, worse odds) and provider-suspended markets.
- **Stale odds are measured only with our clocks** (provider timestamps are unreliable, ADR-006): each update is stamped at ingestion and at the node's cache. Rejections from our own lag over the threshold (A-17) count against our SLO; others count against a separate **market availability** SLI, against the provider's SLA.
- Question for Draftea: does availability mean the system's, or what users see including suspended markets?

## Cost

The brief gives rates, not hours per rate or daily volume (A-10), so peak capacity and monthly cost are separate. Per bet: 14 WRU (7 to place, 7 to settle, GSI included); 10 RRU (20 balance reads at 0.5 each, eventually consistent); 2 RRU (two strongly consistent `user_seq` reads, ADR-003).

### Peak capacity (not a monthly bill)

| Brief rate | Write units/s | Read units/s |
|---|---|---|
| Peak sustained, 4,000 bets/s | 28,000 to place; 56,000 with settlement at the same rate | 80,000 reads/s x 0.5 = 40,000 |
| Burst, 12,000 bets/s for about 60 s | 84,000 | 240,000 x 0.5 = 120,000 |
| Burst plus a 500,000-bet market settling (about 7.9k/s) | about 140,000 | 120,000 |

One burst is 720,000 bets, about $7.4 of requests ($10.25 per million bets); goals per month are not in the brief, so no monthly burst figure.

### Monthly estimate

**Assumption:** the monthly average is the brief's quiet weekday rate, 200 bets/s, its only continuous non-peak rate: 526 million bets in a 2.63-million-second month, each settled once. Prices: us-east-1, read 2026-12-11. Formulas, assumptions and sources: [`data-and-events.md`](data-and-events.md#cost-math).

| Service | Role | USD per month |
|---|---|---|
| DynamoDB requests | 14 WRU and 12 RRU per bet | 5,390 |
| DynamoDB storage, PITR, exports | Hot window `H`, assumed 30 days | 1,000 |
| Kinesis: CDC units and both streams | Outbox and public events, 7 days | 2,290 |
| Lambda | Workers and stream consumers | 350 |
| SQS | Settle queue and DLQ | 7 |
| Fargate and ALB | Placement and wallet API | 620 |
| CloudWatch | Logs, metrics, alarms | 560 |
| Firehose and S3 | 5-year archive, GZIP, at month 12 | 1,230 |
| **Total** | | **about 11,400 (±30%: 8,000 to 14,900)** |

- **About $0.000022 per bet** ($22 per million). **DynamoDB requests dominate** (47%), then Kinesis (20%) and the archive (11%).
- **Archive growth:** GZIP at an assumed 2:1 ratio; S3 alone is about $4,000 a month at 5 years.
- **Moves it:** GSI write at 2 units (P-18: +$660), items over 1 KB, `H` (about $700 per 30 days), daily full exports instead of incremental (about +$4,200 at 30 days).
- **Upper bound:** 4,000 bets/s all month makes DynamoDB requests alone about $107,800.
- **Not priced:** Athena (scan layout not designed), pre-warming (one-off), peak Fargate pre-scaling (hours unknown), data transfer out.

### What breaks at 10x

**Breaks first:** DynamoDB write quota and warm throughput. Raise both ahead of time; at about 2,000 bets/s average, revisit ADR-002.

- **10x peak sustained (40,000 bets/s):** about 280,000 write units/s to place (560,000 with settlement) and 400,000 read units/s, far over the 40,000 default.
- **10x burst (120,000 bets/s):** about 1.4M write units/s and 1.2M read units/s, far beyond quotas and warm throughput.
- **10x monthly:** requests grow linearly, about $5,390 to $53,900; ADR-001 and ADR-002 then say to compare PostgreSQL, needing sharding.
- **Settlement:** the 8k/s cap and about 120 in flight become 80k/s and 1,200; Lambda concurrency and per-user conflicts untested.
- **Fargate:** peak pre-scaling grows 10x.

## Pre-warming and quotas (verified in the AWS docs)

- **Warm throughput** (rate a table or GSI absorbs instantly) is raised per table and GSI, billing mode unchanged; raising it is charged and **it cannot be lowered**, so pre-warming is one-off: about 140k write units/s (84k placement plus 55k settlement) on the table and `by_market` GSI, as a GSI short on write capacity throttles the base table.
- **Quotas:** default 40,000 read and 40,000 write units per table, adjustable. Raise writes above about 140k and reads above about 120k (240k balance reads/s at half cost).

## Load test (rollout validation, not submitted)

- 12k placements/s for 60 s while a 500k-bet market settles, about 140k write units/s (P-07).
- Measure:
  - p99 of placement;
  - settlement time to 95% and 100%;
  - `TransactionConflict` and throttling rates;
  - Lambda scale-up time on SQS;
  - with `ReturnConsumedCapacity`, whether the GSI write inside a transaction costs 1 or 2 units (P-18).
- Break tests: kill workers mid-batch; duplicate and out-of-order results; a correction during settlement.

## Failure modes

| Failure | Handling |
|---|---|
| Worker crash mid-batch | SQS redelivers after the visibility timeout; settled bets fail the version condition with no effect (ADR-005) |
| Poison batch | DLQ, pages on-call |
| CDC or public stream lag | `IteratorAge` alarm; late bets settle on catch-up |
| Crash between money write and event | No dual write: events come from ledger CDC (ADR-003) |
| Our odds lag over the threshold | Stale-odds rejections burn the SLO budget |
| Pre-warming falls short | SDK backoff slows placement and settlement (ADR-005) |

## Region failure

One region; DynamoDB, Fargate, Lambda and Kinesis span its AZs. In a region outage, placement and settlement stop until recovery. Committed ledger, balances and bets survive (DynamoDB, S3 archive); the Fargate odds cache and in-flight SQS messages do not; uncommitted requests retry idempotently. **RPO:** near zero once back; no cross-region copy, so permanent loss is not covered. **RTO:** hours for 6 engineers, measured in a runbook. No multi-region now: Global Tables double write cost and add conflicts to a single-writer ledger; the brief does not ask. Revisit for a second country (A-09) or a hard RTO (ADR-001, ADR-002).

## Rollout

1. Raise on-demand quotas and warm throughput once, table and `by_market` GSI.
2. Run the load and break tests above before production.
3. Enable the alarms below before the first live event.
4. Pre-scale Fargate before each scheduled big match (A-15); autoscaling cannot react within a 60-second burst.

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
| Internal odds lag over threshold | No, burns SLO budget | SLO |
| Error budget burn rate | Yes, at fast burn | SLO |
