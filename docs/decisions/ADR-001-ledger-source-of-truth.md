# ADR-001: Double-entry ledger as the source of truth for money

**Status:** Accepted

## Context

Every balance change must be explainable to a regulator and kept immutable for 5 years. Money must never be lost, created, or paid twice. Two bets for the same user can arrive at the same instant and together exceed the balance. Results can be corrected after winners were paid. A second currency arrives within 12 months. Peak placement is 12,000 bets/s for about 60 seconds.

## Options considered

1. **Double-entry, append-only ledger**, with the user balance projected in the same transaction as the postings.
2. **Mutable balance row plus a single-entry journal** written in the same transaction.
3. **Event sourcing**, with the balance as a fold over a per-wallet event stream.

## Decision

Option 1. Every money movement is a ledger transaction with two or more postings that sum to zero per currency. Postings are never updated or deleted, and corrections are new compensating transactions.

- **User balance is synchronous.** The user's `available` balance is updated in the same database transaction as the postings, so two concurrent bets cannot spend the same money.
- **Stakes are held in an account.** An accepted stake moves from `user:available` to `user:pending_stakes`, so we always know how much money is in play. Settlement then moves money between accounts:
  - **Win:** the stake returns from `user:pending_stakes` to `user:available`, and the winnings (payout minus stake) move from `house:payouts` to `user:available`.
  - **Loss:** the stake moves from `user:pending_stakes` to `house:revenue`.
  - **Void:** the stake returns from `user:pending_stakes` to `user:available`.
- **Currency is part of the balance key** (A-09, decided 2026-12-10): one balance item per user and currency (`balance#<currency>`), because a second currency is expected within 12 months and changing the key now is cheap while migrating it later with live data is not. Placement and settlement validate that the bet's currency matches an existing account, and the zero-sum rule holds per currency.
- **House accounts are insert-only.** House postings are appended without a running balance, and their balance is computed separately, so house accounts are never a write hot spot.
- **Amounts** are integer minor units (`int64`, centavos) with the currency on every posting and balance item. Odds are decimal. Floats are never used. Payout rounding is an assumption (round down to the centavo).

## What we give up

- Write amplification. In DynamoDB (ADR-002) a placement writes 3 items in one transaction: the ledger transaction with its postings embedded, the balance item, and the bet. That is 6 write units per placement plus 1 for the market GSI, 7 in total, about 84k write units/s at the 12k/s burst (see `docs/data-and-events.md`), against fewer for option 2.
- Storage grows with postings. Retention and archiving are sized in `docs/operations.md`.
- The team must keep the projected balance and the postings consistent. A reconciliation job compares them.

## Why not the others

- **Option 2** cannot prove that money was neither created nor destroyed, because the counterparty is implicit. A bug that changes a balance without a journal row goes undetected.
- **Option 3** needs snapshots, projections and 5 years of event schema evolution. That is too much machinery for a team of 6, and option 1 already gives the audit trail.

## What would make us change our mind

DynamoDB transactional writes for the ledger (about 84k write units/s at burst, see ADR-002) turn out unaffordable at the real volume, or the regulator requires only per-user statements with no counterparty reconciliation.
