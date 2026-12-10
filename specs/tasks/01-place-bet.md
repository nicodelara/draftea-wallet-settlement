# Task 01: Place a bet

## Goal

Accept or reject one bet. On acceptance, one `TransactWriteItems` debits the stake into pending stakes, appends the ledger transaction and creates the bet. It must be safe under concurrent bets on one balance, client retries and a currency mismatch.

ADRs: [001](../../docs/decisions/ADR-001-ledger-source-of-truth.md), [002](../../docs/decisions/ADR-002-dynamodb-atomic-placement.md), [003](../../docs/decisions/ADR-003-idempotency-and-outbox.md), [004](../../docs/decisions/ADR-004-odds-policy.md). Data model: `docs/data-and-events.md`. Read `specs/guardrails.md` first.

Out of scope: odds cache, rejection records (`rej#`), HTTP, deposits (a test fixture seeds accounts).

## Interfaces

```go
// internal/ledger
type Currency string // ISO 4217, three upper-case letters
type Cents int64
type Posting struct { Account string; Currency Currency; Amount Cents } // signed change of that account
func CheckZeroSum(ps []Posting) error // sums per currency
func AddCents(a, b Cents) (Cents, error) // returns ErrOverflow

// internal/odds
type Odds int64 // x10^4: 1.8333 is 18333
type Offer struct{ Odds Odds; Version int64 }
type Quote struct{ Odds Odds; Version int64; Suspended bool; ReceivedAt time.Time }
func Decide(o Offer, q Quote, now time.Time, maxAge time.Duration) (accepted Odds, err error)
func Payout(stake ledger.Cents, o Odds) (ledger.Cents, error) // floor(stake*o/10^4), ErrOverflow

// internal/bet
type PlaceRequest struct {
  UserID, ClientKey, MarketID, Selection string
  Currency ledger.Currency; Stake ledger.Cents; Offer odds.Offer
}
type Bet struct { ID, UserID, MarketID, Selection string; Currency ledger.Currency
  Stake ledger.Cents; Odds odds.Odds; OddsVersion int64; Status string /* "open" */ }
type QuoteSource interface{ Quote(marketID, selection string) (odds.Quote, bool) }
type PlaceStore interface {
  Place(ctx context.Context, p PlacementPlan) (b Bet, replayed bool, err error)
}
func (p *Placer) Place(ctx context.Context, r PlaceRequest) (b Bet, replayed bool, err error)
```

