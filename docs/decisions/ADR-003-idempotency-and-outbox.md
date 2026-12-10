# ADR-003: Idempotency through ledger transaction IDs, outbox through Kinesis

**Status:** Accepted. The settlement guard was amended by ADR-006.

## Context

Four inputs can repeat: client retries of a placement, duplicate deposit confirmations from the payment provider, duplicate results (delivered at-least-once), and reprocessing of a bet's settlement after a crash. Money must never be paid twice. Downstream teams need every committed money movement, with no lost or phantom events. Regulatory reporting must be able to re-read 5 years of history.

## Options considered

| Concern | Options |
|---|---|
| Idempotency | (1) Ledger transaction ID derived from the idempotency key, guarded with `attribute_not_exists` in the same `TransactWriteItems`; (2) separate store such as Redis `SETNX` checked before writing; (3) queue-level dedupe (SQS FIFO, 5-minute window) or DynamoDB `ClientRequestToken` (about 10 minutes) |
| Outbox | (1) Change data capture on insert-only ledger items plus a translator to public events; (2) explicit outbox item in the same transaction; (3) dual write to the database and the broker |
| CDC stream | (1) DynamoDB Streams: 24 h retention, 2 consumers per shard, ordered per item, no duplicates; (2) Kinesis Data Streams for DynamoDB: up to 1 year retention, 5 consumers per shard (20 with enhanced fan-out), possible reordering and duplicates, native Firehose to S3 |

## Decision

**Idempotency is part of the money write.** The ledger transaction ID is deterministic and is written with `attribute_not_exists` inside the same transaction that moves the money:

| Input | Transaction ID | Extra rule |
|---|---|---|
| Placement | `place#<user_id>#<client_key>` | Key is mandatory. A request hash is stored, and the same key with another payload returns an error. Rejections are stored with a 24-hour TTL, so the same key always gets the same answer and a retry never ends up accepted at different odds. |
| Deposit | `deposit#<provider_confirmation_id>` | The same provider ID with another amount is not credited and raises an alert. Chargebacks are compensating entries. |
| Result | `result#<market_id>#<version>` | The same version with different content raises an alert and is never silently discarded. |
| Settlement | `settle#<bet_id>#<result_version>` | In the same transaction the bet item is updated under a version condition: a first settlement requires the bet's `effective_version` to be absent, and a re-settlement requires it to equal the previous version, which must be lower (ADR-006). This is a second, independent guard against double payment, and it also allows a correction to re-settle the bet. A re-settlement adds `reverse#<bet_id>#<previous_version>`. |

**The outbox is change data capture on the ledger.** Ledger items are insert-only, so every committed item is already a domain fact. Kinesis Data Streams for DynamoDB is used with 7-day retention, which is enough to recover a consumer that was down. A translator publishes versioned public events, and Firehose archives the stream to S3 for the long term. Consumers order events per user and currency with `user_seq`, which is incremented on the balance item of that currency in every transaction (U-2). They do not use `ApproximateCreationDateTime`, and they deduplicate by transaction ID.

**`user_seq` is assigned optimistically (U-1, decided 2026-12-10).** DynamoDB cannot return an incremented value inside a transaction, so every write that touches a user's balance reads the balance item with a strongly consistent read, writes with the extra condition `user_seq = :read`, and sets `user_seq = :read + 1` on the balance and the same value on the ledger item or items of that transaction. On a condition failure the whole read-check-write loop is retried, a bounded number of times, then a retryable error is returned. The read also picks the error to return (`currency_mismatch`, `insufficient_funds`); the condition is what protects correctness.

**The ordering guarantee is per `(user_id, currency, user_seq)` (U-2, decided 2026-12-10).** `user_seq` lives on the balance item, and there is one balance item per user and currency (A-09), so each currency has its own sequence, each gapless and unique. `user_id` stays the stream partition key, so both currencies of a user share a shard, but no order is promised between currencies. Balances in different currencies are independent and no atomic transaction crosses them. Every ledger item carries a `currency` attribute so the translator can key on it.

**A replay is detected only where it can matter (U-3, decided 2026-12-10).** The idempotency item `tx#place#<user>#<key>` is not read on the success path. It is looked up when a placement is about to be rejected (odds, funds, currency), because an earlier attempt with the same key may have spent the funds or the odds may have moved; and after a failed write, the per-item cancellation reasons say whether the ledger item itself failed its `attribute_not_exists`, which means the key is already committed. There is no generic re-read after a cancellation: any other failure goes back to the optimistic loop, whose fresh balance read picks the error.

## What we give up

- Consumers must tolerate duplicates and reordering. Both are documented Kinesis behaviours.
- Public event schemas depend on a translator that must change with the table design.
- Kinesis cost on top of DynamoDB (shards, change data capture units). The formula is in `docs/operations.md`.
- Rejection records cost a write. After 24 hours, a retried key is evaluated again.
- No order between a user's currencies (U-2). A future currency-conversion transaction would touch two balances with two sequences, and this guarantee would need revisiting.
- The replay lookup (U-3) costs one extra read on the rejection path only, and relies on per-item cancellation reasons (returned by DynamoDB Local; to verify on the service).
- Optimistic `user_seq` (U-1) adds one strongly consistent read per balance write: about 12k read units/s at the placement burst (1 unit per read of an item up to 4 KB), plus about 7.9k/s for settlement, and one read round trip inside the placement p99. Retries happen only when the same user writes concurrently, which already conflicts in DynamoDB (`TransactionConflict` on the same item).

## Why not the others

- **A separate idempotency store** is not atomic with the money write. A crash, failover or eviction between check and write allows double payment.
- **Queue or token windows** of minutes are too short for provider resends hours later and for corrections.
- **An explicit outbox item** adds 2 write units per placement (+33%) and would still be read through a stream.
- **Dual write** loses or invents events on partial failure.
- **DynamoDB Streams** allows only 2 consumers per shard (translator plus archiver already use both) and keeps 24 hours.
- **No stream covers 5 years.** Regulatory re-reads come from the ledger and its S3 archive, not from stream retention.

## What would make us change our mind

Consumers that cannot tolerate duplicates or reordering, or Kinesis cost at real volume that clearly exceeds an explicit outbox table read through DynamoDB Streams.
