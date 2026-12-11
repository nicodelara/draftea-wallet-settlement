# ADR-006: Result corrections, negative balances and out-of-order results

**Status:** Accepted. Amends the settlement guard in ADR-003 and ADR-005.

## Context

The results provider delivers at least once, out of order, and occasionally corrects a result it already sent; the brief asks what happens when "a correction arrives after winners were paid". The `open` to `settled` guard of ADR-003 and ADR-005 cannot express a second settlement of a bet (P-12).

## Options considered

| Concern | Options |
|---|---|
| Re-settling a bet that is already settled (P-12) | (1) Reversal plus new settlement in one transaction; (2) one adjustment entry for the difference; (3) reopen the bet and run normal settlement again |
| Winner already withdrew, balance goes negative | (1) Allow a negative `available` balance as debt; (2) cap the clawback at the available balance and the house absorbs the rest; (3) separate `user:receivable` account, `available` never negative |
| Results out of order | (1) Highest provider version per market wins; (2) latest provider timestamp wins; (3) arrival order |

## Decision

- **The guard is the result version**. Each bet stores `effective_version`, absent while open. A first settlement of `v` requires it absent; a re-settlement from `p` to `v` requires `effective_version = :p AND :p < :v`. On failure the worker re-reads: it does nothing (`>= v`) or re-settles (`< v`). With insert-only ledger IDs (ADR-003), a version applies once per bet and an older one never overwrites a newer one.
- **Re-settlement is reversal plus new settlement, only for bets whose outcome changed:** one `TransactWriteItems` of 4 items (`reverse#<bet>#<p>`, `settle#<bet>#<v>`, balance, bet), about 9 write units. The ledger reads "paid X, reversed X, paid Y".
- **A negative balance is debt on `available`.** A clawback is the only write without `available >= amount`, and a test asserts it. Other conditions then block spending, future credits cover the debt first, and `balance.went_negative` goes to risk.
- **Highest result version wins.** The market result is written with `result_version < :v`; a late lower version is discarded. Correctness rests on the per-bet guard, not a market check in each transaction (a hot item at about 8k/s).
- **Corrections are new events** (`market.result_corrected`, `bet.settlement_corrected`), each derived from one ledger item. `bet.settled` is never edited.

Detail: [`specs/tasks/02-settle-bet.md`](../../specs/tasks/02-settle-bet.md).

## Questions for Draftea

Clawback, bad debt, pending withdrawals, correction window, provider versions: A-02 in [`assumptions.md`](../assumptions.md).

## What we give up

- A user can see a negative balance, with UX and regulatory implications still unknown.
- Re-settlement costs 9 write units instead of 7; acceptable, as corrections are rare.
- Comparing outcomes per bet adds coordinator logic, tested per bet type (single bets, A-01).
- Downstream teams must handle correction events, not a simpler "replace".

## What would make us change our mind

- The regulator forbids negative balances: switch to a receivable account.
- The provider has no per-result version: corrections move to manual confirmation.
- Corrections turn out to be frequent enough that the extra write units matter.
