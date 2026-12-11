# ADR-003: Idempotency through ledger transaction IDs, outbox through Kinesis

**Status:** Accepted. The settlement guard was amended by ADR-006.

## Context

Four inputs can repeat: client placement retries, duplicate deposit confirmations, duplicate results (at-least-once), and settlement reprocessed after a crash. Downstream teams need every committed movement with no lost or phantom events; regulators need 5 years of history.

## Options considered

| Concern | Options |
|---|---|
| Idempotency | (1) Ledger transaction ID derived from the idempotency key, guarded with `attribute_not_exists` in the same `TransactWriteItems`; (2) separate store such as Redis `SETNX` checked before writing; (3) queue-level dedupe (SQS FIFO, 5-minute window) or DynamoDB `ClientRequestToken` (about 10 minutes) |
| Outbox | (1) Change data capture on insert-only ledger items plus a translator to public events; (2) explicit outbox item in the same transaction; (3) dual write to the database and the broker |
| CDC stream | (1) DynamoDB Streams: 24 h retention, 2 consumers per shard, ordered per item, no duplicates; (2) Kinesis Data Streams for DynamoDB: up to 1 year retention, 5 consumers per shard (20 with enhanced fan-out), possible reordering and duplicates, native Firehose to S3 |

## Decision

- **Idempotency is part of the money write.** Ledger transaction IDs are deterministic (`place#<user>#<client_key>`, `settle#<bet>#<result_version>`) and written with `attribute_not_exists` in the same `TransactWriteItems` that moves the money. Settlement adds the per-bet `effective_version` condition (ADR-006). Rules per input: [`docs/data-and-events.md`](../data-and-events.md#idempotency-rules).
- **The outbox is change data capture on the insert-only ledger:** Kinesis Data Streams for DynamoDB (7 days), a translator publishing versioned public events, Firehose to S3. Consumers deduplicate by transaction ID.
- **`user_seq` is optimistic (U-1).** Each balance write reads the balance strongly, conditions on `user_seq = :read` and sets `:read + 1` on the balance and ledger items; conflicts retry, bounded ([`specs/tasks/01-place-bet.md`](../../specs/tasks/01-place-bet.md)).
- **Order is per `(user_id, currency, user_seq)` (U-2):** gapless per balance item, none across currencies. Consumers ignore `ApproximateCreationDateTime` ([`docs/data-and-events.md`](../data-and-events.md#transport-and-guarantees-p-10)).
- **Replay is detected only where it matters (U-3):** the idempotency item is read only when a placement is about to be rejected.

## What we give up

- Consumers must tolerate duplicates and reordering.
- Public event schemas depend on a translator tied to the table design.
- Kinesis cost on top of DynamoDB (not priced in `docs/operations.md`).
- Rejection records cost a write; after 24 hours a retried key is evaluated again.
- No order between a user's currencies (U-2); currency conversion would need this revisited.
- The replay lookup (U-3) costs one read on the rejection path and relies on per-item cancellation reasons (seen in DynamoDB Local; verify on the service).
- Optimistic `user_seq` (U-1) adds one strongly consistent read per balance write (about 12k read units/s at the burst, plus 7.9k/s for settlement) and a round trip in placement p99. Retries only follow concurrent writes by the same user.

## What would make us change our mind

Consumers that cannot tolerate duplicates or reordering, or Kinesis cost at real volume that clearly exceeds an explicit outbox table read through DynamoDB Streams.
