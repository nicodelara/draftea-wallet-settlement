# ADR-006: Result corrections, negative balances and out-of-order results

**Status:** Accepted. Amends the settlement guard in ADR-003 and ADR-005.

## Context

The results provider delivers at least once, can deliver out of order, and occasionally corrects a result it already sent. The brief asks what happens when "a correction arrives after winners were paid". ADR-003 and ADR-005 guarded settlement with the bet moving from `open` to `settled`. That guard cannot express a second settlement of the same bet (P-12). Corrections are rare, so correctness and auditability matter here more than write cost.

## Options considered

| Concern | Options |
|---|---|
| Re-settling a bet that is already settled (P-12) | (1) Reversal plus new settlement in one transaction; (2) one adjustment entry for the difference; (3) reopen the bet and run normal settlement again |
| Winner already withdrew, balance goes negative | (1) Allow a negative `available` balance as debt; (2) cap the clawback at the available balance and the house absorbs the rest; (3) separate `user:receivable` account, `available` never negative |
| Results out of order | (1) Highest provider version per market wins; (2) latest provider timestamp wins; (3) arrival order |

## Decision

- **The guard is the result version** (replaces `open` to `settled`). Each bet stores `effective_version`, absent while open. A first settlement of `v` requires it absent; a re-settlement from `p` to `v` requires `effective_version = :p AND :p < :v`. On a failed condition the worker re-reads and does nothing (`>= v`) or re-settles (`< v`). With the insert-only ledger IDs (ADR-003), a version applies to a bet at most once and an older version never overwrites a newer one.
- **Re-settlement is reversal plus new settlement, only for bets whose outcome changed.** One `TransactWriteItems` of 4 items (`reverse#<bet>#<p>`, `settle#<bet>#<v>`, balance, bet), about 9 write units. The ledger reads "paid X, reversed X, paid Y".
- **A negative balance is debt on `available`.** A clawback is the only write without `available >= amount`, and a test asserts it. Existing conditions then block spending, future credits cover the debt first, and `balance.went_negative` is published for risk.
- **Highest result version wins.** The market result is written with `result_version < :v`; a late lower version is discarded and logged. An old coordinator stops enqueuing per batch; correctness comes from the per-bet guard, not from a market-version check inside each transaction (a hot item at about 8k/s).
- **Corrections are new events** (`market.result_corrected`, `bet.settlement_corrected`), each derived from a single ledger item. `bet.settled` is never edited.

Detail: [`specs/tasks/02-settle-bet.md`](../../specs/tasks/02-settle-bet.md) (guard, re-settlement, clawback); [`docs/data-and-events.md`](../data-and-events.md) (GSI with settled bets, event catalog).

## Questions for Draftea

Clawback, unrecovered debt, pending withdrawals, correction window and provider versions: A-02 in [`docs/assumptions.md`](../assumptions.md).

## What we give up

- A user can see a negative balance in the app, with UX and regulatory implications we do not know yet.
- Re-settlement costs 9 write units instead of 7, which is acceptable because corrections are rare.
- Comparing outcomes per bet adds coordinator logic, tested per bet type (single bets only, A-01).
- Downstream teams must handle a correction event instead of a simpler "replace" model.

## What would make us change our mind

- The regulator forbids negative balances: switch to a receivable account.
- The provider has no per-result version: corrections move to manual confirmation.
- Corrections turn out to be frequent enough that the extra write units matter.
