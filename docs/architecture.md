# Architecture
<!-- Limit: 6 pages -->

This document describes components and flows. It opens no decisions: every choice links to its ADR in `docs/decisions/`.

## Context

```mermaid
flowchart LR
  user([User app]) -->|place bet, read balance, withdraw| sys[Wallet and Settlement]
  pay[Payment provider] -->|deposit confirmations, at least once| sys
  sys -->|withdrawal requests| pay
  odds[Odds service] -->|price and suspension feed| sys
  results[Results provider] -->|results and corrections, at least once, out of order| sys
  sys -->|public events| teams[Notifications, Bonuses, Risk, Analytics, Regulatory]
  sys -->|5-year archive| audit[(Audit archive)]
```

## Containers

```mermaid
flowchart TB
  subgraph Edge
    api[API layer]
  end
  subgraph Services["Go services"]
    place[Placement service<br/>in-memory odds per selection]
    wallet[Wallet service<br/>deposits, withdrawals, balance reads]
    ingest[Results ingester]
    coord[Settlement coordinator]
    worker[Settlement workers]
    late[Late-bet consumer]
    tr[Event translator]
  end
  subgraph Data
    ddb[(DynamoDB table wallet<br/>+ GSI by_market)]
    cdc[[Kinesis CDC stream, 7 days]]
    q[[SQS settle queue + DLQ]]
    pub[[Kinesis public-events, 7 days]]
    s3[(S3 archive + exports)]
    ath[Athena: reconciliation, house balance]
  end
  api --> place & wallet
  oddsfeed[Odds feed] --> place
  resfeed[Results provider] --> ingest
  place -->|TransactWriteItems| ddb
  wallet -->|TransactWriteItems| ddb
  ingest -->|result item, market state| ddb
  ddb --> cdc
  cdc --> coord
  coord -->|query by_market| ddb
  coord -->|batches of ~100 bets| q
  q --> worker
  worker -->|TransactWriteItems| ddb
  cdc --> late
  late --> ddb
  cdc --> tr --> pub --> teams[Consuming teams]
  cdc -->|Firehose| s3
  s3 --> ath
```

| Component | Responsibility | ADR |
|---|---|---|
| Placement service | Validates odds against its in-memory copy of the feed, writes the stake debit, ledger transaction and bet atomically | ADR-002, ADR-004 |
| Wallet service | Idempotent deposits, withdrawals, balance reads | ADR-001, ADR-003 |
| Results ingester | Stores each result version, keeps the highest version on the market | ADR-003, ADR-006 |
| Settlement coordinator | Triggered by a new result through CDC, reads the market GSI shards, enqueues batches, marks the market `settled` at 0 open bets | ADR-005, ADR-006 |
| Settlement workers | One transaction per bet under the version guard, rate-capped | ADR-005, ADR-006 |
| Late-bet consumer | Settles any bet committed on an already resolved market | ADR-005 |
| Event translator | Turns ledger and market items into versioned public events | ADR-003, `data-and-events.md` |
| Reconciliation (Athena) | Daily house balance and zero-sum proof | ADR-001, `data-and-events.md` |

## Sequence: placement

```mermaid
sequenceDiagram
  participant C as Client
  participant P as Placement service
  participant D as DynamoDB
  C->>P: place(stake, selection, odds, odds_version, client_key)
  P->>P: odds check against in-memory feed (ADR-004)
  alt suspended, stale or worse odds
    P->>D: put rejection rej#client_key (TTL 24 h)
    P-->>C: rejected + current odds
  else accepted
    P->>D: TransactWriteItems: balance#currency (exists, available >= stake), tx place#user#key (not exists), bet (not exists)
    alt committed
      D-->>P: ok
      P-->>C: accepted (bet_id, accepted odds)
    else same client_key already committed
      D-->>P: condition failed on tx
      P->>D: read stored result for client_key
      P-->>C: same answer as the first request (ADR-003)
    else insufficient funds
      D-->>P: condition failed on balance
      P-->>C: rejected: insufficient funds, or currency_mismatch if the user has no balance in the bet's currency
    end
  end
```

## Sequence: settlement

