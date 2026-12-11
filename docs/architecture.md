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

Domain packages (`ledger`, `wallet`, `bet`, `odds`) have no AWS imports, so concurrency and duplicate tests run against an in-memory store and against DynamoDB Local.
