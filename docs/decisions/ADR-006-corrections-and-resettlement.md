# ADR-006: Result corrections, negative balances and out-of-order results

**Status:** Accepted. Amends the settlement guard in ADR-003 and ADR-005.

## Context

The results provider delivers at least once, can deliver out of order, and occasionally corrects a result it already sent. The brief asks what happens when "a correction arrives after winners were paid", and requires that money is "never lost, created, or paid twice". ADR-003 and ADR-005 guarded settlement with the bet moving from `open` to `settled`. That guard cannot express a second settlement of the same bet (P-12). Corrections are rare, so correctness and auditability matter here more than write cost.

## Options considered

| Concern | Options |
|---|---|
| Re-settling a bet that is already settled (P-12) | (1) Reversal plus new settlement in one transaction; (2) one adjustment entry for the difference; (3) reopen the bet and run normal settlement again |
| Winner already withdrew, balance goes negative | (1) Allow a negative `available` balance as debt; (2) cap the clawback at the available balance and the house absorbs the rest; (3) separate `user:receivable` account, `available` never negative |
| Results out of order | (1) Highest provider version per market wins; (2) latest provider timestamp wins; (3) arrival order |

## Decision

### The guard is the result version (replaces `open` to `settled`)

Each bet stores `effective_version`, the result version whose postings are currently in effect. It is absent while the bet is open.

- **First settlement** of version `v`: condition `attribute_not_exists(effective_version)`, then set status `settled` and `effective_version = v`. It must not accept a bet already settled at a lower version: that would add new postings without reversing the old ones and pay twice.
- **Re-settlement** from `p` to `v`: condition `effective_version = :p AND :p < :v`.
- If either condition fails, the worker re-reads the bet. If `effective_version` is already `>= v`, it does nothing. If it is lower, it takes the re-settlement path. Example: a late worker of `v1` settles a bet that the `v2` coordinator had seen as open, so the `v2` worker's first settlement fails and it re-settles from `v1` to `v2` instead.
- Together with the insert-only ledger IDs (ADR-003), a version is applied to a bet at most once and an older version can never overwrite a newer one.

### Re-settlement: reversal plus new settlement, only for bets whose outcome changed

- When a correction `v` arrives, the coordinator from ADR-005 walks the market's bets (the GSI must include settled bets, see `docs/data-and-events.md`). It compares each bet's outcome under `p` and under `v`. A bet whose outcome did not change gets no write and keeps `effective_version = p`.
- A bet whose outcome changed is re-settled in one `TransactWriteItems` with 4 items, about 9 write units including the GSI update:
  - the reversal of the postings in effect (`reverse#<bet_id>#<p>`);
  - the new settlement (`settle#<bet_id>#<v>`);
  - the balance item of the bet's currency;
  - the bet item, under the re-settlement condition.
- It is all or nothing. The ledger reads "paid X, reversed X, paid Y". Each effective version is reversed at most once because versions only grow.

### Negative balance: debt on `available`

- A clawback is the only write path without the `available >= amount` condition. A test asserts that no other path writes without it.
- While `available` is negative, the conditions that already exist on placement and withdrawal block spending, with no new code. Future credits (deposits, winnings) cover the debt first because it is the same account.
- A `balance.went_negative` event is published for risk.
- Recording the debt does not decide its fate. If Draftea writes it off, that is one more entry from the user to a house loss account.

### Out-of-order results: highest version wins

- The market result item is written with condition `result_version < :v`. A lower version arriving late is discarded and logged. The same version with different content raises an alert (ADR-003).
- If `v` arrives while `v - 1` is still being settled, the old coordinator stops enqueuing. It checks the market version per batch, not per bet. A late worker of the old version fails the bet's version condition with no effect. Correctness comes from the per-bet guard, not from cancelling workers on time.
- We do not check the market version inside each settlement transaction. That would be a hot item at about 8k/s, above the roughly 1,000 WRU/s per partition limit.

### Correction events for downstream: new events, old ones never edited

- `market.result_corrected`: market, previous version, new version, number of affected bets.
- `bet.settlement_corrected`, one per bet whose outcome changed: bet, user, previous and new outcome and payout, the reversal and new transaction IDs, and `user_seq`.
- The original `bet.settled` event is never edited or retracted. Consumers (notifications, bonuses, risk, regulatory) apply the correction on top of it. Bets whose outcome did not change emit nothing.
- `bet.settlement_corrected` is derived from the `settle#<bet_id>#<v>` item alone, which carries `supersedes_tx` and the previous outcome and payout. The AWS docs warn that stream records of one transaction can arrive separately, so no event depends on joining two records. The full schemas belong in the event catalog (P-10).

## Questions for Draftea (assumption A-02)

- May we claw back winnings that were already paid?
- If a debt is not recovered, who absorbs the loss, and after how long is it written off?
- Can a pending withdrawal (A-05) be cancelled to cover a correction?
- Is there a maximum correction window? After it, a correction would go to manual review instead of re-settling automatically.
- Does the provider send a version or sequence number per result? Without it there is no correct order, and corrections would need manual confirmation.

## What we give up

- A user can see a negative balance in the app, with UX and regulatory implications we do not know yet.
- Re-settlement costs 9 write units instead of 7, which is acceptable because corrections are rare.
- Comparing outcomes per bet adds logic to the coordinator, and it is tested per bet type (single bets only, A-01).
- Downstream teams must handle a correction event instead of a simpler "replace" model.

## Why not the others

- **One adjustment entry** is harder for a regulator to read ("why -120?"), and the void, win and loss combinations make the difference error-prone.
- **Reopening the bet** takes two steps. A crash between them leaves an open bet with money already moved.
- **Capping the clawback** decides for the business who loses, and it rewards withdrawing quickly before a correction.
- **A receivable account** is cleaner on paper, but every credit path would have to check and pay down the debt first.
- **Timestamps** depend on another company's clocks, with ties and skew. **Arrival order** is wrong by definition: the brief says results arrive out of order.

## What would make us change our mind

- The regulator forbids negative balances: switch to a receivable account.
- The provider has no per-result version: corrections move to manual confirmation.
- Corrections turn out to be frequent enough that the extra write units matter.
