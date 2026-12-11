# AI Notes
## How the AI was used

Nicolás made every decision. For each open question the AI proposed 2 or 3 options with costs, failure modes and numbers and a recommendation with a confidence; he chose, adjusted or overruled it. Each outcome went to [`decision-log.md`](decision-log.md). The specs ([`specs/`](../specs)) came before the code.

Besides this conversation, I used a separate AI assistant for preparation and second opinions while reviewing options; decisions and deliverables were made in the conversation included here.

## Where the AI was wrong or shallow

- **Provider timestamps (O-3).** The AI used provider timestamps for odds staleness, though the design had rejected them for result ordering (ADR-006). Nicolás corrected it: the lag is measured with our own clocks.
- **Pre-warming (ADR-002, A-15).** Described as absorbing unscheduled spikes; the AWS docs say warm throughput cannot be lowered: a permanent floor.
- **Stale assumptions (A-09, A-15).** A-15 kept the old claim; A-09 said currency was in the account key, but the data model had it only as an attribute.
- **GSI write cost.** Early ADRs missed the GSI write: 6 write units per placement, corrected to 7; combined worst case about 120k to about 140k WRU/s.
- **First-settlement guard.** The original guard accepted "version absent or lower"; the "or lower" pays twice in a v1/v2 race. The AI found it itself on rereading the guard right after committing ADR-006 (self-review); fixed in a follow-up commit, locked in by the version-race test.
- **`user_seq` undefined (ADR-003).** Never said how a ledger item gets its value; found writing the placement spec, decided as U-1.
- **`pending` vs `pending_stakes`.** ADR-002's attribute name differed from the data model.
- **CDC units.** Operations counted 14 per bet, like write units; the AWS docs count one per item change: 6.
- **Per-user ordering (U-2).** With currency in the balance key each currency has its own sequence, but the docs promised order "per user". Found by the tests; decided: per (user, currency, `user_seq`).

## What Nicolás overrode

- **Adaptive brake (D-05):** rejected for a fixed rate cap plus a minimal brake; no room to slow down within the 60-second target, and an oscillating feedback loop is hard to operate for 6 engineers (deviation recorded).
- **D-05/D-06 split** on his request, so normal settlement and corrections are not mixed.
- **Added by him:** currency in the balance key, with place and settle validating it (A-09), and serial settlement of the same user's bets within a batch (U-1).

## What we verified and how

- **AWS documentation:** GSI writes and throttling, stream records in one transaction, DynamoDB Streams vs Kinesis, warm throughput, on-demand quotas.
- **Tests:** 31 tests (10 unit, 21 against DynamoDB Local), all passing with `-race -count=5`. Mutation checks: a weakened version guard fails ST-1, ST-3, ST-4, ST-5 ("paid twice"); without the `user_seq` and funds conditions `available` reaches -2,500; without only `user_seq`, sequences repeat.
- **Not verified:** GSI write inside a transaction (P-18), Lambda scale-up on SQS, DynamoDB Local vs the real service under contention.
