# Specs

Specs and prompts for an AI agent to implement this design: task breakdown, acceptance criteria, rules and guardrails. The slice they cover is the riskiest part of the design: placing a bet and settling it under concurrency, with tests that try to break the invariants.

## How to hand them to an agent

1. Give the agent `guardrails.md` first. Its rules apply to every task and override convenience.
2. Give it one task at a time, in order, together with the ADRs the task links.
3. A task is done only when every test named in its acceptance criteria exists and passes. The agent must not weaken or delete a test to make it pass.
4. The human runs the tests himself (`make test`, `make test-integration`) and reads the failures. The agent's report is not evidence.

The Go module lives in `src/` (`go.mod` there). The layout follows `docs/architecture.md`: `cmd/`, `internal/ledger|wallet|bet|odds|settlement|store/dynamo`.

## Index

| File | Content |
|---|---|
| [`guardrails.md`](guardrails.md) | Rules for every task, each with its reason and ADR |
| [`tasks/01-place-bet.md`](tasks/01-place-bet.md) | Atomic placement, odds rule, idempotency, currency check, and the DynamoDB Local test harness |
| [`tasks/02-settle-bet.md`](tasks/02-settle-bet.md) | Settlement of one bet under the version guard, re-settlement, clawback |
| [`events/README.md`](events/README.md) | Public event list, the JSON Schema envelope and one schema per event |

## Not specified yet

One line each; none is needed by the slice. Why they are not built: [`docs/architecture.md`](../docs/architecture.md#what-we-chose-not-to-build-or-solve).

- Settlement coordinator and fan-out (GSI shard reads, SQS batches, DLQ, `settled` at 0 open bets): ADR-005.
- Late-bet consumer (settles bets committed on an already resolved market): ADR-005.
- Event translator (CDC to versioned public events): ADR-003, `docs/data-and-events.md`. JSON Schemas for every public event are in [`events/`](events/README.md).
- Odds cache (feed subscription, per-node in-memory quotes): ADR-004. The slice only defines the acceptance rule and a `QuoteSource` interface.
- Placement rejection records (`rej#<client_key>`, 24-hour TTL): ADR-003. The slice does not write them.
- Wallet service (deposits, withdrawals) and results ingester: ADR-001, ADR-003, ADR-006. The slice only seeds accounts for tests.
