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

- **Idempotency is part of the money write.** Every ledger transaction ID is deterministic (for example `place#<user>#<client_key>`, `settle#<bet>#<result_version>`) and written with `attribute_not_exists` in the same `TransactWriteItems` that moves the money. Settlement adds the per-bet `effective_version` condition (ADR-006) as a second, independent guard. Per-input rules: [`docs/data-and-events.md`](../data-and-events.md#idempotency-rules).
- **The outbox is change data capture on the insert-only ledger.** Kinesis Data Streams for DynamoDB keeps 7 days; a translator publishes versioned public events; Firehose archives to S3. Consumers deduplicate by transaction ID.
- **`user_seq` is assigned optimistically (U-1, decided 2026-12-10).** Every balance write reads the balance item strongly consistently, conditions on `user_seq = :read`, and sets `:read + 1` on the balance and on the transaction's ledger items. A condition failure retries the loop a bounded number of times.
- **Order is guaranteed per `(user_id, currency, user_seq)` (U-2).** One sequence per balance item, gapless; no order between a user's currencies. Consumers do not use `ApproximateCreationDateTime`.
- **A replay is detected only where it can matter (U-3):** the idempotency item is read only when a placement is about to be rejected, or when the cancellation reason shows the ledger item already exists.

Loop and replay steps: [`specs/tasks/01-place-bet.md`](../../specs/tasks/01-place-bet.md). Consumer ordering: [`docs/data-and-events.md`](../data-and-events.md#transport-and-guarantees-p-10).

## What we give up

- Consumers must tolerate duplicates and reordering, both documented Kinesis behaviours.
- Public event schemas depend on a translator that must change with the table design.
- Kinesis cost on top of DynamoDB; formula in `docs/operations.md`.
- Rejection records cost a write; after 24 hours a retried key is evaluated again.
- No order between a user's currencies (U-2); a future currency-conversion transaction would need this revisited.
- The replay lookup (U-3) costs one read on the rejection path only and relies on per-item cancellation reasons (returned by DynamoDB Local; to verify on the service).
- Optimistic `user_seq` (U-1) adds one strongly consistent read per balance write (about 12k read units/s at the placement burst plus 7.9k/s for settlement) and one round trip inside the placement p99. Retries happen only when the same user writes concurrently, which already conflicts in DynamoDB.

## What would make us change our mind

Consumers that cannot tolerate duplicates or reordering, or Kinesis cost at real volume that clearly exceeds an explicit outbox table read through DynamoDB Streams.
