package bet

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
)

type failStore struct{ t *testing.T }

func (s failStore) Place(context.Context, PlacementPlan) (Bet, bool, error) {
	s.t.Fatal("store must not be called for an invalid request")
	return Bet{}, false, nil
}
func (s failStore) FindPlacement(context.Context, string, string) (Bet, string, bool, error) {
	return Bet{}, "", false, nil
}

type fixedQuote odds.Quote

func (q fixedQuote) Quote(string, string) (odds.Quote, bool) { return odds.Quote(q), true }

// PL-10
func TestPlaceRejectsInvalidAmounts(t *testing.T) {
	now := time.Now()
	p := &Placer{Store: failStore{t}, MaxAge: time.Second, Now: func() time.Time { return now }, NewID: func() string { return "b1" },
		Quotes: fixedQuote{Odds: 20000, Version: 1, ReceivedAt: now}}
	ok := PlaceRequest{UserID: "u1", ClientKey: "k1", MarketID: "m1", Selection: "home", Currency: "MXN", Stake: 100, Offer: odds.Offer{Odds: 20000, Version: 1}}
	cases := []struct {
		name string
		mod  func(*PlaceRequest)
		want error
	}{
		{"zero stake", func(r *PlaceRequest) { r.Stake = 0 }, ledger.ErrInvalidAmount},
		{"negative stake", func(r *PlaceRequest) { r.Stake = -100 }, ledger.ErrInvalidAmount},
		{"odds below 1.0000 (A-19)", func(r *PlaceRequest) { r.Offer.Odds = 9999 }, odds.ErrInvalidOdds},
		{"payout overflows int64", func(r *PlaceRequest) { r.Stake = math.MaxInt64/2 + 1 }, ledger.ErrOverflow},
		{"lower-case currency", func(r *PlaceRequest) { r.Currency = "mxn" }, ledger.ErrInvalidCurrency},
		{"key separator in client key", func(r *PlaceRequest) { r.ClientKey = "a#b" }, ErrInvalidRequest},
		{"empty user", func(r *PlaceRequest) { r.UserID = "" }, ErrInvalidRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ok
			c.mod(&r)
			if _, _, err := p.Place(context.Background(), r); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}

// Accepted odds above the offered ones are re-checked for overflow.
func TestPlaceRejectsOverflowAtAcceptedOdds(t *testing.T) {
	now := time.Now()
	p := &Placer{Store: failStore{t}, MaxAge: time.Second, Now: func() time.Time { return now }, NewID: func() string { return "b1" },
		Quotes: fixedQuote{Odds: math.MaxInt64, Version: 2, ReceivedAt: now}}
	r := PlaceRequest{UserID: "u1", ClientKey: "k1", MarketID: "m1", Selection: "home", Currency: "MXN", Stake: 1 << 40, Offer: odds.Offer{Odds: 20000, Version: 1}}
	if _, _, err := p.Place(context.Background(), r); !errors.Is(err, ledger.ErrOverflow) {
		t.Fatalf("got %v, want overflow", err)
	}
}
