# Data and Events
<!-- Limit: 5 pages -->

## Stores and why

| Store | Holds | Why |
|---|---|---|
| DynamoDB, one table (`wallet`) | Balances, ledger transactions, bets, market results | Atomic placement with a balance condition (ADR-002), horizontal scale, no failover to operate |
| Kinesis Data Streams for DynamoDB (CDC) | Every committed item change, 7 days | The outbox (ADR-003) |
| Kinesis stream `public-events` | Versioned public events, 7 days | Transport to the consuming teams |
| S3 via Firehose, plus S3 table exports | Long-term archive, 5 years | Audit, replay beyond 7 days, Athena queries, house balance |

## Items and keys

| Item | PK | SK | Main attributes | Written by |
|---|---|---|---|---|
| Balance (one per user and currency) | `user#<id>` | `balance#<currency>` (today `balance#MXN`) | `available`, `pending_stakes`, `user_seq` (the counter of this item only), `currency` (equals the key suffix) | Every money movement in that currency, in the same transaction |
| Ledger transaction | `user#<id>` | `tx#<tx_id>` | `user_seq` (from the balance of its currency), `currency`, `type`, embedded postings (account, currency, amount in centavos), `created_at`; for a placement, `bet_id` and `request_hash`; for a re-settlement, `supersedes_tx` and the previous outcome and payout | Insert-only, `attribute_not_exists` (ADR-003) |
| Bet | `bet#<id>` | `bet` | `user_id`, `market_id`, `gsi_pk`, selection, `currency`, stake, accepted odds and version, `status`, `outcome`, `payout`, `effective_version` | Placement, settlement, re-settlement |
| Market result | `market#<id>` | `result#<version>` | Outcome per selection, received payload hash | Insert-only per version (ADR-003) |
| Market state | `market#<id>` | `state` | `result_version` (highest seen), `status` (`open`, `suspended`, `resolved`, `settled`) | Conditional `result_version < :v` (ADR-006) |
| Placement rejection | `user#<id>` | `rej#<client_key>` | Request hash, reason, current odds; TTL 24 hours | Rejected placements (ADR-003) |

**Currency (A-09, decided 2026-12-10).** The currency is part of the balance key, so a second currency is a new item, not a migration. A bet stores the currency it was placed in. Placement and settlement address `balance#<bet currency>` only: a placement in a currency the user has no balance item for is rejected (`currency_mismatch`), and settlement credits the currency stored on the bet. Every posting carries its currency, and a transaction sums to zero per currency. House accounts are per currency because their postings carry it.

Transaction IDs: `place#<user>#<client_key>`, `deposit#<provider_id>`, `settle#<bet>#<version>`, `reverse#<bet>#<version>`, plus withdrawal IDs derived the same way. House accounts (`house:revenue`, `house:payouts`) exist only as postings inside ledger transactions, so there is no hot house item (ADR-001).

### Idempotency rules

Each ID is written with `attribute_not_exists` in the same transaction that moves the money (ADR-003).

| Input | Transaction ID | Extra rule |
|---|---|---|
| Placement | `place#<user_id>#<client_key>` | Key is mandatory. A request hash is stored, and the same key with another payload returns an error. Rejections are stored with a 24-hour TTL, so the same key always gets the same answer and a retry never ends up accepted at different odds. |
| Deposit | `deposit#<provider_confirmation_id>` | The same provider ID with another amount is not credited and raises an alert. Chargebacks are compensating entries. |
| Result | `result#<market_id>#<version>` | The same version with different content raises an alert and is never silently discarded. |
| Settlement | `settle#<bet_id>#<result_version>` | In the same transaction the bet item is updated under a version condition: a first settlement requires the bet's `effective_version` to be absent, and a re-settlement requires it to equal the previous version, which must be lower (ADR-006). This is a second, independent guard against double payment, and it also allows a correction to re-settle the bet. A re-settlement adds `reverse#<bet_id>#<previous_version>`. |

