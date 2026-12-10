# Draftea Senior Backend Challenge: Wallet and Bet Settlement
<!-- Limit: 1 page -->

## The problem

A sports-betting wallet on AWS, built in Go by a team of 6 with on-call. Placement takes bursts of up to 12,000 bets/s for about 60 s after a goal, with p99 under 400 ms and 99.95% availability. When a market resolves, 95% of up to 500,000 open bets must settle within 60 s and all within 5 minutes, while the burst may still be running. Money must never be lost, created or paid twice, even when results arrive late, twice, out of order or corrected. A second currency is expected within 12 months, and ledger history is kept for 5 years.

## Architecture at a glance

DynamoDB holds the ledger, balances and bets in one table with a sharded `by_market` GSI. Placement runs on Fargate and settlement fans out through SQS to Lambda workers. Kinesis change data capture is the outbox, and Firehose archives to S3 for audit. Diagrams and sequences: [`docs/architecture.md`](docs/architecture.md). Data model and events: [`docs/data-and-events.md`](docs/data-and-events.md). Compute, SLO, cost formula, load test and alarms: [`docs/operations.md`](docs/operations.md).

## Key decisions

Full reasoning, options and weak points are in [`ai/decision-log.md`](ai/decision-log.md).

- [ADR-001](docs/decisions/ADR-001-ledger-source-of-truth.md): double-entry append-only ledger; the balance is projected in the same transaction; `int64` centavos; the currency is part of the balance key.
- [ADR-002](docs/decisions/ADR-002-dynamodb-atomic-placement.md): one `TransactWriteItems` with a balance condition; pre-warmed capacity is a permanent floor.
- [ADR-003](docs/decisions/ADR-003-idempotency-and-outbox.md): deterministic ledger IDs as the idempotency guard; Kinesis CDC as the outbox; optimistic `user_seq`, ordered per (user, currency).
- [ADR-004](docs/decisions/ADR-004-odds-policy.md): accept equal or better odds, fail closed on stale odds, odds as `int64` x10^4, payouts rounded down.
- [ADR-005](docs/decisions/ADR-005-settlement-fan-out.md): coordinator, SQS and worker pool under a fixed rate cap; stream safety net for bets in flight.
- [ADR-006](docs/decisions/ADR-006-corrections-and-resettlement.md): a per-bet `effective_version` guard; correction is reversal plus new settlement; negative balance as debt.

## How to run

```sh
cd src
make test               # unit tests with -race; no Docker needed
make dynamodb-up        # docker compose: amazon/dynamodb-local on :8000
make test-integration   # DYNAMODB_ENDPOINT defaults to http://localhost:8000
make test-stress        # integration tests with -race -count=3
```

Integration tests skip themselves when `DYNAMODB_ENDPOINT` is unset. More in [`src/README.md`](src/README.md).

## What is tested

The Go slice (placement and settlement of one bet) has 31 tests: 10 unit (including a fuzz test of the payout) and 21 against DynamoDB Local. They try to break the design: 50 concurrent bets on one balance never overdraw; the same idempotency key replays the original bet; a currency mismatch writes nothing; a deterministic version race (an older worker writes after a newer one) pays once; a shuffled mixed-version stress test; clawback is the only path that may go negative; `user_seq` is gapless per (user, currency). Every integration test ends with a ledger invariant check. We also broke the conditions on purpose (mutation checks) and confirmed that tests fail; see [`src/README.md`](src/README.md) and [`ai/notes.md`](ai/notes.md). Specs written before the code are in [`specs/`](specs/).

## Known limits and open questions

- **DynamoDB Local does not prove contention or throttling.** Those belong to the load test described in [`docs/operations.md`](docs/operations.md), which has not been run.
- **Not implemented:** coordinator and fan-out, late-bet consumer, event translator, odds cache, wallet service, rejection records. See [`specs/README.md`](specs/README.md).
- **Unverified numbers:** whether the GSI write inside a transaction counts once or twice (P-18), and Lambda scale-up on SQS. The cost model is a formula; daily volume is unknown (A-10).
- **Open questions for Draftea** are in [`docs/assumptions.md`](docs/assumptions.md): correction and clawback policy (A-02), odds freshness (A-17), minimum odds (A-19), how 99.95% is measured (A-10), and currencies and data residency (A-09).

## Repository layout

- `docs/`: architecture, data and events, operations, assumptions; `docs/decisions/`: ADR-001 to ADR-006
- `specs/`: guardrails and task specs an AI agent can implement from
- `src/`: the Go slice, its Makefile and docker-compose
- `ai/decision-log.md`: every decision with options, recommendation and weakest point
- `ai/notes.md`: how AI was used; `ai/transcripts/`: the full conversation
