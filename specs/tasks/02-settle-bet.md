# Task 02: Settle a bet

## Goal

Settle one bet, given a bet ID, a result version and an outcome. Pay exactly once; apply a correction as reversal plus new settlement in one transaction; never let an older version overwrite a newer one. No fan-out: the coordinator, queue and worker pool are not part of this task.

ADRs: [001](../../docs/decisions/ADR-001-ledger-source-of-truth.md), [003](../../docs/decisions/ADR-003-idempotency-and-outbox.md), [005](../../docs/decisions/ADR-005-settlement-fan-out.md), [006](../../docs/decisions/ADR-006-corrections-and-resettlement.md). Needs task 01 done. Read `specs/guardrails.md` first.

## Interfaces

```go
// internal/settlement
type Outcome string // "won", "lost", "void"
type Result int     // Settled, Resettled, NoOpVersion (effective >= v), NoOpUnchanged (same outcome)
func Credit(o Outcome, stake, payout ledger.Cents) ledger.Cents // won: payout, void: stake, lost: 0
func Postings(o Outcome, stake, payout ledger.Cents, c ledger.Currency) []ledger.Posting
type Plan struct { Kind PlanKind /* First or Resettle */; Bet bet.Bet; Version, PrevVersion int64
  Outcome, PrevOutcome Outcome; Payout, PrevPayout ledger.Cents; Clawback bool }
func MakePlan(b bet.Bet, v int64, o Outcome) (Plan, Result, error) // pure; Result is a no-op or zero
type Store interface {
  GetBet(ctx context.Context, id string) (bet.Bet, error) // ConsistentRead
  Commit(ctx context.Context, p Plan) error                // one attempt: ErrVersionConflict, ErrLedgerIDExists, ErrCurrencyMismatch, ErrContention, ErrOverflow
}
func (s *Settler) SettleBet(ctx context.Context, betID string, v int64, o Outcome) (Result, error)
type Item struct { BetID, UserID string; Version int64; Outcome Outcome }
// Bets of the same user run serially, different users concurrently (U-1, ADR-005).
func (s *Settler) SettleBatch(ctx context.Context, items []Item) []error
```

The bet item gains `outcome` and `payout` (the total credited to `available`, including the returned stake). Payout for `won` is `odds.Payout(stake, odds)`. `ErrVersionConflict` means the bet's version condition failed.

## Postings (signed change per account, zero per currency)

| Outcome | Postings |
|---|---|
| won | `user:pending_stakes -stake`, `user:available +stake`, `house:payouts -(payout-stake)`, `user:available +(payout-stake)` |
| lost | `user:pending_stakes -stake`, `house:revenue +stake` |
| void | `user:pending_stakes -stake`, `user:available +stake` |

A reversal is the exact negation of the postings of the transaction it reverses.

## Flow (SettleBet)

1. `GetBet`. `effective_version` absent: first settlement. Present and `>= v`: `NoOpVersion`. Present and `< v` with the same outcome: `NoOpUnchanged` (keeps `effective_version`, ADR-006). Otherwise re-settlement from `p` to `v`.
2. `Commit` makes one attempt; `SettleBet` owns the loop. On `ErrVersionConflict` or `ErrContention` go back to 1 (the re-read decides: `>= v` is a no-op, lower is the re-settlement path), with jittered backoff, up to `MaxAttempts`, then `ErrContention`. `ErrLedgerIDExists` (a ledger condition failed while the bet condition held) means the ledger and the bet disagree: return `ErrInvariantViolation` at once, nothing was written. The store tells these apart with the per-item cancellation reasons.

## DynamoDB items

**First settlement** (3 items): the user's balance `balance#<bet.currency>`: `available += credit, pending_stakes -= stake, user_seq = :read + 1`, condition `attribute_exists(PK) AND user_seq = :read AND pending_stakes >= :stake`. `Commit` reads the balance with a strongly consistent read first (U-1). Ledger `tx#settle#<bet>#<v>` under the user, `attribute_not_exists(PK)`. Bet: `status = settled, outcome, payout, effective_version = :v`, condition `attribute_not_exists(effective_version)`.

**Re-settlement** (4 items): balance `available += (newPayout - prevPayout)`, `user_seq = :read + 1` on the balance and on both ledger items, because the sequence numbers balance transactions, not ledger items (condition `attribute_exists(PK) AND user_seq = :read`; no `available >= x` condition, this is the clawback path when the delta is negative); ledger `tx#reverse#<bet>#<p>` and `tx#settle#<bet>#<v>`, both `attribute_not_exists(PK)`; bet: new `outcome`, `payout`, `effective_version = :v`, condition `effective_version = :p AND :p < :v`.