### Market GSI (`by_market`)

- `gsi_pk = market#<id>#<shard>`, with the shard derived from a hash of the bet ID; sort key `bet#<id>`.
- **It holds every bet, open and settled.** A correction needs the settled ones (P-16). On first resolution all bets are open, so nothing is wasted.
- Projection `INCLUDE`: `user_id`, `currency`, selection, stake, accepted odds, `status`, `outcome`, `effective_version` (`currency` and `outcome` are two more small attributes; the size estimate below is to verify). A settlement worker computes the outcome from the index entry and writes directly, which saves one `GetItem` per bet (500k reads per big market).
- Index entries are about 100 to 200 bytes including the 100 bytes of overhead per index item. A full pass over a 500k-bet market is about 50 to 100 MB, which is about 6k to 12k read units at eventually consistent cost. That makes the 5-minute "0 open bets" pass from ADR-005 cheap.
- Rejected alternatives: status in the sort key makes every settlement delete and re-insert the index entry; a second, sparse open-bets index adds a write to every placement during the burst.

### Write cost, corrected with the GSI (verified in the AWS docs)

The AWS docs say that index updates consume write units from the index, separately from the base table. Putting a new item into the index costs one write. Updating only projected attributes costs one write. Changing an indexed key costs two. Entries are counted up to 1 KB each. A transactional write costs 2 units per table item (prepare and commit). The docs do not say that the index write inside a transaction is doubled, so we count 1 and measure it with `ReturnConsumedCapacity` in the load test (P-18).

| Operation | Items | Write units |
|---|---|---|
| Placement | balance, ledger transaction, bet (3 x 2) + bet into the GSI (1) | **7** |
| Settlement | balance, ledger transaction, bet (3 x 2) + projected `status` and `effective_version` change (1) | **7** |
| Re-settlement | balance, reversal, new settlement, bet (4 x 2) + GSI (1) | **9** |

At the 12k/s burst that is about **84k WRU/s** for placement. Settlement at 7.9k/s adds about **55k WRU/s**, so the combined worst case is about **140k WRU/s**. The GSI needs its own pre-warmed write capacity: if the index cannot keep up, the AWS docs say writes to the base table are throttled (P-06).

## Access patterns

| Pattern | Rate | How |
|---|---|---|
| Place a bet | up to 12k/s | `TransactWriteItems`: balance `balance#<bet currency>` (condition `attribute_exists` and `available >= stake`), ledger transaction (`attribute_not_exists`), bet (`attribute_not_exists`) |
| Read the balance | 80k/s sustained, 240k/s burst | `GetItem` on the balance item of one currency; strongly consistent at placement, eventually consistent for display (A-08) |
| Settle a market | 7.9k bets/s | Query `by_market` per shard, then one transaction per bet (ADR-005) |
| Re-settle after a correction | rare | Query `by_market`, re-settle only the bets whose outcome changed (ADR-006) |
| User statement | low | Query `PK = user#<id>`, `SK begins_with tx#` |
| Credit a deposit, request a withdrawal | low | Transaction on balance plus ledger transaction, ID from the provider or the request |
| Audit, house balance, reconciliation | daily | Athena over S3 exports and the Firehose archive |

## Consistency model

- **Strong and atomic** inside one `TransactWriteItems`: a user's balance, the ledger transaction and the bet change together or not at all.
- **Eventually consistent:** the market GSI, the CDC stream and everything downstream. The AWS docs warn that stream records of one transaction can arrive at different times and be interleaved with other transactions. Because of that, every public event is derived from a single ledger item. For example, `bet.settlement_corrected` comes from the `settle#<bet>#<v>` item, which carries `supersedes_tx` and the previous outcome and payout. No event depends on joining two records.
- **Displayed balance** can lag up to about 1 second (A-08). The balance used at placement is read with a strongly consistent read that picks the error, and the transaction's condition protects it (ADR-003, U-1).

