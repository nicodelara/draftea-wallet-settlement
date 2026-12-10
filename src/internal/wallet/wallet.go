// Package wallet holds the balance projection and its errors (ADR-001, ADR-002, ADR-006).
package wallet

import (
	"errors"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

var (
	ErrInsufficientFunds = errors.New("insufficient_funds")
	// ErrCurrencyMismatch: the user has no balance item in the bet's currency (A-09).
	ErrCurrencyMismatch = errors.New("currency_mismatch")
	// ErrContention: the optimistic loop ran out of attempts (U-1). Retryable with the same key.
	ErrContention = errors.New("contention, retry")
)

// Balance is the projection kept in the same transaction as the postings.
// UserSeq numbers the transactions on this balance item (U-1).
type Balance struct {
	UserID        string
	Currency      ledger.Currency
	Available     ledger.Cents
	PendingStakes ledger.Cents
	UserSeq       int64
}

// Apply computes the balance after the deltas, refusing to wrap (G-02).
// It does not check funds: the caller decides, and the DynamoDB condition protects.
func (b Balance) Apply(dAvailable, dPending ledger.Cents) (Balance, error) {
	a, err := ledger.AddCents(b.Available, dAvailable)
	if err != nil {
		return b, err
	}
	p, err := ledger.AddCents(b.PendingStakes, dPending)
	if err != nil {
		return b, err
	}
	b.Available, b.PendingStakes = a, p
	return b, nil
}
