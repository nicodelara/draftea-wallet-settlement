# Go slice: placement and settlement

This is the thinnest slice that proves the riskiest part of the design: the balance under concurrency, idempotency and the settlement version guard. Its tests try to break those parts. It was implemented from `specs/guardrails.md`, `specs/tasks/01-place-bet.md` and `specs/tasks/02-settle-bet.md`.

## Layout

| Package | Content | AWS imports |
|---|---|---|
| `internal/ledger` | `Cents`, `Currency`, postings, zero-sum check, deterministic transaction IDs | no |
| `internal/odds` | Odds x10^4, acceptance rule, payout rounded down in 128-bit arithmetic | no |
| `internal/wallet` | Balance projection and wallet errors | no |
| `internal/bet` | `Placer`: validation, odds rule, request hash, replay on rejection | no |
| `internal/settlement` | `MakePlan`, `SettleBet` loop, `SettleBatch` (same user serial) | no |
| `internal/store/dynamo` | `TransactWriteItems` builders and conditions, optimistic `user_seq` loop, table and seed fixture | yes |

Dependencies: the Go standard library and `aws-sdk-go-v2` (core and `service/dynamodb`) only.

## How to run

```sh
cd src
make test                 # unit tests with -race, no Docker needed
make dynamodb-up          # docker compose: amazon/dynamodb-local on :8000
make test-integration     # -race, DYNAMODB_ENDPOINT defaults to http://localhost:8000; ARGS=-v for logs
make test-stress          # integration tests with -race -count=3
make vet                  # go vet with and without the integration tag
make fuzz                 # 30 s of FuzzPayoutMatchesBigInt
```

Without Docker, run the official DynamoDB Local jar with Java 17 or later, then use the same make targets:

```sh
java -Djava.library.path=./DynamoDBLocal_lib -jar DynamoDBLocal.jar -inMemory -sharedDb -port 8000
```

Integration tests have the `integration` build tag and call `t.Skip` when `DYNAMODB_ENDPOINT` is unset. Each test creates its own table (`wallet_<random>` with the `by_market` GSI) and deletes it afterwards. Before deleting, it runs the ledger invariant check (guardrail G-14):

- every ledger transaction, and the whole ledger, sums to zero per currency;
- each balance equals its postings, and `pending_stakes` is never negative;
- `user_seq` is gapless and unique per balance transaction, per currency (U-2: the ordering guarantee is per user, currency and `user_seq`);
- each bet has exactly one settlement in effect.

## Tests and acceptance criteria

| ID | Test | Kind |
|---|---|---|
| P-1 | `TestPlaceBet_ConcurrentBetsNeverOverdraw` (50 goroutines, a watcher reads the balance during the race) | integration |
| P-2 | `TestPlaceBet_LedgerZeroSumAndProjectionMatches` | integration |
| P-3 | `TestPlaceBet_ReplayReturnsOriginal` (same balance, balance exhausted, odds worse, market suspended) | integration |
| P-4 | `TestPlaceBet_SameKeyDifferentPayloadRejected` | integration |
| P-5 | `TestPlaceBet_ConcurrentSameKeyWritesOnce` | integration |
| P-6, P-7 | `TestPlaceBet_CurrencyMismatchRejected`, `TestPlaceBet_DebitsBalanceOfBetCurrency` | integration |
| P-8 | `TestPlaceBet_InsufficientFundsWritesNothing` | integration |
| P-9 | `TestOddsDecide` | unit |
| P-10 | `TestPayoutFloorAndOverflow`, `FuzzPayoutMatchesBigInt`, `TestPlaceRejectsInvalidAmounts`, `TestPlaceRejectsOverflowAtAcceptedOdds` | unit |
| S-1 | `TestSettleBet_FirstSettlementPaysOnce` (10 concurrent first settlements) | integration |
| S-2 | `TestSettleBet_LostAndVoidPostings`, `TestPostingsZeroSumPerOutcome` | integration, unit |
| S-3 | `TestSettleBet_VersionRace_OlderWorkerLosesAfterNewerSettled` (double-payment regression) | integration |
| S-4 | `TestSettleBet_VersionRace_NewerWorkerResettlesAfterOlderCommitted` | integration |
| S-5 | `TestSettleBet_StressMixedVersions` (40 bets x 3 versions, 120 goroutines, shuffled) | integration |
| S-6, S-7 | `TestResettle_UnchangedOutcomeWritesNothing`, `TestResettle_ReversalAndNewSettlementAtomic` | integration |
| S-8, S-9 | `TestResettle_ClawbackMayGoNegative`, `TestStoreOnlyClawbackOmitsAvailableCondition` | integration, unit |
| S-10 | `TestSettleBet_CreditsCurrencyStoredOnBet`, `TestSettleBet_MissingAccountWritesNothing` | integration |
| S-11 | `TestSettleBet_CreditOverflowIsError` | integration |
| S-12 | `TestSettleBatch_SameUserSerialNoSelfConflict` | integration |
| S-13 | `TestUserSeq_IndependentPerCurrency` (MXN and USD of one user, concurrent placements and settlements; each sequence exactly 1..n, independent lengths) | integration |
| extra | `TestCheckZeroSum`, `TestAddCentsOverflow`, `TestMakePlan` | unit |

## Do the tests catch bugs?

Each condition was broken on purpose (the code was then restored), and these tests failed:

- **First-settlement guard reduced to `attribute_exists(PK)`**, which behaves like the old status-only guard: S-1, S-3, S-4 and S-5 failed, and the invariant check reported "settle v1 is in effect next to v3 (paid twice)".
- **Both the `user_seq` and the `available >= stake` conditions neutralised, read check kept:** P-1 failed, and the watcher saw `available` reach -2,500.
- **Only the `user_seq` condition neutralised:** `available` stayed correct, because the funds condition still protects it, but P-1, P-2 and S-5 failed: ten placements shared `user_seq` 2, and settlements shared values too. `TestUserSeq_IndependentPerCurrency` also failed (MXN values were not exactly 1..25).
- **Ledger item `currency` attribute hard-coded to MXN:** `TestUserSeq_IndependentPerCurrency` and the invariant check failed on the USD items.

## What these tests prove and what they do not

- **They prove the condition logic against a real DynamoDB API:** no overdraft under concurrency, idempotent replay, all-or-nothing transactions, the version guard, the clawback-only negative path, currency isolation and integer overflow.
- **They do not prove behaviour under production contention or throttling.** DynamoDB Local may not reproduce throttling or `TransactionConflict` the way the service does (to verify). Latency, capacity and p99 belong to the load test in `docs/operations.md`.
- **Observed with DynamoDB Local 3.3.2:**
  - It returns per-item `CancellationReasons`, which the store uses for replay and for `ErrLedgerIDExists`.
  - P-1 gave exactly 10 accepted and 40 rejected in every run, even with `MaxAttempts = 8`.
  - S-5 needed about 520 contention retries for 120 calls.
  - Settling 30 bets of one user in parallel needed about 180 to 212 retries; settling them serially needed none.
- **The fan-out is not covered:** the coordinator, SQS, the late-bet consumer and the odds cache are not implemented (`specs/README.md`).
