# AI Notes
<!-- Limit: 1 page -->

## How the AI was used

Nicolás made every decision. For each open question the AI proposed 2 or 3 options with costs, failure modes and numbers from the brief, and a recommendation with a confidence. He chose, adjusted or overruled it; nothing was decided until he said so. Each outcome went to [`decision-log.md`](decision-log.md). The specs ([`specs/`](../specs)) were written before the code, and the Go slice was implemented from them. A test failure that points at the design is reported, not patched.

## Where the AI was wrong or shallow

- **Provider timestamps (O-3).** The AI used provider timestamps for odds staleness, after the design had rejected them for result ordering (ADR-006). Nicolás corrected it: the lag is measured with our own clocks.
- **Pre-warming (ADR-002, A-15).** Described as absorbing unscheduled spikes. The AWS docs say warm throughput cannot be lowered: it is a permanent floor.
- **Stale assumptions (A-09, A-15).** A-15 kept the old claim. A-09 said currency was in the account key, but the data model had it only as an attribute. Writing `assumptions.md` exposed both; Nicolás put the currency in the key.
- **GSI write cost.** Early ADRs missed the GSI write: 6 write units per placement, corrected to 7. The combined worst case went from about 120k to about 140k WRU/s.
- **First-settlement guard.** The original guard accepted "version absent or lower"; the "or lower" pays twice in a v1/v2 race. The AI found it itself while rereading the guard right after committing ADR-006 (self-review). Fixed in a follow-up commit, later locked in by the deterministic version-race test.
- **`user_seq` undefined (ADR-003).** Never said how a ledger item gets its value. Found while writing the placement spec; decided as U-1.
- **`pending` vs `pending_stakes`.** ADR-002 used a different attribute name than the data model.
- **Per-user ordering (U-2).** With currency in the balance key, each currency has its own sequence, but the docs promised order "per user". The tests showed it; decided: ordering per (user, currency, `user_seq`).

## What we verified and how

- **AWS documentation:** GSI write accounting and throttling, stream records inside one transaction, DynamoDB Streams vs Kinesis, warm throughput, default on-demand quota.
- **Tests:** 31 tests (10 unit, 21 against DynamoDB Local). All pass with `-race -count=5`.
- **Mutation checks:**
  - The first-settlement guard weakened: S-1, S-3, S-4 and S-5 fail ("paid twice").
  - The `user_seq` and funds conditions neutralised: `available` reaches -2,500.
  - Only `user_seq` neutralised: sequences repeat.
- **Not verified:** GSI write inside a transaction (P-18), Lambda scale-up on SQS, and DynamoDB Local vs the real service under contention.
