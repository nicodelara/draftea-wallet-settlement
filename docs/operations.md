# Operations
<!-- Limit: 3 pages -->

## Compute

| Workload | Runs on | Why |
|---|---|---|
| Placement and wallet API | ECS Fargate, long-lived Go services | ADR-004 needs each node to hold the odds feed in memory; no cold start in the 400 ms p99 |
| Coordinator, settlement workers, event translator, late-bet consumer | Lambda with SQS and Kinesis event sources | Bursty, mostly idle work; managed checkpoints, retries and DLQs |

- **Rejected:** Lambda for placement (feed subscription per environment, or a cache on the critical path); EKS (load for 6 engineers, no gain); Fargate for workers (idle tasks, or scaling from zero in 60 seconds).
- **Settlement rate cap on Lambda:** the event source mapping's maximum concurrency times goroutines per invocation (for example 12 x 10 = 120 in flight) replaces ADR-005's in-memory token bucket; approximate, since it depends on transaction latency.
- **Risk:** Lambda scale-up on SQS at the start of a big settlement is unverified; the load test decides. Fallback: Fargate workers.

## SLOs

| SLO | Target | Counts as failure |
|---|---|---|
| Placement availability, live events | 99.95% per month (about 21.6 minutes) | 5xx, timeouts, responses over 400 ms, and stale-odds rejections caused by our own lag |
| Placement latency | p99 < 400 ms server side | - |
| Settlement | 95% of a market in 60 s, 100% in 5 min | Market not `settled` 5 minutes after the result |

- **What does not count:** business rejections (insufficient funds, worse odds) and markets the provider suspended.
- **Stale odds are measured only with our clocks** (provider timestamps are unreliable, ADR-006): each update is stamped at ingestion and at the node's cache. Rejections from our own lag over the freshness threshold (A-17) count against our SLO; others count against a separate **market availability** SLI, reported against the provider's SLA.
- Question for Draftea: does availability mean the system's, or what users see including suspended markets?

## Cost

The brief gives rates, not hours per rate or a daily volume (A-10), so peak capacity and monthly cost are separate. Prices: DynamoDB Standard on-demand, us-east-1, $0.625 per million write request units (WRU) and $0.125 per million read request units (RRU) (AWS pricing page, read 2026-12-10).

Per bet: 14 WRU (7 to place, 7 to settle, GSI included); 10 RRU (20 balance reads at 0.5 each, eventually consistent); 2 RRU (two strongly consistent `user_seq` reads, ADR-003).

### Peak capacity (not a monthly bill)

| Brief rate | Write units/s | Read units/s |
|---|---|---|
| Peak sustained, 4,000 bets/s | 28,000 to place; 56,000 with settlement at the same rate | 80,000 reads/s x 0.5 = 40,000 |
| Burst, 12,000 bets/s for about 60 s | 84,000 | 240,000 x 0.5 = 120,000 |
| Burst plus a 500,000-bet market settling (about 7.9k/s) | about 140,000 | 120,000 |

This sizes pre-warming and quotas, not the bill. One burst is 720,000 bets, about $7.4 of requests (at $10.25 per million bets); goals per month are not in the brief, so no monthly burst figure.

### Monthly request cost (DynamoDB, place and settle only)

**Assumption:** the monthly average equals the brief's quiet weekday rate, 200 bets/s, the only continuous non-peak rate it names; the real quiet and peak mix is unknown, so this is not a forecast. The upper bound assumes every second is peak sustained, 4,000 bets/s. Every bet settles once; a month is 2.63 million seconds.

| Line | 200/s (assumed average) | 4,000/s all month (upper bound) |
|---|---|---|
| Bets per month | 526 million | 10.5 billion |
| Writes, 14 WRU per bet | about $4,600 | about $92,050 |
| Balance reads, 10 RRU per bet | about $660 | about $13,150 |
| `user_seq` reads, 2 RRU per bet | about $130 | about $2,630 |
| **DynamoDB requests per month** | **about $5,390** | **about $107,800** |

Not priced here: hot-window storage `H`, pre-warming (one-off), Kinesis (about 14 change units per bet plus shard-hours), Fargate, Lambda, S3, Firehose, Athena. The estimate moves if the GSI write in a transaction costs 2 units (P-18: 16 per bet, writes +14%, about +$660 at 200/s), if reads per bet differ from 20, or if items exceed 1 KB.

### What breaks at 10x

- **10x peak sustained (40,000 bets/s):** about 280,000 write units/s to place (560,000 with settlement) and 400,000 read units/s, far over the default 40,000 per table.
- **10x burst (120,000 bets/s):** about 1.4M write units/s and 1.2M read units/s, far beyond today's quotas and warm throughput.
- **10x monthly:** requests grow linearly, about $5,390 to $53,900 at 2,000 bets/s average: the trigger ADR-001 and ADR-002 name to compare PostgreSQL, which would need sharding.
- **Settlement:** the 8k/s cap and about 120 in flight become 80k/s and 1,200; Lambda concurrency and per-user conflicts are untested.
- **Fargate:** peak pre-scaling grows 10x.

## Pre-warming and quotas (verified in the AWS docs)

- **Warm throughput** is the rate a table or GSI absorbs instantly. Raised in advance per table and GSI, billing mode unchanged; raising it is charged and **it cannot be lowered**, so pre-warming is one-off: about 140k write units/s (84k placement plus 55k settlement) on the table and the `by_market` GSI, because a GSI short on write capacity throttles the base table.
- **Quotas:** the default is 40,000 read and 40,000 write units per table, adjustable. Raise writes above about 140k and reads above about 120k (240k balance reads/s at half cost).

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
| CDC or public stream lag | `IteratorAge` alarm; late bets settle when the stream catches up |
| Crash between money write and event | No dual write: events come from CDC on the ledger (ADR-003) |
| Our odds lag over the threshold | Stale-odds rejections burn the SLO budget |
| Pre-warming falls short | SDK backoff slows placement and settlement (ADR-005) |

## Region failure

One region; DynamoDB, Fargate, Lambda and Kinesis already span its AZs. In a region outage, placement and settlement stop until it recovers. Committed ledger, balances and bets survive (DynamoDB, S3 archive); the Fargate odds cache and in-flight SQS messages do not, and uncommitted requests are retried idempotently. **RPO:** near zero once the region is back; no cross-region copy, so permanent loss is not covered. **RTO:** hours for 6 engineers, measured in a runbook. No multi-region now: Global Tables double write cost and add conflict handling to a single-writer ledger, and the brief does not ask. Revisit for a second country (A-09) or a hard RTO (ADR-001, ADR-002).

## Rollout

1. Raise on-demand quotas and warm throughput once, for the table and the `by_market` GSI.
2. Run the load and break tests above before production traffic.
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

## Retention (P-02)

- Kinesis CDC and public streams keep 7 days, enough to recover a down consumer (ADR-003).
- Firehose and table exports write to S3 with Object Lock in compliance mode for 5 years: immutable, kept as long as the regulator requires.
- DynamoDB keeps a hot window `H` for statements and corrections, sized by the correction window and statement depth (A-02, A-14). Older items leave only once confirmed in the archive.