```mermaid
sequenceDiagram
  participant R as Results provider
  participant I as Results ingester
  participant D as DynamoDB
  participant K as CDC stream
  participant Co as Coordinator
  participant Q as SQS
  participant W as Worker
  R->>I: result(market, version)
  I->>D: put result#version (not exists), update state (result_version < v)
  D-->>K: result item change
  K->>Co: new result for market
  loop each GSI shard
    Co->>D: query by_market shard
    Co->>Q: batches of ~100 bets (checks market version per batch)
  end
  Q->>W: batch
  loop each bet, token bucket ~8k/s
    W->>D: TransactWriteItems: balance#bet currency, tx settle#bet#v (not exists), bet (effective_version absent)
  end
  W->>Q: delete message
  Co->>D: after second GSI pass, 0 open bets: state = settled
  Note over Co: alarm if not settled 5 min after the result (ADR-005)
```

**How long a 500,000-bet market takes.** Settlement is capped at about 8,000 bets/s (ADR-005). At that cap, 95% is 475,000 / 8,000 ≈ 59.4 s, and 100% is 500,000 / 8,000 = 62.5 s. The 95% figure is at the edge of the 60 s target: it leaves about 0.6 s for what happens before workers settle at the cap (the coordinator reading the GSI shards and enqueueing, Lambda scale-up on SQS). Those overheads have no number in this design; the load test in [`operations.md`](operations.md#load-test-rollout-validation-not-submitted) measures settlement time to 95% and 100% and Lambda scale-up. The whole market at 62.5 s is inside the 5-minute limit; if placement is throttled after 95%, the minimal brake halves the cap for the last 5% only (ADR-005), and the last 25,000 bets at 4,000/s take 6.25 s.

## Failure case: a worker dies in the middle of a batch

```mermaid
sequenceDiagram
  participant Q as SQS
  participant W1 as Worker 1
  participant W2 as Worker 2
  participant D as DynamoDB
  Q->>W1: batch of 100 bets
  W1->>D: settle bets 1..40 (committed)
  Note over W1: crash before deleting the message
  Note over Q: visibility timeout expires, message visible again
  Q->>W2: same batch of 100 bets
  loop bets 1..40
    W2->>D: settle bet
    D-->>W2: cancelled: tx settle#bet#v exists, effective_version set
    Note over W2: already settled, skip (capacity is still consumed)
  end
  loop bets 41..100
    W2->>D: settle bet (committed)
  end
  W2->>Q: delete message
  Note over Q: after N failed receives the batch goes to the DLQ and pages on-call
```

No money moves twice: each bet's ledger ID and version guard make the second attempt a no-op (ADR-003, ADR-006). The cost is the wasted write units of the cancelled transactions, which the AWS docs say are still charged. With batches of 100, one crash wastes at most about 700 write units.

## Source of truth and rebuilding a balance

The source of truth for a balance is the append-only ledger, not the balance item, which is a projection written in the same transaction (ADR-001). To rebuild one user's balance in one currency, query `PK = user#<id>`, `SK begins_with tx#`, and sum the embedded postings of `user:available` and of `user:pending_stakes` in that currency. Check the sums against `available` and `pending_stakes` on `balance#<currency>`, and that the ledger `user_seq` values of that currency run without gaps up to the balance item's `user_seq`. The daily reconciliation makes the same comparison for every projection. Ledger items older than the hot window `H` leave the table only once confirmed in the archive, so for older history the same sum is replayed from S3: the Firehose archive (GZIP) of the Kinesis CDC records, and the table exports, queried with Athena. A balance at a past point is the same sum over the ledger transactions up to that point, ordered by `user_seq`.

## Code organization

```
src/
  cmd/                      one binary per service
    placement/  wallet/  results-ingester/  settlement-coordinator/
    settlement-worker/  late-bet-consumer/  event-translator/
  internal/
    ledger/                 postings, transaction IDs, zero-sum check
    wallet/                 balance item per currency, conditions, clawback path
    bet/                    bet item, version guard, outcome per result
    odds/                   in-memory feed, acceptance rule, scaled int64
    settlement/             coordinator and worker logic, rate cap
    events/                 envelope types, translators (schemas: specs/events/)
    store/dynamo/           TransactWriteItems builders, GSI queries
```

Domain packages (`ledger`, `wallet`, `bet`, `odds`, `settlement`) have no AWS imports. They define the ports (`bet.PlaceStore`, `bet.QuoteSource`, `settlement.Store`) and `store/dynamo` is the only adapter, so amount rules are unit-tested with test doubles and the concurrency tests run the same code against DynamoDB Local.

**Why this structure:** the risk is in the conditions that protect money, so they live in one adapter package that the integration tests attack, while the rules that compute amounts (odds, payout rounding, postings) are pure and fuzzed. One binary per service matches the deployment split in `operations.md` (Fargate for placement and wallet, Lambda for the rest) over the same packages.

## Patterns

Used:

| Pattern | Where | Why | Source |
|---|---|---|---|
| Double-entry, append-only ledger with a projected balance | `ledger`, every money write | Postings sum to zero, so "never lost or created" is checkable | ADR-001 |
| Conditional atomic write | One `TransactWriteItems` per placement and settlement | Two concurrent bets cannot spend the same balance | ADR-002 |
| Idempotency key as a deterministic ID | `place#`, `deposit#`, `settle#` inserted with `attribute_not_exists` | The duplicate guard commits with the money | ADR-003 |
| Transactional outbox by change data capture | Kinesis CDC on insert-only items, event translator | No dual write; the table layout stays private | ADR-003, P-10 |
| Optimistic concurrency | `user_seq`: read, conditional write, retry | Gapless order per (user, currency) | U-1, U-2 |
| Version guard, highest version wins | `effective_version` on the bet, `result_version` on the market | Duplicate, late and out-of-order results apply once | ADR-006 |
| Compensating transactions | Reversal plus new settlement | Records are never edited | ADR-006 |
| Competing consumers with a DLQ | Coordinator, SQS batches, workers | Crash-safe fan-out; the version guard is the checkpoint | ADR-005 |
| Write sharding | `by_market` key `market#<id>#<shard>` | No hot partition for a 500k-bet market | ADR-002 |
| Rate limiting | Fixed settlement cap | Settlement cannot starve placement | ADR-005 |
| Ports and adapters | Domain packages and `store/dynamo` | Above | - |

Considered and left out:

| Pattern | Why not | Source |
|---|---|---|
| Event sourcing | Snapshots, lagging projections and 5 years of schema evolution for 6 engineers | ADR-001 |
| Mutable balance with a single-entry journal | Cannot prove conservation of money | ADR-001 |
| Single writer per user over a partitioned queue | Makes placement asynchronous | ADR-002 |
| Separate idempotency store (Redis `SETNX`), queue dedupe windows | Checked before the write, not with it; windows of minutes | ADR-003 |
| Explicit outbox item | One more item and 2 write units per placement | ADR-003 |
| Dual write | Loses or invents events | ADR-003 |
| Consumers reading CDC directly | Leaks the table layout | P-10 |
| Workflow engine (Step Functions Distributed Map) | Another service and per-transition cost, no new correctness | ADR-005 |
| Adaptive brake (feedback control) | Little room inside 60 s; hard to debug on call | ADR-005 |
| Per-shard bet counters | 33% more write units per placement | ADR-005 |
| One adjustment entry per correction | Hard to audit across void, win and loss | ADR-006 |

## What we chose not to build or solve

| Item | Why |
|---|---|
| Code for the coordinator and fan-out, late-bet consumer, event translator, odds cache, rejection records, wallet service and results ingester | The slice proves the riskiest part, one bet placed and settled under concurrency. The rest is designed in the ADRs and listed for agents in [`specs/README.md`](../specs/README.md) |
| Load test | Rollout validation (P-07). DynamoDB Local does not prove contention, throttling or p99 |
| Multi-region | Global Tables double write cost and add conflicts to a single-writer ledger; the brief does not ask (`operations.md`) |
| Exact real-time house balance | About 4 more write units per posting; exact daily, approximate intraday (A-18) |
| Global event order | Order per (user, currency) and per market is assumed enough for consumers (A-11) |
| Parlays and bonus balances | Out of scope; the bet model and the ledger do not block them (A-01, A-04) |
| Currency conversion | No transaction crosses currencies; ordering would need revisiting (U-2) |
| Proof of completeness at resolution | Stream safety net and a second GSI pass instead; per-shard counters if Draftea needs it (ADR-005) |
| Business rules | Clawback and bad debt (A-02), in-play delay (A-16), odds freshness (A-17), minimum odds (A-19) belong to Draftea; the design takes them as configuration |
