# ADR-002: DynamoDB transactions for atomic bet placement

**Status:** Accepted

## Context

A placement must debit the stake and create the bet atomically. Two concurrent bets for the same user must never spend the same money (ADR-001). The worst case is about 20k transactions/s: the 12,000 placements/s goal burst overlapping with about 7,900 settlement credits/s for a 500,000-bet market. Placement needs p99 under 400 ms and 99.95% availability. A team of 6 builds and runs the system, and the design must survive 10x peak.

## Options considered

1. **PostgreSQL (Aurora)**: one SQL transaction with a conditional `UPDATE balances ... WHERE available >= stake`, plus ledger, bet and outbox inserts.
2. **DynamoDB**: one `TransactWriteItems` with a `ConditionExpression` on the balance item.
3. **Per-user serialization** in the application over a queue partitioned by `user_id`.

| Requirement | PostgreSQL | DynamoDB |
|---|---|---|
| Burst and 10x | Single writer, unverified at about 20k tx/s; sharding needed at 10x | Scales horizontally; quota increases at 10x |
| 99.95% | Writer failover consumes error budget | No failover of our own |
| Per-market settlement and corrections | Strongly consistent index | Sharded, eventually consistent GSI |
| Team of 6 | Vacuum, partitions, connection pooling, upgrades | Little to operate; careful key design |
| Cost | Roughly flat per instance | Linear per write (formula in `docs/operations.md`) |

## Decision

Option 2. A placement is one `TransactWriteItems` of 3 items:

- **Balance item.** One per user and currency (`SK balance#<currency>`, A-09). It holds `available` and `pending_stakes` together, updated with `available = available - stake, pending_stakes = pending_stakes + stake` under the conditions `attribute_exists` and `available >= stake`. A bet in a currency the user has no balance item for fails the condition and is rejected as `currency_mismatch`. One item means one condition and one point of contention per user and currency.
- **Ledger transaction item** with its postings embedded (ADR-001).
- **Bet item.**

If two bets race, one transaction succeeds. The other is cancelled with `TransactionCanceledException`, is retried, and then fails the balance condition, so it is rejected for insufficient funds. Bets are indexed by market in a GSI whose partition key is sharded (`market_id#shard`), so settling 500,000 bets does not concentrate writes on one partition. Kick-off times are known, so capacity for the table and the GSI is pre-warmed before big matches. Audit and ad-hoc queries run on exports to S3, queried with Athena.

## What we give up

- **Cost grows linearly with volume.** Transactional writes cost 2 write units per item, plus 1 for the market GSI entry: about 7 per placement and about 84k/s at the burst. The GSI write was missing in the first version of this ADR; see `docs/data-and-events.md`.
- **No strongly consistent per-market query.** Settlement reads open bets through an eventually consistent GSI and must handle that lag.
- **No ad-hoc SQL on live data.** Audit queries depend on the S3 export pipeline.
- **Pre-warmed capacity is a permanent floor, and we pay for raising it once.** DynamoDB warm throughput cannot be lowered after it is raised (verified, see operations.md). Unscheduled spikes up to that floor are therefore covered. The per-table quota must also be raised. Fargate pre-scaling still covers only scheduled matches.

## Why not the others

- **PostgreSQL** fits the relational ledger and costs less at high sustained volume. Its main risk, single-writer capacity at about 20k transactions/s, could not be verified in this submission, and 10x would require sharding.
- **Per-user serialization** turns placement into request/response over a queue, which threatens p99 under 400 ms, and it is too much machinery for 6 engineers.

## What would make us change our mind

Real volume makes the per-write cost clearly exceed a PostgreSQL cluster sized for peak, or a load test shows that GSI lag or transaction conflicts break the settlement SLO.
