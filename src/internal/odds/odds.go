// Package odds holds the odds representation, the acceptance rule and the payout (ADR-004).
package odds

import (
	"errors"
	"math"
	"math/bits"
	"time"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

// Odds are decimal odds scaled by 10^4: 1.8333 is 18333 (ADR-004).
type Odds int64

const Scale = 10_000

// MinOdds: below 1.0000 the winnings would be negative (A-19).
const MinOdds Odds = Scale

var (
	ErrInvalidOdds       = errors.New("invalid odds")
	ErrOddsWorse         = errors.New("odds worse than offered")
	ErrMarketUnavailable = errors.New("market unavailable")
)

// WorseError carries the current odds back to the client.
type WorseError struct{ Current Quote }

func (e *WorseError) Error() string        { return ErrOddsWorse.Error() }
func (e *WorseError) Is(target error) bool { return target == ErrOddsWorse }

// Offer is what the client saw.
type Offer struct {
	Odds    Odds
	Version int64
}

// Quote is the node's latest copy of the feed for one selection. ReceivedAt is our clock (operations.md, O-3).
type Quote struct {
	Odds       Odds
	Version    int64
	Suspended  bool
	ReceivedAt time.Time
}

// Decide applies ADR-004 and returns the odds the bet is accepted at.
// The rule is "current >= offered, accept at current". With the same version this
// accepts the offered odds; a client claiming better odds than the quote is rejected,
// so the version is never trusted on its own (G-11).
func Decide(o Offer, q Quote, now time.Time, maxAge time.Duration) (Odds, error) {
	if o.Odds < MinOdds {
		return 0, ErrInvalidOdds
	}
	// Fail closed: a suspended or stale market rejects (A-17). Stale means strictly older than maxAge.
	if q.Suspended || q.Odds < MinOdds || now.Sub(q.ReceivedAt) > maxAge {
		return 0, ErrMarketUnavailable
	}
	if q.Odds < o.Odds {
		return 0, &WorseError{Current: q}
	}
	return q.Odds, nil
}

// Payout is floor(stake * odds / 10^4), the total returned to the user including the stake.
// The product is computed in 128 bits, so it never wraps (G-02).
func Payout(stake ledger.Cents, o Odds) (ledger.Cents, error) {
	if stake <= 0 {
		return 0, ledger.ErrInvalidAmount
	}
	if o < MinOdds {
		return 0, ErrInvalidOdds
	}
	hi, lo := bits.Mul64(uint64(stake), uint64(o))
	if hi >= Scale { // the quotient would not fit in 64 bits (and Div64 would panic)
		return 0, ledger.ErrOverflow
	}
	q, _ := bits.Div64(hi, lo, Scale)
	if q > math.MaxInt64 {
		return 0, ledger.ErrOverflow
	}
	return ledger.Cents(q), nil
}
