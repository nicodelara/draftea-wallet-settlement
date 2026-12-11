# Event schemas

JSON Schema files for the public events will live here, one per event type and major version. CI checks every change for backward compatibility. The schemas are not written yet (P-10).

Envelope, partitioning, ordering and evolution rules: [`docs/data-and-events.md`](../../docs/data-and-events.md#events).

| Event | Partition |
|---|---|
| `deposit.credited` | user |
| `deposit.reversed` | user |
| `withdrawal.requested` | user |
| `withdrawal.completed` | user |
| `withdrawal.released` | user |
| `bet.placed` | user |
| `bet.settled` | user |
| `bet.settlement_corrected` | user |
| `balance.went_negative` | user |
| `market.result_received` | market |
| `market.result_corrected` | market |
| `market.settled` | market |
