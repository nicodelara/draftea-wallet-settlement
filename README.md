# Draftea Senior Backend Challenge: Wallet and Bet Settlement

## The problem

A sports-betting wallet on AWS in Go, for a team of 6 with on-call. Placement bursts reach 12,000 bets/s, with p99 under 400 ms and 99.95% availability. After a market resolves, 95% of up to 500,000 open bets must settle within 60 s and all within 5 minutes. Money must never be lost, created or paid twice, even with late, duplicate, out-of-order or corrected results.

## Architecture at a glance

DynamoDB holds the ledger, balances and bets in one table with a sharded `by_market` GSI. Placement runs on Fargate; settlement fans out through SQS to Lambda workers. Kinesis change data capture is the outbox, and Firehose archives to S3. See [`docs/architecture.md`](docs/architecture.md), [`docs/data-and-events.md`](docs/data-and-events.md) and [`docs/operations.md`](docs/operations.md).

## Key decisions

Full options and weak points: [`ai/decision-log.md`](ai/decision-log.md).

- [ADR-001](docs/decisions/ADR-001-ledger-source-of-truth.md): double-entry append-only ledger; balance projected in the same transaction; `int64` centavos; currency in the balance key.
- [ADR-002](docs/decisions/ADR-002-dynamodb-atomic-placement.md): one `TransactWriteItems` with a balance condition; pre-warmed capacity is a permanent floor.
- [ADR-003](docs/decisions/ADR-003-idempotency-and-outbox.md): deterministic ledger IDs as the idempotency guard; Kinesis CDC as the outbox; optimistic `user_seq`, ordered per (user, currency).
- [ADR-004](docs/decisions/ADR-004-odds-policy.md): accept equal or better odds; fail closed on stale odds; odds as `int64` x10^4.
- [ADR-005](docs/decisions/ADR-005-settlement-fan-out.md): coordinator, SQS and workers under a fixed rate cap; stream safety net.
- [ADR-006](docs/decisions/ADR-006-corrections-and-resettlement.md): per-bet `effective_version` guard; correction is reversal plus new settlement; negative balance as debt.

## How to run

```sh
cd src
make test               # unit tests with -race, no Docker
make dynamodb-up        # docker compose: amazon/dynamodb-local on :8000
make test-integration   # needs DYNAMODB_ENDPOINT (default http://localhost:8000)
make test-stress        # integration tests, -race -count=3
```

## What is tested

31 tests: 10 unit (one fuzz) and 21 against DynamoDB Local. They try to break the design: 50 concurrent bets on one balance never overdraw; a replayed idempotency key returns the original bet; a version race (older worker writes after a newer one) pays once; clawback is the only path that may go negative; `user_seq` is gapless per (user, currency). Every integration test ends with a ledger invariant check. See [`src/README.md`](src/README.md) and [`ai/notes.md`](ai/notes.md).

## Known limits and open questions

- DynamoDB Local does not prove contention or throttling; the load test in [`docs/operations.md`](docs/operations.md) is not yet run.
- Not implemented: fan-out, late-bet consumer, event translator, odds cache, wallet service ([`specs/README.md`](specs/README.md)).
- Unverified: GSI write cost inside a transaction (P-18), Lambda scale-up on SQS.
- Questions for Draftea ([`docs/assumptions.md`](docs/assumptions.md)): clawback policy (A-02), odds freshness (A-17), minimum odds (A-19), currencies and data residency (A-09).

## Repository layout

- `docs/`: design documents; `docs/decisions/`: ADR-001 to ADR-006
- `specs/`: guardrails and task specs; `src/`: the Go slice
- `ai/`: decision log, notes on AI use, transcripts
