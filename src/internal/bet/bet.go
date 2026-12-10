// Package bet implements placement (task 01; ADR-002, ADR-003, ADR-004).
package bet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
)

var (
	ErrIdempotencyKeyReuse = errors.New("idempotency key reused with another payload")
	ErrInvalidRequest      = errors.New("invalid request")
)

type PlaceRequest struct {
	UserID, ClientKey, MarketID, Selection string
	Currency                               ledger.Currency
	Stake                                  ledger.Cents
	Offer                                  odds.Offer
}

type Bet struct {
	ID, UserID, MarketID, Selection string
	Currency                        ledger.Currency
	Stake                           ledger.Cents
	Odds                            odds.Odds
	OddsVersion                     int64
	Status                          string // "open" or "settled"
	Outcome                         string // empty while open
	Payout                          ledger.Cents
	EffectiveVersion                int64 // 0 means absent: the bet was never settled (ADR-006)
	CreatedAt                       time.Time
}

// PlacementPlan is everything the store needs to write; it holds no AWS types.
type PlacementPlan struct {
	Bet         Bet
	ClientKey   string
	TxID        string
	RequestHash string
	Postings    []ledger.Posting
}

type QuoteSource interface {
	Quote(marketID, selection string) (odds.Quote, bool)
}

type PlaceStore interface {
	// Place writes balance, ledger transaction and bet in one transaction, or returns
	// the stored bet with replayed=true when the key was already committed.
	Place(ctx context.Context, p PlacementPlan) (b Bet, replayed bool, err error)
	// FindPlacement looks up a committed placement by its key.
	FindPlacement(ctx context.Context, userID, clientKey string) (b Bet, requestHash string, found bool, err error)
}

type Placer struct {
	Store  PlaceStore
	Quotes QuoteSource
	MaxAge time.Duration // odds freshness threshold, set by Draftea (A-17)
	Now    func() time.Time
	NewID  func() string
}

// Place accepts or rejects one bet.
func (p *Placer) Place(ctx context.Context, r PlaceRequest) (Bet, bool, error) {
	if err := validate(r); err != nil {
		return Bet{}, false, err
	}
	// Reject before anything else if even the offered odds could overflow the payout.
	if _, err := odds.Payout(r.Stake, r.Offer.Odds); err != nil {
		return Bet{}, false, err
	}
	now := p.Now()
	accepted, err := odds.Odds(0), odds.ErrMarketUnavailable
	if q, ok := p.Quotes.Quote(r.MarketID, r.Selection); ok {
		accepted, err = odds.Decide(r.Offer, q, now, p.MaxAge)
	}
	if err == nil {
		// Accepted odds can be higher than offered; settlement must never overflow.
		_, err = odds.Payout(r.Stake, accepted)
	}
	if err != nil {
		// A retry of a committed bet must get the original answer even if the odds moved (ADR-003).
		return p.rejectUnlessReplay(ctx, r, err)
	}
	b := Bet{
		ID: p.NewID(), UserID: r.UserID, MarketID: r.MarketID, Selection: r.Selection,
		Currency: r.Currency, Stake: r.Stake, Odds: accepted, OddsVersion: r.Offer.Version,
		Status: "open", CreatedAt: now,
	}
	plan := PlacementPlan{
		Bet: b, ClientKey: r.ClientKey, TxID: ledger.PlaceTxID(r.UserID, r.ClientKey),
		RequestHash: RequestHash(r),
		Postings: []ledger.Posting{
			{Account: ledger.UserAvailable, Currency: r.Currency, Amount: -r.Stake},
			{Account: ledger.UserPending, Currency: r.Currency, Amount: r.Stake},
		},
	}
	if err := ledger.CheckZeroSum(plan.Postings); err != nil {
		return Bet{}, false, err
	}
	return p.Store.Place(ctx, plan)
}

func (p *Placer) rejectUnlessReplay(ctx context.Context, r PlaceRequest, cause error) (Bet, bool, error) {
	b, hash, found, err := p.Store.FindPlacement(ctx, r.UserID, r.ClientKey)
	if err != nil {
		return Bet{}, false, err
	}
	if !found {
		return Bet{}, false, cause
	}
	if hash != RequestHash(r) {
		return Bet{}, false, ErrIdempotencyKeyReuse
	}
	return b, true, nil
}

func validate(r PlaceRequest) error {
	for _, s := range []string{r.UserID, r.ClientKey, r.MarketID, r.Selection} {
		// '#' is the key separator; allowing it would let two keys collide.
		if s == "" || strings.Contains(s, "#") {
			return fmt.Errorf("%w: empty field or '#'", ErrInvalidRequest)
		}
	}
	if !r.Currency.Valid() {
		return ledger.ErrInvalidCurrency
	}
	if r.Stake <= 0 {
		return ledger.ErrInvalidAmount
	}
	if r.Offer.Odds < odds.MinOdds {
		return odds.ErrInvalidOdds
	}
	return nil
}

// RequestHash fingerprints the payload so the same key with another payload is detected (ADR-003).
// Fields are length-prefixed so no separator can make two payloads collide.
func RequestHash(r PlaceRequest) string {
	h := sha256.New()
	for _, s := range []string{r.MarketID, r.Selection, string(r.Currency)} {
		fmt.Fprintf(h, "%d:%s|", len(s), s)
	}
	fmt.Fprintf(h, "%d|%d|%d", r.Stake, r.Offer.Odds, r.Offer.Version)
	return hex.EncodeToString(h.Sum(nil))
}