## House balance (P-03)

- **Official, daily:** an Athena job over the S3 export sums postings per house account. It also proves the global invariant: all postings sum to zero per currency, and every user's projected balance equals the sum of their postings. A mismatch pages on-call.
- **Indicative, intraday:** a stream consumer aggregates house postings per minute for risk and finance dashboards. Kinesis can duplicate records, so this number is labelled approximate.
- Not done: an exact real-time house balance, which would cost about 4 more write units per posting. Question for Draftea (A-18): does anyone need exact house exposure in real time?

## Events

### Transport and guarantees (P-10)

A translator reads the CDC stream and publishes versioned public events to the `public-events` Kinesis stream. Each consuming team (notifications, bonuses, risk, analytics, regulatory) reads with enhanced fan-out (up to 20 consumers per stream). Consumers never read the CDC stream, so the table layout can change without breaking them.

| Guarantee | User events | Market events |
|---|---|---|
| Partition key | `user_id` | `market_id` |
| Order | Per user and currency, by `user_seq` (U-2) | Per market, by `result_version` |
| Delivery | At least once | At least once |
| Dedupe | `event_id` (the ledger transaction ID) | `event_id` (`result#<market>#<version>`) |
| Gap detection | A missing `user_seq` within a (user, currency) means wait, or ask for a replay | A missing version is normal: the provider may skip versions |
| Retention | 7 days in Kinesis, 5 years in S3 for replay | Same |

There is no global order, no order between partitions, and no order between a user's currencies: each currency has its own `user_seq` (U-2), and both currencies share the user's partition only for locality. A consumer must key on `(user_id, currency)` before it orders or detects gaps. A consumer can see `bet.settled` before `market.result_received` for the same market and must not depend on that order.

### Catalog

| Event | Partition | Source item | Key fields |
|---|---|---|---|
| `deposit.credited` | user | ledger `deposit#` | amount, currency, provider ID, `user_seq` |
| `deposit.reversed` | user | ledger reversal | amount, original deposit, reason |
| `withdrawal.requested`, `.completed`, `.released` | user | ledger withdrawal transactions | withdrawal ID, amount, state (A-05) |
| `bet.placed` | user | ledger `place#` | bet ID, market, selection, stake, currency, accepted odds and version |
| `bet.settled` | user | ledger `settle#` | outcome (`won`, `lost`, `void`), payout, currency, result version |
| `bet.settlement_corrected` | user | ledger `settle#` with `supersedes_tx` | previous and new outcome and payout, reversal and new transaction IDs |
| `balance.went_negative` | user | ledger clawback leaving `available < 0` | balance, cause transaction |
| `market.result_received` | market | `result#<version>` | version, outcome per selection |
| `market.result_corrected` | market | `result#<version>` above an earlier one | previous and new version, affected bet count |
| `market.settled` | market | market `state` to `settled` | result version, settled bet count |

Placement rejections are not published. They are idempotency records, not money movements.

### Schema evolution

- **Envelope** on every event, in JSON:

```json
{
  "event_id": "settle#b_123#3",
  "event_type": "bet.settled",
  "schema_version": "1.2",
  "partition": "user#u_42",
  "currency": "MXN",
  "seq": 1187,
  "occurred_at": "2026-12-10T03:00:00Z",
  "payload": { "...": "..." }
}
```

- Schemas live in [`specs/events/`](../specs/events/README.md) (envelope and principal money events written; market and correction schemas listed in the README until written). CI checks every change for backward compatibility.
- **Within a major version only optional fields are added.** Consumers ignore unknown fields.
- **A breaking change is a new major version** (`bet.settled` v2) published in parallel with v1 during a deprecation window agreed with the consuming teams. Then v1 is retired.
- **Events are never edited.** Corrections are new events (ADR-006), and the archive keeps every version for 5 years.
