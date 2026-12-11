# Decision Log

Working log for the Draftea "Wallet and Bet Settlement" design. Every item ends as a **decision**, an explicit **"not solving, because..."**, or an **assumption** with what we would have asked the authors. Nothing stays "uncertain".

- `D-xx` design decisions
- `C-xx` conflicts found in the brief
- `A-xx` assumptions (gaps in the brief)
- `N-xx` analysis notes (numbers we derived and reuse)

Status values: `Open`, `Proposed` (options or an assumption written, waiting for Nicolás), `Decided`, `Not solving`.

Entry template (decisions): Question · Options and implications · AI recommendation and confidence · Decision (Nicolás) · Rationale (Nicolás's words) · Weakest point · What an interviewer may ask.

---

## Decisions

| ID | Question | Status | Depends on |
|----|----------|--------|------------|
| D-01 | What is the source of truth for money? | **Decided**: double-entry append-only ledger, user balance projected in the same transaction ([ADR-001](../docs/decisions/ADR-001-ledger-source-of-truth.md)) | - |
| D-02 | How are stake debit and bet creation made atomic under concurrency, and in which database? | **Decided**: DynamoDB, one `TransactWriteItems` with a condition on the balance item ([ADR-002](../docs/decisions/ADR-002-dynamodb-atomic-placement.md)) | D-01 |
| D-03 | Idempotency model and outbox | **Decided**: deterministic ledger transaction IDs as the guard; Kinesis Data Streams for DynamoDB as the outbox ([ADR-003](../docs/decisions/ADR-003-idempotency-and-outbox.md)) | D-01, D-02 |
| D-04 | Odds acceptance policy | **Decided**: accept equal or better odds, fail closed on stale odds, odds as scaled `int64` ([ADR-004](../docs/decisions/ADR-004-odds-policy.md)) | A-03 |
| D-05 | Normal settlement: fan-out of up to 500k bets without hurting the placement burst, and bets in flight at suspension (P-09) | **Decided**: coordinator + SQS workers, fixed rate cap plus a minimal brake, stream safety net; market `settled` only at 0 open bets ([ADR-005](../docs/decisions/ADR-005-settlement-fan-out.md)) | D-01, D-02, D-03 |
| D-06 | Corrections and re-settlement (compensating entries), negative balance policy, out-of-order results (P-12) | **Decided**: version guard per bet, reversal plus new settlement only for bets whose outcome changed, negative balance as debt, highest result version wins, new correction events ([ADR-006](../docs/decisions/ADR-006-corrections-and-resettlement.md)) | D-03, D-05, A-02 |

D-05 was split on Nicolás's request (2026-12-10) so normal settlement and corrections are not mixed: D-05 covers normal settlement, D-06 covers corrections, negative balances and out-of-order results.

### D-01: Source of truth for money

- **Options:** (A) double-entry append-only ledger with the user balance projected in the same transaction; (B) mutable balance row plus a single-entry journal; (C) event sourcing with the balance as a fold over events.
- **Implications:** A makes "never lost, created, or paid twice" a checkable invariant (postings sum to zero) at about 6 rows per placement (about 72k row writes/s at the 12k/s burst; 7 write units and 84k/s once the GSI write is counted, see data-and-events). B needs about 4 rows (48k/s) but cannot prove conservation of money. C adds snapshots, lagging projections and 5 years of event schema evolution for a 6-person team.
- **AI recommendation:** A, confidence about 80%.
- **Decision (Nicolás):** A.
- **Rationale (Nicolás's words, translated):** "The ledger is the source of truth and the user balance is updated in the same transaction; otherwise two bets at the same time could spend the same money." Stakes move to `pending_stakes`, so settlement is moving money between accounts and we always know how much is at stake. House accounts are insert-only and their balance is computed separately. Amounts are integer minor units (`int64` centavos), odds are decimal, never float.
- **Weakest point:** write amplification (about 1.5x option B) feeds directly into D-02's database choice.
- **What an interviewer may ask:** Why not event sourcing? How do you prove a balance? What if the projection and the postings disagree? Isn't the house account a hot spot?

### D-02: Atomic placement and database

- **Options:** (A) PostgreSQL (Aurora) with one SQL transaction and a conditional `UPDATE ... WHERE available >= stake`; (B) DynamoDB `TransactWriteItems` with a `ConditionExpression` on the balance item; (C) per-user serialization in the application over a partitioned queue.
- **Implications:** worst case is about 20k transactions/s (12k placements plus 7.9k settlement credits, N-01). A has a single writer whose capacity at that load was not verified and needs sharding at 10x. B scales horizontally and needs no failover of its own, but transactional writes cost 2 write units per item and per-market queries need a sharded GSI. C makes placement asynchronous and is over-engineering for a team of 6. A requirement-by-requirement comparison gave DynamoDB 4 wins, PostgreSQL 1, 3 ties, and cost depends on volume.
- **AI recommendation:** first A at "60%", which was a subjective judgment, not a calibrated number. Revised to B at about 65% once the benchmark was ruled out, because PostgreSQL's main risk (single-writer capacity) would stay unverified in the submission.
- **Decision (Nicolás):** B, DynamoDB.
- **Rationale (Nicolás's words, translated):** "Operations weigh more for 6 people, and exporting to S3/Athena for audit is a known pattern." Balance item holds `available` and `pending` together; the market key in the GSI is sharded for settlement; the outbox goes to D-03. Matches have known kick-off times, so the burst is predictable and capacity can be pre-warmed before big matches.
- **Weakest point:** cost grows linearly with volume, and per-market settlement depends on a sharded, eventually consistent GSI. Pre-warmed DynamoDB capacity is a permanent floor, so it also covers unscheduled spikes up to that floor; Fargate pre-scaling covers only scheduled matches (corrected in operations).
- **What an interviewer may ask:** What happens to the second of two concurrent bets? Why not Postgres if the ledger is relational? What happens to the GSI when one market gets 500k bets? How much does it cost at 10x?

### D-03: Idempotency and outbox

- **Options (idempotency):** (A) the ledger transaction ID, derived from the idempotency key, is the guard (`attribute_not_exists` in the same `TransactWriteItems`); (B) a separate store such as Redis `SETNX` checked before writing; (C) queue-level dedupe (SQS FIFO, 5-minute window) or DynamoDB `ClientRequestToken` (about 10 minutes).
- **Options (outbox):** (A) change data capture on the insert-only ledger items plus a translator to versioned public events; (B) an explicit outbox item in the same transaction (+1 item, +2 write units per placement); (C) dual write, a known anti-pattern that loses or invents events.
- **Options (CDC stream, verified in AWS docs):** DynamoDB Streams keeps 24 hours, allows 2 consumers per shard, preserves per-item order and has no duplicates. Kinesis Data Streams for DynamoDB keeps up to 1 year, allows 5 consumers per shard (20 with enhanced fan-out), can deliver out of order and with occasional duplicates, and feeds Firehose to S3 natively.
- **AI recommendation:** idempotency A (about 80%), outbox A (about 70%), Kinesis Data Streams for DynamoDB (about 70%). Correction raised by the AI: no stream retention covers 5 years, so regulatory re-reads come from the ledger and its S3 archive, not from the stream.
- **Decision (Nicolás):** idempotency A, outbox A over Kinesis Data Streams for DynamoDB, 7-day retention.
- **Rationale (Nicolás's words, translated):** Key mandatory with a request hash, and the same key with another payload returns an error. Rejections are stored with a 24-hour TTL "so the same key always gets the same answer and a retry does not end up accepted at different odds". Deposits: the same provider ID with another amount is not credited and raises an alert; chargebacks are compensating entries. Results: the same version with different content raises an alert instead of being silently discarded. Double payment: besides `settle#bet#version`, the bet moves from `open` to `settled` in the same transaction, a double defense. "Seven days in Kinesis is enough to recover a fallen consumer; the long term lives in S3 via Firehose. We don't pay for a year." Ordering uses `user_seq`, not the timestamp.
- **Amended by D-06:** the `open` to `settled` transition is replaced by a version guard on the bet (`effective_version`), so a correction can re-settle it.
- **Weakest point:** consumers must handle duplicates and reorder by `user_seq` (per user and currency, U-2); public event schemas depend on a translator that must be kept in sync with the table design.
- **What an interviewer may ask:** What happens if the client retries with a different stake? What if the translator is down for 3 days? How does a consumer detect a gap? Why not an explicit outbox table?

### D-04: Odds policy

- **Main risk named by the AI:** past-posting, that is, accepting a bet after a goal when the market should already be suspended. Any option needs near-real-time suspension state.
- **Options (odds moved):** (A) reject on any change; (B) accept if the current odds are equal or better for the user and record the current odds, otherwise reject and return the new odds; (C) tolerance band.
- **Options (feed slow or down):** (A) fail closed by freshness, so a market with stale odds is treated as suspended; (B) fail open with the last known odds; (C) synchronous call to the odds service per placement.
- **Options (representation, P-01):** (A) scaled `int64` x10^4; (B) decimal library; (C) rational numerator and denominator.
- **AI recommendation:** B (about 75%), A (about 80%), A (about 70%).
- **Decision (Nicolás):** B, A, A. The client sends the odds it saw plus the odds version. The freshness threshold is a question for Draftea, not our number (A-17). The live bet delay is an assumption with a question for the authors (A-16).
- **Weakest point:** stale-odds rejections may or may not count against 99.95% (P-14); fractional odds are rounded at ingestion.
- **What an interviewer may ask:** What stops past-posting after a goal? What if the feed lags only for some markets? Why not a bet delay like other operators? Why integers and not a decimal type?

### D-05: Normal settlement

- **Scope:** normal settlement only. Corrections, negative balances and out-of-order results moved to D-06.
- **Numbers:** 95% of 500k bets in 60 s is about 7.9k settlements/s (N-01). Each one costs about 7 write units with the GSI update, so about 55k WRU/s, plus 84k WRU/s if a goal burst overlaps (about 140k WRU/s; corrected from 6, 47k, 72k and 120k when the GSI write was counted).
- **Options (brief §5.1 fan-out and crash recovery):** (A) one sequential worker: 83 to 166 minutes at 10 to 20 ms per transaction; (B) a coordinator reads the GSI shards and enqueues batches of about 100 bets to SQS for a worker pool. The bet state and `settle#<bet>#<version>` are the checkpoint, so redelivery and a coordinator restart are harmless; (C) Step Functions Distributed Map: managed retries and visibility, but another service and a per-transition cost, with no new correctness.
- **Options (brief §5.2 coexisting with the burst):** (A) fixed rate cap of about 8k/s and capacity pre-warmed for the sum; (B) adaptive brake giving placement priority; (C) separate table or region, which does not help because the balance item is shared.
- **Options (brief §5.3 bets in flight at suspension, P-09):** (A) grace period before reading the GSI, with no AWS bound on GSI lag; (B) per-shard counters in the placement transaction, +33% write units on placement; (C) a stream consumer settles any bet on an already resolved market, plus a second GSI pass at 5 minutes.
- **AI recommendation:** B (about 70%), A plus a minimal brake (about 65%), C (about 70%).
- **Decision (Nicolás):** B, A plus a minimal brake, C. Added by Nicolás: the market becomes `settled` only when 0 open bets remain, and an alarm fires if that has not happened 5 minutes after the result.
- **Deviation recorded (brief §5.2):** we rejected the adaptive brake. The 60-second target for 95% leaves almost no room to slow down, and a feedback loop that can oscillate is hard to operate for 6 engineers. The minimal brake halves settlement only after 95% is settled and only if placement is being throttled.
- **Weakest point:** the 15 ms per transaction is an assumption until the load test (P-07); completeness depends on the stream's health (`IteratorAge`).
- **What an interviewer may ask:** What happens if the process dies halfway? What if a goal and a resolution coincide? How do you know no bet was left open? Why not Step Functions? What if Kinesis lags 10 minutes?

### D-06: Corrections and re-settlement

- **Scope:** re-settling a bet already settled (P-12), negative balances, out-of-order results. Business rules stay as questions for Draftea (A-02).
- **Key change raised by the AI:** the `open` to `settled` guard from D-03 and D-05 cannot express a second settlement. The guard becomes the result version: each bet stores `effective_version`, and a version is applied only if it is higher than the one in effect.
- **Options (brief §6.1 re-settlement, P-12):** (A) reversal plus new settlement in one transaction, 4 items, about 9 write units with the GSI; (B) one adjustment entry for the difference, harder to audit and error-prone across void, win and loss; (C) reopen the bet and rerun D-05, two steps with a crash window that leaves an open bet with money moved.
- **Options (brief §6.2 negative balance):** (A) negative `available` as debt; only the clawback path skips the balance condition, and existing conditions block spending; (B) cap the clawback and the house absorbs the rest, which decides for the business and invites quick withdrawals; (C) separate `user:receivable` account, cleaner but every credit path must pay down debt first.
- **Options (brief §6.3 out of order):** (A) highest provider version per market wins, conditional write on the result item; (B) provider timestamp, fragile; (C) arrival order, wrong by definition. Rejected: checking the market version inside every settlement transaction (hot item at about 8k/s).
- **AI recommendation:** A (about 75%), A (about 60%, real doubt with C), A (about 75%).
- **Decision (Nicolás):** A, A, A, with three adjustments: re-settle only the bets whose outcome changed; correction events for downstream are new events and old events are never edited; align ADR-003 and ADR-005 with the version guard.
- **Weakest point:** depends on the provider sending a version per result (A-02); a negative balance may have UX or regulatory implications we do not know.
- **What an interviewer may ask:** A correction arrives after the winner withdrew: what happens? v3 arrives before v2? What do notifications and bonuses receive? Why not net the difference? Who absorbs the loss?

### Data and events: P-03, P-10, P-16, A-09

- **Market GSI (P-16), options:** (A) one GSI with all bets, sort key `bet#<id>`, projecting what the settlement worker needs; (B) status in the sort key, which re-indexes on every settlement; (C) a second, sparse open-bets GSI, +1 write unit per placement in the burst. AI recommendation A (about 75%).
- **House balance (P-03), options:** (A) official daily from Athena, which also proves the zero-sum invariant, plus an indicative intraday stream aggregate; (B) exact real-time via a dedupe item plus sharded counters, about 4 more write units per posting; (C) daily only. AI recommendation A (about 65%).
- **Transport (P-10), options:** (A) consumers read CDC directly, which leaks the table layout; (B) translator to a public Kinesis stream with enhanced fan-out; (C) EventBridge, with no ordering and a regional `PutEvents` quota to raise. AI recommendation B (about 70%).
- **Decision (Nicolás):** A, A, B. Market events (result, correction, settled) are partitioned and ordered by `market_id`, not by `user_id`. Schema evolution stays descriptive with JSON (envelope, additive changes within a major, a new major in parallel for breaking changes); not opened as a decision.
- **Correction raised by the AI:** ADR-001, ADR-002 and ADR-005 counted 6 write units per placement and missed the GSI write. Verified in the AWS docs: index writes are charged separately (1 per entry up to 1 KB, 2 if an indexed key changes), and GSI write capacity shortfalls throttle the base table. New figures: placement 7, settlement 7, re-settlement 9, burst about 84k WRU/s, combined worst case about 140k WRU/s. Also verified: stream records of one transaction can arrive separately, so every public event is derived from a single item.
- **Balance key per currency (A-09), decided by Nicolás 2026-12-10:** `SK balance#<currency>` (`balance#MXN` today); place and settle validate that the bet's currency matches an existing account (`currency_mismatch`). Reason: cheap now, expensive later, because a second currency is expected within 12 months. Earlier wording ("not yet in the key") is superseded. Edited: data-and-events, ADR-001, ADR-002, ADR-006 (one line), architecture, assumptions A-04 and A-09.
- **Weakest point:** whether the GSI write inside a transaction is doubled is not stated in the docs (P-18); the intraday house balance is approximate.

### Operations: compute and SLO (P-14)

- **O-1 placement compute, options:** (A) ECS Fargate long-lived services, which keep the odds feed in memory; (B) Lambda, where each environment would need a feed subscription or an external odds cache; (C) EKS, a cluster to operate for 6 engineers. AI recommendation A (about 80%).
- **O-2 async workers compute, options:** (A) Lambda with SQS and Kinesis event sources, with the rate cap as maximum concurrency x goroutines; (B) Fargate, with idle tasks or a slow scale from zero; (C) mixed, two deployment models in one flow. AI recommendation A (about 65%).
- **O-3 SLO (P-14), options:** (A) every non-accepted placement counts, which burns budget on every goal; (B) only system failures count, plus stale-odds rejections caused by us; (C) exclude all stale-odds rejections, which hides our own lag. AI recommendation B (about 60%).
- **Decision (Nicolás):** A, A, B. Adjustment to O-3: provider timestamps are not used, consistent with ADR-006. Our lag is measured with our own clocks, from entry into our ingestion to arrival in the node's cache. Over the threshold, the stale rejection counts against our SLO; otherwise it goes to the provider's market availability SLI.
- **Verified in the AWS docs:** warm throughput can be raised per table and per GSI, is charged, and cannot be lowered afterwards, so pre-warming is a one-off. The default on-demand quota is 40,000 read and 40,000 write request units per table, adjustable, which must be raised above about 140k writes and about 120k reads.
- **Weakest point:** Lambda's scale-up speed on SQS is not verified; cost depends on a volume we do not know (A-10).

### U-1: How `user_seq` is assigned (found while writing the specs)

- **Problem:** ADR-003 orders events per user by `user_seq`, incremented on the balance item, but every ledger item needs the value too, and DynamoDB cannot return an incremented value inside a transaction.
- **Options:** (A) optimistic: strongly consistent read of the balance, write with condition `user_seq = :read`, retry the loop on failure; (B) the balance item carries `user_seq` plus a summary of the last transaction, and the translator derives events from the balance image, which breaks "one event from one ledger item"; (C) no per-user sequence, consumers order by other means, which loses gap detection. AI recommendation A (about 70%).
- **Decision (Nicolás, 2026-12-10):** A, with two adjustments. (1) The read picks the error: placement returns `currency_mismatch` or `insufficient_funds` from it before writing; the condition still protects correctness, and if it fails anyway the loop re-reads. (2) Settlement serializes bets of the same user within a batch, to avoid self-inflicted conflicts; cross-batch conflicts are handled by the retry loop. Recorded in ADR-003 and ADR-005.
- **Weakest point:** one more strong read per write (about 12k read units/s at the burst) and its latency inside p99; retries under same-user concurrency.

### U-2: Ordering scope of `user_seq` (found by the tests after A-09)

- **Problem:** A-09 put the currency in the balance key, and U-1 keeps `user_seq` on the balance item. So each currency has its own sequence, while ADR-003 and data-and-events promised order "per user". The mismatch showed in `TestSettleBet_CreditsCurrencyStoredOnBet`: the USD sequence advanced while MXN stayed at 1.
- **Options:** (A) the guarantee is per `(user_id, currency, user_seq)`; `user_id` stays the partition key, so both currencies share a shard; (B) a per-user sequence item, which adds an item and about 1 to 2 write units per transaction for a case that does not exist yet; (C) defer, which goes against "cheap now, expensive later". AI recommendation: A (75%).
- **Decision (Nicolás, 2026-12-10):** A. Recorded in ADR-003 and data-and-events (ordering row, gap detection, envelope `currency`), and every ledger item carries a `currency` attribute. Test: `TestUserSeq_IndependentPerCurrency`.
- **Why (3 lines):**
  - Balances in different currencies are independent.
  - No atomic transaction crosses two currencies, so one sequence per balance is enough for gap detection.
  - A per-user item would add a write to every transaction to protect a case that does not exist.
- **Weakest point:** a future currency-conversion transaction would touch two balances with two sequences, and this guarantee would need revisiting.

### U-3: Where a replay is detected (adjustment by Nicolás, 2026-12-10)

- **Problem:** the optimistic loop (U-1) reads the balance before writing. A retry of a bet that already spent the funds would read "insufficient funds" and return the wrong answer instead of the original bet.
- **Adjustment (Nicolás):** the idempotency item `tx#place#<user>#<key>` is looked up only on the rejection path (odds, funds, currency), and after a failed write the per-item cancellation reasons say whether the ledger item failed its `attribute_not_exists`, which means the key is already committed. There is no generic re-read after a cancellation. Recorded in ADR-003 and in task 01 (flow step 3).
- **Why (3 lines):**
  - A committed key can only matter when the new attempt is rejected or its write fails the ledger condition.
  - The success path pays nothing extra.
  - The condition on the ledger item still guarantees one write per key; the lookup only chooses the answer.
- **Weakest point:** it relies on per-item cancellation reasons, which DynamoDB Local returns (verified there, to verify on the service), and the extra read happens exactly on the rejection path, which is frequent during a goal.

### U-4: Market event IDs and the corrected-market event (decision by Nicolás, 2026-12-11)

- **Problem:** the market dedupe key was `event_id` = `result#<market>#<version>`, so `market.result_received`, `market.result_corrected` and `market.settled` of the same version shared one ID, and a consumer deduplicating by `event_id` would drop distinct events. Also, `market.result_corrected` carried `affected_bets`, which its source item `result#<version>` does not hold, against "every public event is derived from a single item".
- **Decision (Nicolás):** append the event type: `result#<market>#<version>#<type>`, where `<type>` is the event type without the `market.` prefix (`result_received`, `result_corrected`, `settled`); remove `affected_bets`, and consumers that need the count derive it from their own `bet.settlement_corrected` events.
- **Why:** dedupe by `event_id` must not drop distinct market events of the same version; the corrected event stays derivable from one item.
- **Archive:** Firehose delivers to S3 with GZIP compression (configuration, not a design change); the compression ratio, 2:1, is an unmeasured assumption (`data-and-events.md`, cost math).

---

## Pending by section

Items deliberately deferred to the section where they belong.

| ID | Item | Goes to | Origin |
|----|------|---------|--------|
| P-01 | Odds representation in Go (decimal library vs scaled `int64`) | D-04 (resolved: scaled `int64` x10^4) | D-01 |
| P-02 | Ledger retention, hot window and archive (e.g. S3 Object Lock); volume is unknown (A-10) | data-and-events.md (resolved: 7 days in Kinesis, S3 Object Lock 5 years, hot window H) | D-01 |
| P-03 | How and how often the house balance is computed from insert-only postings | data-and-events.md (resolved: daily official via Athena, indicative intraday) | D-01 |
| P-04 | About 6 row writes per placement, about 72k/s at burst, as an input to the database choice | D-02 (resolved: 3 items, 6 write units per placement) | D-01 |
| P-05 | Cost formula for DynamoDB vs volume, with the 500 bets/s average marked as an assumption; verify on-demand and provisioned prices | operations.md (resolved: DynamoDB request cost from the brief rates, 200/s assumed average and 4,000/s upper bound; no daily volume invented) | D-02 |
| P-06 | Pre-warming before scheduled big matches (table and GSI); verify the DynamoDB warm throughput feature and on-demand scaling limits in AWS docs | operations.md (resolved: warm throughput is one-off and cannot be lowered; quotas must be raised) | D-02 |
| P-07 | Load test of placement plus settlement at about 20k transactions/s as rollout validation (no benchmark in this submission) | operations.md (resolved: described as rollout validation) | D-02 |
| P-08 | Outbox: DynamoDB Streams vs a separate outbox table | D-03 (resolved: Kinesis Data Streams for DynamoDB) | D-02 |
| P-09 | GSI lag at market suspension: a bet accepted just before suspension must not be left unsettled (eventually consistent market GSI) | D-05 (resolved: stream safety net plus 0-open-bets check) | D-02 |
| P-10 | Transport to consumers (Kinesis fan-out vs EventBridge vs SNS/SQS), public event catalog and schema versioning | data-and-events.md (resolved: public Kinesis stream, user events by `user_id`, market events by `market_id`) | D-03 |
| P-11 | Cost formula for Kinesis Data Streams (shards, 7-day retention) plus DynamoDB change data capture units; verify prices | operations.md (resolved: priced at 200 bets/s, on-demand Standard assumed, 6 CDC units per bet; formulas in data-and-events.md) | D-03 |
| P-12 | Corrections must move a bet out of `settled` (e.g. `settled` to `resettled`) without breaking the `open` to `settled` guard | D-06 (resolved: the guard becomes the result version, `effective_version` on the bet) | D-03 |
| P-13 | Alerting for deposit ID with a different amount and result version with different content | operations.md (resolved: alarms table) | D-03 |
| P-14 | Whether placements rejected for stale odds or suspended markets count against the 99.95% placement availability SLO | operations.md (resolved: only system failures and our own odds lag count) | D-04 |
| P-15 | Alarms for settlement: market not at 0 open bets 5 minutes after the result, settlement DLQ depth, Kinesis `IteratorAge` | operations.md (resolved: alarms table) | D-05 |
| P-16 | GSI must include settled bets so corrections can find them; event schemas for `market.result_corrected`, `bet.settlement_corrected`, `balance.went_negative` | data-and-events.md (resolved: one GSI with all bets; event schemas in the catalog) | D-06 |
| P-17 | Alarms for corrections: re-settlement not finished, negative balances count and amount | operations.md (resolved: alarms table) | D-06 |
| P-18 | Measure with `ReturnConsumedCapacity` whether the GSI write inside a transaction costs 1 or 2 write units; pre-warm GSI write capacity separately | operations.md (load test, P-07) (resolved: measured in the load test) | data-and-events |

---

## Conflicts in the brief

| ID | Conflict | Quotes | Status |
|----|----------|--------|--------|
| C-01 | Fast settlement vs result corrections | "95% of a market's bets within 60 seconds of the result" vs "the provider occasionally corrects a result it already sent" and "Money is never lost, created, or paid twice" | Resolved by D-06 (version guard, reversal plus new settlement); business rules in A-02 |
| C-02 | Fresh odds vs placement latency and availability | "An external odds service is the source of truth for prices, and prices change many times per second" vs "p99 under 400 ms" and "99.95%" | Resolved by D-04 / ADR-004 (accept equal or better odds, fail closed on stale, in-memory feed) |
| C-03 | Immutable records vs corrections | "Records are immutable" means corrections must be compensating entries, never updates | Resolved by D-01 / ADR-001 (immutable records, compensating entries, never updates) |
| C-04 | Goal burst and settlement hit the same wallets at the same time | "12,000 per second for about 60 seconds" after a goal; a goal also resolves live markets; see N-01 | Resolved by D-05 (rate cap, pre-warming, minimal brake) |
| C-05 | Constant balance reads vs consistency and cost | "roughly 20 for every bet placed": 80k reads/s sustained, 240k reads/s in a burst | Resolved by A-08 and `docs/data-and-events.md` (displayed balance may lag about 1 s, eventually consistent; placement uses strong consistency) |
| C-06 | Availability target vs team size and cost | "99.95%" (about 21.6 min/month) vs "6 backend engineers build and run this" and "Infrastructure cost matters"; "during live events" is not defined | Resolved by O-1, O-2, O-3 in `docs/operations.md` (compute split, SLO counting system failures only; cost still matters) |
| C-07 | Withdrawals vs corrections | Withdrawing freshly settled winnings makes C-01 worse | Resolved by D-06 (negative balance as debt); business rules in A-02, A-05 |

---

## Assumptions (gaps in the brief)

Ordered by impact on the design. Each assumption is **Proposed** until Nicolás confirms it.

| ID | Gap | Proposed assumption | What we would have asked | Status |
|----|-----|---------------------|--------------------------|--------|
| A-01 | Bet types | Single bets only; parlays out of scope, but the bet model must not block them (a bet references a list of selections) | Do you offer parlays/accumulators today or soon? | Proposed |
| A-02 | Correction policy | Corrections can arrive at any time; we re-settle with compensating ledger entries; a user balance may go negative after a clawback and is recovered from future credits | Is there a maximum correction window? May we claw back paid winnings? Is a negative balance allowed? Does the provider send a version or sequence number per result? If a debt is not recovered, who absorbs the loss and after how long is it written off? Can a pending withdrawal be cancelled to cover a correction? | Proposed |
| A-03 | Odds acceptance | Reject when the price moved against the user beyond the quoted price; accept when equal or better. The odds service pushes prices (stream) | What is the business rule when odds move between quote and acceptance? Is there a tolerance? Is the odds service push or request/response, and what is its SLA? | Proposed |
| A-04 | Balance composition | One real-money balance per user and currency (`balance#<currency>`), only MXN today; bonus funds out of scope but the ledger supports more account types | Is bonus money separate from real money, and in what order is it consumed? Can a user hold more than one currency? | Proposed |
| A-05 | Withdrawal flow | Withdrawal reserves funds immediately (pending), then completes or is released on provider callback | What are the withdrawal states? Do we get failure callbacks? Can winnings be withdrawn right after settlement? | Proposed |
| A-06 | Deposit reversals | Each confirmation carries a stable unique provider ID; chargebacks exist and are posted as reversal entries | Does the confirmation carry a unique stable ID? Can deposits be reversed later? | Proposed |
| A-07 | Void rules and limits | Voids come from the results provider or an operator action; no dead heat or partial voids; stake and payout limits are enforced by risk before or at placement | Who can void? Do dead heat or partial voids exist? Who enforces stake and max payout limits? | Proposed |
| A-08 | Displayed balance freshness | Displayed balance may lag by up to about 1 second; the balance used at placement is always strongly consistent | Is a slightly stale displayed balance acceptable? How stale? | Proposed |
| A-09 | Regulation and second currency | Regulatory reporting is consumed asynchronously from our events; the second country may require its own data residency, so currency is stored on every posting and balance item (ADR-001) and is part of the balance key (`balance#<currency>`, decided 2026-12-10); a second currency is a new item, not a migration | What does the regulator need and how fast? Does the second currency mean a new country with data residency rules? | Proposed |
| A-10 | Traffic shape | Daily volume unknown; we size for peak and burst figures; several popular markets can resolve at the same time at full time | What is daily volume? How many popular markets resolve at once? How is 99.95% measured? | Proposed |
| A-11 | Consumer guarantees | Consumers need per-(user, currency) and per-market ordering, not global ordering, and want replay of recent history | Does any consumer need global order? How far back do they need to replay? | Proposed |
| A-13 | Payout rounding | Payouts (stake x odds) are rounded down to the minor unit (centavo) | What is the rounding rule for payouts, and who keeps the remainder? | Proposed |
| A-14 | Ledger retention layout | 5-year retention is met with a hot ledger plus an immutable archive; sizing deferred to operations (P-02) | What daily volume should we plan for? Which archive formats does the regulator accept? | Proposed |
| A-15 | Predictable bursts | High-traffic matches are scheduled and known in advance, so capacity can be pre-warmed; DynamoDB warm throughput is a permanent floor, so unscheduled spikes up to it are covered; Fargate pre-scaling covers only scheduled matches (corrected in operations) | Do you have a calendar of high-traffic events? How often do unscheduled spikes happen? | Proposed |
| A-16 | Live bet delay | No in-play acceptance delay; past-posting is prevented by market suspension plus the odds freshness threshold, keeping p99 under 400 ms | Do you apply an in-play bet delay today? If so, how long, and does the 400 ms p99 exclude it? | Proposed |
| A-17 | Odds freshness threshold | Configurable per market type (live vs pre-match); the value is set by Draftea, not by us | What maximum odds age is acceptable for live and for pre-match markets? | Proposed |
| A-12 | Bets per user per market | Unknown; credits for the same user in the same market can be coalesced into one balance write | How many bets does a typical user hold on one market? | Proposed |
| A-18 | House exposure in real time | The exact house balance is computed daily; intraday figures are approximate | Does risk or finance need exact house exposure in real time? | Proposed |
| A-19 | Minimum odds | Odds below 1.0000 (10^4) are rejected at placement, so winnings are never negative (ADR-004) | What is the minimum odds value you accept? | Proposed |

---

## Analysis notes

### N-01: Settlement write rate for one popular market

- Open bets: 500,000. SLO: 95% within 60 s, so 475,000 bets in 60 s ≈ **7.9k bet state writes/s**, regardless of outcome.
- User balance credits only for winners and voids:
  - 50% winners: ≈ 4.0k balance writes/s.
  - Favourite wins, 80% winners: ≈ 6.3k balance writes/s.
  - Whole market voided: 100% refunds, ≈ **7.9k balance writes/s** (worst case).
- Losers do not touch the available balance, but if stakes are held in a pending account they still produce a ledger posting (pending to house).
- Conclusion: size settlement for the full-void case, not the average. Winner ratio reduces wallet contention, not total write throughput. Per-user coalescing (A-12) can reduce balance writes further.
- This can overlap with the goal burst (12k placements/s), see C-04.
