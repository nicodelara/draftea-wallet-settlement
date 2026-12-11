# Event schemas

JSON Schema (draft 2020-12) for the public events, one file per event type and major version. CI would check every change for backward compatibility (not built).

**Written:** the envelope and one schema for every event in the catalog of [`docs/data-and-events.md`](../../docs/data-and-events.md#catalog), each validated against its examples. Guarantees (P-10: transport, partitioning, ordering, dedupe) and evolution rules are in [`docs/data-and-events.md`](../../docs/data-and-events.md#events).

## Conventions

- [`envelope.schema.json`](envelope.schema.json) is shared by every event. `currency` and `seq` are required on user events (their own schema requires them) and omitted on market events, whose schemas require a `market#` partition and an `event_id` ending in their own type: `result#<market>#<version>#<type>` (U-4).
- Money is an `int64` in centavos, never a float. Odds are an `int64` scaled by 10^4 (ADR-004). `currency` and `seq` live in the envelope, not in the payload.
- Within a major version only optional fields are added, and consumers ignore unknown fields, so payloads allow additional properties.

## Events

| Event | Partition | Schema |
|---|---|---|
| `deposit.credited` | user | [`deposit.credited.v1.schema.json`](deposit.credited.v1.schema.json) |
| `deposit.reversed` | user | [`deposit.reversed.v1.schema.json`](deposit.reversed.v1.schema.json) |
| `withdrawal.requested` | user | [`withdrawal.requested.v1.schema.json`](withdrawal.requested.v1.schema.json) |
| `withdrawal.completed` | user | [`withdrawal.completed.v1.schema.json`](withdrawal.completed.v1.schema.json) |
| `withdrawal.released` | user | [`withdrawal.released.v1.schema.json`](withdrawal.released.v1.schema.json) |
| `bet.placed` | user | [`bet.placed.v1.schema.json`](bet.placed.v1.schema.json) |
| `bet.settled` | user | [`bet.settled.v1.schema.json`](bet.settled.v1.schema.json) |
| `bet.settlement_corrected` | user | [`bet.settlement_corrected.v1.schema.json`](bet.settlement_corrected.v1.schema.json) |
| `balance.went_negative` | user | [`balance.went_negative.v1.schema.json`](balance.went_negative.v1.schema.json) |
| `market.result_received` | market | [`market.result_received.v1.schema.json`](market.result_received.v1.schema.json) |
| `market.result_corrected` | market | [`market.result_corrected.v1.schema.json`](market.result_corrected.v1.schema.json) |
| `market.settled` | market | [`market.settled.v1.schema.json`](market.settled.v1.schema.json) |