Errors (sentinels, `errors.Is`): `ErrInvalidAmount` (stake <= 0), `ErrInvalidOdds` (odds < 10^4; minimum odds is an assumption, to confirm with Draftea), `ErrOverflow` (stake x odds does not fit `int64`), `ErrOddsWorse` (carries current odds), `ErrMarketUnavailable` (suspended or quote older than `maxAge`, A-17), `ErrInsufficientFunds`, `ErrCurrencyMismatch` (no balance item in the bet's currency), `ErrIdempotencyKeyReuse`, `ErrContention` (retryable with the same key).

## Flow

1. Validate amounts. Reject if `Payout(stake, odds)` overflows, so settlement can never overflow.
2. `odds.Decide`: same version accepts the offered odds; different version accepts the current odds if equal or better for the user, rejects if worse; a suspended or stale quote rejects. Stale means age > `maxAge`. If it rejects, first look up `tx#place#<user>#<key>`: if it exists, return that bet as a replay.
3. `PlaceStore.Place` reads the balance (`ConsistentRead`), builds the transaction, commits. On cancellation it classifies by re-reading, in this order: (a) the ledger transaction exists: same `request_hash` returns the stored bet with `replayed = true`, a different hash is `ErrIdempotencyKeyReuse`; (b) the balance item is missing: `ErrCurrencyMismatch`; (c) `available < stake`: `ErrInsufficientFunds`; (d) otherwise `user_seq` moved or a transaction conflict: retry with jitter up to `MaxAttempts` (configuration), then `ErrContention`.

## DynamoDB items (one `TransactWriteItems`, table `wallet`)

| Item | Key | Write | Condition |
|---|---|---|---|
| Balance | `user#<id>` / `balance#<bet currency>` | `SET available = available - :stake, pending_stakes = pending_stakes + :stake, user_seq = :next` | `attribute_exists(PK) AND available >= :stake AND user_seq = :read` |
| Ledger tx | `user#<id>` / `tx#place#<user>#<key>` | Put: `user_seq = :next`, `type = place`, `bet_id`, `request_hash`, postings `user:available -stake` and `user:pending_stakes +stake` (same currency), `created_at` | `attribute_not_exists(PK)` |
| Bet | `bet#<id>` / `bet` | Put: all bet fields, `status = open`, `gsi_pk = market#<m>#<shard>`, `gsi_sk = bet#<id>` | `attribute_not_exists(PK)` |

`request_hash` is SHA-256 over market, selection, currency, stake and offered odds and version. The shard is a hash of the bet ID modulo the shard count, a configuration value. `user_seq` is assigned by optimistic concurrency because DynamoDB cannot return an incremented value inside a transaction (ADR-001 and ADR-003 do not say how it is assigned; this task decides optimistic concurrency, to be confirmed).

## Acceptance criteria

| # | Given / When / Then | Test |
|---|---|---|
| P-1 | Given one MXN balance of 1,000 and 50 goroutines each placing stake 100 with different keys, then exactly 10 are accepted and 40 get `ErrInsufficientFunds` (none `ErrContention` with `MaxAttempts` raised for the test); `available` is 0, never below; `pending_stakes` is 1,000. | `TestPlaceBet_ConcurrentBetsNeverOverdraw` (integration) |
| P-2 | Given P-1 finished, then ledger postings sum to zero per currency and the balance equals the sum of the user's postings (seed deposit included). | `TestPlaceBet_LedgerZeroSumAndProjectionMatches` (integration) |
| P-3 | Given an accepted bet, when the same key and payload are sent again, then the same bet is returned with `replayed = true` and nothing new is written, even if the balance is now exhausted or the odds have moved worse (subtests). | `TestPlaceBet_ReplayReturnsOriginal` (integration) |
| P-4 | Given an accepted bet, when the same key comes with another stake, then `ErrIdempotencyKeyReuse` and nothing is written. | `TestPlaceBet_SameKeyDifferentPayloadRejected` (integration) |
| P-5 | When 20 goroutines send the same key and payload at once, then one bet and one ledger transaction exist, all calls return the same bet ID, and the stake is debited once. | `TestPlaceBet_ConcurrentSameKeyWritesOnce` (integration) |
| P-6 | Given a user with only an MXN balance, when a USD bet is placed, then `ErrCurrencyMismatch`, no bet, no ledger transaction, no USD balance item is created and MXN is unchanged. | `TestPlaceBet_CurrencyMismatchRejected` (integration) |
| P-7 | Given MXN and USD balances, when a USD bet is placed, then only the USD balance changes. | `TestPlaceBet_DebitsBalanceOfBetCurrency` (integration) |
| P-8 | When funds are insufficient, then no bet and no ledger transaction exist (all or nothing). | `TestPlaceBet_InsufficientFundsWritesNothing` (integration) |
| P-9 | Odds rule table: same version accepts offered odds; better or equal accepts current odds; worse rejects with current odds; suspended rejects; age > `maxAge` rejects, age == `maxAge` accepts. | `TestOddsDecide` (unit) |
| P-10 | Payout is floor division, matches `math/big` on random inputs, and returns `ErrOverflow` instead of wrapping; non-positive stake and odds below 10^4 are rejected. | `TestPayoutFloorAndOverflow`, `FuzzPayoutMatchesBigInt`, `TestPlaceRejectsInvalidAmounts` (unit) |

## Test harness

- `src/docker-compose.yml`: service `amazon/dynamodb-local` (default port 8000, in-memory); dummy AWS credentials and region in the test environment.
- `make test` runs unit tests with `go test -race ./...`; `make test-integration` starts compose and runs `go test -race -tags=integration ./...` with `DYNAMODB_ENDPOINT` set.
- Integration tests call `t.Skip` when `DYNAMODB_ENDPOINT` is unset, so `make test` never needs Docker.
- Each integration test creates its own table (`wallet_<random>`, with the `by_market` GSI, on-demand) and deletes it in cleanup. Test fixtures seed accounts with a `deposit#seed-...` ledger transaction (`user:available` +X, `external:deposits` -X) so zero-sum holds from the start.
- **Known limit:** DynamoDB Local may not reproduce production throttling or transaction-conflict behaviour exactly (to verify). These tests prove the condition logic (no overdraft, idempotency, atomicity), not contention at 12k/s. Contention is covered by the load test in `docs/operations.md`.
