# Guardrails

Rules for any agent working on this repo. Each has its reason. If a task seems to need breaking one, stop and report it; do not break it.

| # | Rule | Reason | ADR |
|---|---|---|---|
| G-01 | Never use `float32` or `float64` for money or odds. Amounts are `int64` centavos, odds are `int64` x10^4, payouts are rounded down with integer arithmetic. | Floats lose cents; rounding must be reproducible. | 001, 004 |
| G-02 | Every arithmetic step on amounts or odds is overflow-checked and returns an error. It never wraps. | A silent wrap creates or destroys money. | 001, 004 |
| G-03 | A balance changes only inside the same `TransactWriteItems` as the ledger transaction that explains it. No other code path writes `available` or `pending_stakes`. | Balance and postings must never disagree. | 001, 002 |
| G-04 | The ledger is append-only. Never update or delete a ledger transaction or posting. A correction is a new compensating transaction. | 5-year audit trail and proof that money was neither created nor lost. | 001, 006 |
| G-05 | Every ledger transaction sums to zero per currency (`ledger.CheckZeroSum` runs before any write). | Conservation of money must be checkable. | 001 |
| G-06 | Ledger transaction IDs are deterministic (`place#<user>#<key>`, `settle#<bet>#<version>`, `reverse#<bet>#<version>`, `deposit#<provider_id>`) and written with `attribute_not_exists`. No random IDs for money writes. | The ID is the idempotency guard. | 003 |
| G-07 | Every write path is idempotent: running it twice has the effect of running it once. | The client, the queue and the stream all deliver at least once. | 003, 005 |
| G-08 | A bet's settlement is guarded by `effective_version`: `attribute_not_exists` for the first one, `effective_version = :p AND :p < :v` for a re-settlement. Never settle on `status` alone. | A status-only guard paid twice in the first design. | 006 |
| G-09 | Only the clawback path (a re-settlement that lowers `available`) may write without `available >= amount`. A test asserts this. | Negative balance is allowed only as debt from a correction. | 006 |
| G-10 | Every amount, posting and balance item carries a currency. Balance key is `user#<id>` / `balance#<currency>`. Placement and settlement use the bet's currency and fail if the account does not exist (`ErrCurrencyMismatch`). Never convert or default a currency. | A second currency is expected within 12 months. | 001, 002 |
| G-11 | Never trust a balance or a payout sent by a client or computed outside the transaction. Stake, odds and currency are validated server-side. | Clients can lie and race. | 002, 004 |
| G-12 | `internal/ledger`, `wallet`, `bet`, `odds` and `settlement` import no AWS SDK. Only `internal/store/dynamo` does. | Domain logic must be testable without AWS and replaceable. | architecture |
| G-13 | Dependencies: Go standard library and `aws-sdk-go-v2` only. Any other module needs a written justification in the PR. | Few dependencies means fewer things to defend and to patch. | - |
| G-14 | Tests must try to break an invariant, not only show the happy path. Every integration test ends by running the ledger invariant check (zero-sum per currency; projection equals postings; no negative `pending_stakes`). | A passing happy path proves nothing about races. | 002, 006 |
| G-16 | Event and sequence ordering is per `(user_id, currency, user_seq)`. Never promise or assume an order between a user's currencies. Every ledger item carries `currency`. | Each balance item owns its sequence, and no transaction crosses two currencies (U-2). | 003 |
| G-15 | Do not invent business numbers (limits, thresholds, shard counts, timeouts). Take them from configuration, and mark test values as test values. | They belong to Draftea (assumptions.md). | - |
