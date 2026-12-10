# AI Notes
<!-- Limit: 1 page -->

## How the AI was used

Nicolás made every decision. For each open question the AI proposed 2 or 3 options with costs, failure modes and numbers from the brief, gave a recommendation with a confidence, and he chose, adjusted or overruled it. Nothing counted as decided until he said so. Each outcome went to [`decision-log.md`](decision-log.md) as a decision, an explicit "not solving, because...", or an assumption plus the question we would have asked Draftea. The AI also named the patterns it used or discarded, and said "not sure" instead of inventing data. The specs ([`specs/`](../specs)) were written before the code, and the Go slice was implemented from them. A test failure that points at the design, not the code, is reported, not patched.

## Where the AI was wrong or shallow

- **Provider timestamps (O-3).** The AI measured odds staleness with provider timestamps, after the design had already rejected them as unreliable for result ordering (ADR-006). Nicolás caught the inconsistency, and the lag is now measured with our own clocks.
- **Pre-warming (ADR-002, A-15).** These described capacity as something done before scheduled matches, with on-demand scaling absorbing unscheduled spikes. The AWS docs say warm throughput is charged and cannot be lowered, so it is a permanent floor.
- **Stale assumptions (A-09, A-15).** A-15 kept the old claim after the correction. A-09 said currency was part of the account key, but `data-and-events.md` keyed the balance as `balance` with currency only as an attribute. Writing `assumptions.md` exposed both. Nicolás then chose to put the currency in the key now.
- **GSI write cost.** Early ADRs counted 6 write units per placement and missed the GSI write (7 is the corrected figure). The combined worst case went from about 120k to about 140k WRU/s.
- **First-settlement guard.** The original guard accepted "version absent or lower", and the "or lower" pays twice in a v1/v2 race. The AI found it itself while rereading the guard right after committing ADR-006 (self-review). It was fixed in a follow-up commit and later locked in by the deterministic version-race test.
- **`user_seq` undefined (ADR-003).** The ADR said events are ordered by `user_seq` but never said how a ledger item gets its value, because DynamoDB cannot return an incremented value inside a transaction. Found while writing the placement spec; decided as U-1 (optimistic).
- **`pending` vs `pending_stakes`.** ADR-002 used a different attribute name than the data model. Found while writing the specs.
- **Per-user ordering (U-2).** Once the currency was in the balance key, each currency had its own sequence, but the docs still promised order "per user". The test of a user holding two currencies showed one sequence advancing while the other stayed put. Decided: ordering is per (user, currency, `user_seq`).

## What we overrode and why

- **Adaptive brake (ADR-005).** Rejected for a fixed cap with a minimal brake: the 60 s target leaves no room to slow down, and a feedback loop is hard for 6 people to operate.
- **Normal settlement and corrections** were split into D-05 and D-06 on his request.
- **Place and settle currency check** and the **same-user serial settlement** were his additions to the AI's options.

## What we verified and how

- **Against AWS documentation:** GSI write accounting and that a GSI shortfall throttles the base table; stream record behaviour inside one transaction; DynamoDB Streams versus Kinesis for CDC; warm throughput; the default on-demand quota.
- **Not verified:** the GSI write inside a transaction (to be measured in the load test, P-18), Lambda scale-up on SQS, DynamoDB Local versus the real service under contention.
- **By tests (31: 10 unit, 21 against DynamoDB Local 3.3.2):** all pass with `-race -count=5`.
- **By mutation checks:** with the first-settlement guard weakened, S-1, S-3, S-4 and S-5 fail ("paid twice"); with the `user_seq` and funds conditions neutralised, `available` reaches -2,500 in the concurrent test; with only the `user_seq` condition neutralised, sequences repeat and the ordering test fails.
