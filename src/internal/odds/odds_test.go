package odds

import (
	"errors"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

// PL-9
func TestOddsDecide(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	maxAge := 2 * time.Second // test value (A-17)
	q := func(o Odds, v int64) Quote { return Quote{Odds: o, Version: v, ReceivedAt: now} }
	cases := []struct {
		name  string
		offer Offer
		quote Quote
		want  Odds
		err   error
	}{
		{"same version accepts offered", Offer{18333, 7}, q(18333, 7), 18333, nil},
		{"new version, better for user, accepts current", Offer{18000, 7}, q(19000, 8), 19000, nil},
		{"new version, equal, accepts", Offer{18000, 7}, q(18000, 8), 18000, nil},
		{"new version, worse, rejects", Offer{18000, 7}, q(17999, 8), 0, ErrOddsWorse},
		{"client lies at same version", Offer{30000, 7}, q(18333, 7), 0, ErrOddsWorse},
		{"suspended", Offer{18000, 7}, Quote{Odds: 18000, Version: 7, Suspended: true, ReceivedAt: now}, 0, ErrMarketUnavailable},
		{"age == maxAge accepts", Offer{18000, 7}, Quote{Odds: 18000, Version: 7, ReceivedAt: now.Add(-maxAge)}, 18000, nil},
		{"age > maxAge rejects", Offer{18000, 7}, Quote{Odds: 18000, Version: 7, ReceivedAt: now.Add(-maxAge - time.Nanosecond)}, 0, ErrMarketUnavailable},
		{"offered odds below 1.0000", Offer{9999, 7}, q(18000, 7), 0, ErrInvalidOdds},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Decide(c.offer, c.quote, now, maxAge)
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("err %v, want %v", err, c.err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %d %v, want %d", got, err, c.want)
			}
		})
	}
	var we *WorseError
	_, err := Decide(Offer{18000, 7}, q(17000, 8), now, maxAge)
	if !errors.As(err, &we) || we.Current.Odds != 17000 {
		t.Fatalf("worse rejection must carry current odds, got %v", err)
	}
}

// PL-10
func TestPayoutFloorAndOverflow(t *testing.T) {
	cases := []struct {
		stake ledger.Cents
		odds  Odds
		want  ledger.Cents
		err   error
	}{
		{100, 18333, 183, nil},                              // 183.33 rounds down (A-13)
		{3, 15000, 4, nil},                                  // 4.5 rounds down
		{100, MinOdds, 100, nil},                            // 1.0000 returns the stake
		{1_000_000_000, 10_000_000, 1_000_000_000_000, nil}, // ADR-004 headroom example
		{math.MaxInt64, 10_000, math.MaxInt64, nil},         // 128-bit product does not wrap
		{math.MaxInt64, 10_001, 0, ledger.ErrOverflow},
		{math.MaxInt64 / 2, math.MaxInt64, 0, ledger.ErrOverflow},
		{0, 20000, 0, ledger.ErrInvalidAmount},
		{-1, 20000, 0, ledger.ErrInvalidAmount},
		{100, 9999, 0, ErrInvalidOdds},
	}
	for _, c := range cases {
		got, err := Payout(c.stake, c.odds)
		if !errors.Is(err, c.err) || (c.err == nil && (err != nil || got != c.want)) {
			t.Errorf("Payout(%d,%d) = %d,%v; want %d,%v", c.stake, c.odds, got, err, c.want, c.err)
		}
	}
}

// PL-10: Payout agrees with arbitrary-precision arithmetic, or reports overflow, for any input.
func FuzzPayoutMatchesBigInt(f *testing.F) {
	f.Add(int64(100), int64(18333))
	f.Add(int64(math.MaxInt64), int64(10_000))
	f.Add(int64(1), int64(math.MaxInt64))
	f.Fuzz(func(t *testing.T, stake, o int64) {
		got, err := Payout(ledger.Cents(stake), Odds(o))
		if stake <= 0 || o < int64(MinOdds) {
			if err == nil {
				t.Fatalf("invalid input accepted: %d %d", stake, o)
			}
			return
		}
		want := new(big.Int).Mul(big.NewInt(stake), big.NewInt(o))
		want.Quo(want, big.NewInt(Scale)) // operands positive: Quo truncates, which is floor
		if !want.IsInt64() {
			if !errors.Is(err, ledger.ErrOverflow) {
				t.Fatalf("overflow not reported: %d %d -> %d %v", stake, o, got, err)
			}
			return
		}
		if err != nil || int64(got) != want.Int64() {
			t.Fatalf("Payout(%d,%d) = %d,%v; want %s", stake, o, got, err, want)
		}
	})
}