The credit uses the currency stored on the bet. A missing balance item is `ErrCurrencyMismatch` and nothing is written. `available` arithmetic uses `ledger.AddCents` in Go before the write.

## Acceptance criteria

| # | Given / When / Then | Test |
|---|---|---|
| ST-1 | Given an open bet, when the same `(bet, v, won)` is settled sequentially and from 10 goroutines, then exactly one `settle#bet#1` exists, `available` = initial - stake + payout, `pending_stakes` = 0, others get `NoOpVersion`. | `TestSettleBet_FirstSettlementPaysOnce` (integration) |
| ST-2 | Lost and void produce the postings in the table; lost credits nothing; void returns the stake. | `TestSettleBet_LostAndVoidPostings` (integration), `TestPostingsZeroSumPerOutcome` (unit) |
| ST-3 | **Version race regression** (double payment found in design review). Given a bet, worker v1 reads it open and builds its plan; worker v2 completes a first settlement; then v1 commits. Then v1's condition fails with `ErrVersionConflict`, the re-read shows `effective_version >= 1`, v1 is `NoOpVersion`, and exactly one payout posting exists. | `TestSettleBet_VersionRace_OlderWorkerLosesAfterNewerSettled` (integration) |
| ST-4 | Mirror: v2 reads the bet open, v1 completes, then v2 commits. Then v2's first-settlement condition fails, the re-read shows version 1, and v2 re-settles from 1 to 2 (if the outcome differs), ending with money equal to v2's outcome only. | `TestSettleBet_VersionRace_NewerWorkerResettlesAfterOlderCommitted` (integration) |
| ST-5 | **Stress.** 5 users, 8 bets each; for each bet three goroutines settle versions 1, 2, 3 with outcomes lost, void, won, all started together in shuffled order. Then every bet has `effective_version = 3`, outcome won; every `settle#bet#p` with `p < 3` has exactly one `reverse#bet#p` and `settle#bet#3` has none; `available` = initial - sum of stakes + sum of payouts; `pending_stakes` = 0. Run with `-race`. | `TestSettleBet_StressMixedVersions` (integration) |
| ST-6 | Given a settled bet, when a higher version has the same outcome, then nothing is written and `effective_version` is unchanged. | `TestResettle_UnchangedOutcomeWritesNothing` (integration) |
| ST-7 | Given a settled bet and a higher version with another outcome, then reversal, new settlement, balance and bet change together. If `tx#settle#bet#v` already exists (pre-inserted by the test), nothing changes (no reversal, same balance, same `effective_version`) and `ErrInvariantViolation` is returned. | `TestResettle_ReversalAndNewSettlementAtomic` (integration) |
| ST-8 | Given a bet settled won whose winnings were spent (`available` 0), when it is corrected to lost, then `available` becomes -payout, the call succeeds, and a following placement fails with `ErrInsufficientFunds`. | `TestResettle_ClawbackMayGoNegative` (integration) |
| ST-9 | Built transactions that lower `available` contain the condition `available >= :x`, except re-settlement with a negative delta, which is flagged `Clawback`. | `TestStoreOnlyClawbackOmitsAvailableCondition` (unit, over the built inputs) |
| ST-10 | Given a user with MXN and USD balances and a USD bet, then settlement credits USD only. Given the USD balance item missing, then `ErrCurrencyMismatch` and nothing is written. | `TestSettleBet_CreditsCurrencyStoredOnBet`, `TestSettleBet_MissingAccountWritesNothing` (integration) |
| ST-11 | A credit that would overflow `int64` returns `ErrOverflow` and writes nothing. | `TestSettleBet_CreditOverflowIsError` (integration) |
| ST-12 | Given a batch of 30 bets of one user mixed with bets of other users, when `SettleBatch` runs, then every bet is settled with no `user_seq` retries for that user, and the user's ledger `user_seq` values are gapless (1..n, matching the balance of that currency). | `TestSettleBatch_SameUserSerialNoSelfConflict` (integration) |
| ST-13 | **Ordering contract (U-2).** Given a user with MXN and USD balances and concurrent placements and settlements in both, then each currency's `user_seq` values are gapless and unique (one value per balance transaction), each equals the balance item's `user_seq`, the two sequences advance independently (different lengths), every ledger item's `currency` matches its postings, and no assertion depends on any order between currencies. | `TestUserSeq_IndependentPerCurrency` (integration) |

Every integration test ends with the ledger invariant check from guardrail G-14.
