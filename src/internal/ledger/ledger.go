// Package ledger holds money types, postings and deterministic transaction IDs (ADR-001, ADR-003).
package ledger

import (
	"errors"
	"fmt"
)

// Currency is an ISO 4217 code. It travels with every amount (A-09).
type Currency string

// Cents is an amount in minor units. Never a float (G-01).
type Cents int64

// Accounts. House accounts have no balance item; their balance is computed from postings (ADR-001).
const (
	UserAvailable    = "user:available"
	UserPending      = "user:pending_stakes"
	HousePayouts     = "house:payouts"
	HouseRevenue     = "house:revenue"
	ExternalDeposits = "external:deposits" // counterparty of a deposit; only used by test fixtures in this slice
)

var (
	ErrOverflow        = errors.New("int64 overflow")
	ErrUnbalanced      = errors.New("postings do not sum to zero")
	ErrInvalidAmount   = errors.New("invalid amount")
	ErrInvalidCurrency = errors.New("invalid currency")
)

// Valid reports whether c looks like an ISO 4217 code: three upper-case letters.
func (c Currency) Valid() bool {
	if len(c) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return false
		}
	}
	return true
}

// Posting is the signed change of one account's balance.
type Posting struct {
	Account  string
	Currency Currency
	Amount   Cents
}

// AddCents adds without wrapping (G-02).
func AddCents(a, b Cents) (Cents, error) {
	s := a + b
	if (b > 0 && s < a) || (b < 0 && s > a) {
		return 0, ErrOverflow
	}
	return s, nil
}

// CheckZeroSum verifies that the postings of one transaction sum to zero per currency (G-05).
func CheckZeroSum(ps []Posting) error {
	if len(ps) < 2 {
		return fmt.Errorf("%w: %d postings", ErrUnbalanced, len(ps))
	}
	sums := map[Currency]Cents{}
	for _, p := range ps {
		if !p.Currency.Valid() {
			return fmt.Errorf("%w: %q", ErrInvalidCurrency, p.Currency)
		}
		s, err := AddCents(sums[p.Currency], p.Amount)
		if err != nil {
			return err
		}
		sums[p.Currency] = s
	}
	for c, s := range sums {
		if s != 0 {
			return fmt.Errorf("%w: %s %d", ErrUnbalanced, c, s)
		}
	}
	return nil
}

// Negate returns the reversal of ps: the same postings with the opposite sign (ADR-006).
func Negate(ps []Posting) []Posting {
	out := make([]Posting, len(ps))
	for i, p := range ps {
		out[i] = Posting{Account: p.Account, Currency: p.Currency, Amount: -p.Amount}
	}
	return out
}

// Deterministic transaction IDs: the ID is the idempotency guard (ADR-003, G-06).
func PlaceTxID(userID, clientKey string) string { return "place#" + userID + "#" + clientKey }
func SettleTxID(betID string, v int64) string   { return fmt.Sprintf("settle#%s#%d", betID, v) }
func ReverseTxID(betID string, v int64) string  { return fmt.Sprintf("reverse#%s#%d", betID, v) }
func DepositTxID(providerID string) string      { return "deposit#" + providerID }
