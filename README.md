# Draftea Senior Backend Challenge: Wallet and Bet Settlement

## The problem

A sports-betting wallet on AWS in Go, for a team of 6. Placement bursts reach 12,000 bets/s (p99 under 400 ms, 99.95% availability); 95% of up to 500,000 open bets must settle within 60 s, all within 5 minutes. Money must never be lost, created or paid twice, even with late, duplicate, out-of-order or corrected results.

## Architecture at a glance

DynamoDB holds the ledger, balances and bets in one table. Placement runs on Fargate; settlement fans out through SQS to Lambda workers. Kinesis CDC is the outbox, archived to S3. Details: [`docs/architecture.md`](docs/architecture.md).

## Key decisions

- [ADR-001](docs/decisions/ADR-001-ledger-source-of-truth.md): double-entry append-only ledger; balance projected in the same transaction; currency in the balance key.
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

31 tests: 10 unit (one fuzz) and 21 against DynamoDB Local. They try to break the design: concurrent bets on one balance never overdraw; a replayed key returns the original bet; a version race pays once; only clawback may go negative. See [`src/README.md`](src/README.md) and [`ai/notes.md`](ai/notes.md).

## Known limits

DynamoDB Local does not prove contention. Not implemented: fan-out, late-bet consumer, event translator, odds cache, wallet service ([`specs/README.md`](specs/README.md)). Open questions for Draftea: [`docs/assumptions.md`](docs/assumptions.md).

## Biggest risks

1. **DynamoDB write cost and contention at real volume.** 14 write units per bet scale linearly; contention needs a load test (ADR-001, ADR-002).
2. **Lambda scale-up at settlement start is unverified.** The fallback is Fargate workers ([`docs/operations.md`](docs/operations.md)).
3. **Correction and clawback policy is open with Draftea (A-02).** Negative balances may not be allowed.

## What next

1. Run the load test in [`docs/operations.md`](docs/operations.md) (also answers P-18).
2. Implement fan-out, the late-bet consumer and the event translator ([`specs/README.md`](specs/README.md)).
3. Confirm A-02 (clawback), A-17 (odds freshness) and A-19 (minimum odds) with Draftea.

## IDs used in this repo

- D-01..D-06 design decisions; C-01..C-07 conflicts in the brief; P-01..P-18 pending items; N-01 analysis note; O-1..O-3 operations decisions; U-1..U-3 `user_seq`, ordering and replay decisions: all in `ai/decision-log.md`.
- A-01..A-19 assumptions (`docs/assumptions.md`). G-01..G-16 guardrails (`specs/guardrails.md`).
- PL-1..PL-10 and ST-1..ST-13: acceptance criteria of the placement and settlement tasks (`specs/tasks/`).
- The transcript uses older names: P-n and S-n for criteria, G-n and S-n for slice and specs choices, bare brief section numbers.

## Repository layout

- `docs/`: design documents; `docs/decisions/`: ADR-001 to ADR-006
- `specs/`: guardrails and task specs; `src/`: the Go slice
- `ai/`: decision log, notes on AI use, transcripts
