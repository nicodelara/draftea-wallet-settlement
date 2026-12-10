//go:build integration

package dynamo_test

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

type placeCounts struct{ accepted, insufficient, contention, other atomic.Int64 }

// placeConcurrently starts n placements of stake 100 at the same instant, each with its own key,
// while a watcher reads the balance in a loop and fails if available is ever negative.
func placeConcurrently(t *testing.T, e *env, n int) *placeCounts {
	var c placeCounts
	var wg sync.WaitGroup
	start, done := make(chan struct{}), make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				if b := e.balance(t, "u1", "MXN"); b.Available < 0 {
					t.Errorf("available went negative during the race: %d", b.Available)
				}
			}
		}
	}()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, _, err := e.placer.Place(ctx, req("u1", fmt.Sprintf("k%d", i), "MXN", 100))
			switch {
			case err == nil:
				c.accepted.Add(1)
			case errors.Is(err, wallet.ErrInsufficientFunds):
				c.insufficient.Add(1)
			case errors.Is(err, wallet.ErrContention):
				c.contention.Add(1)
			default:
				c.other.Add(1)
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(done)
	return &c
}

// PL-1
func TestPlaceBet_ConcurrentBetsNeverOverdraw(t *testing.T) {
	e := newEnv(t)
	e.st.MaxAttempts = 500 // test value: large enough that contention is not expected
	e.seed(t, "u1", "MXN", 1000)
	c := placeConcurrently(t, e, 50)
	b := e.balance(t, "u1", "MXN")
	t.Logf("accepted=%d insufficient=%d contention=%d available=%d pending=%d user_seq=%d",
		c.accepted.Load(), c.insufficient.Load(), c.contention.Load(), b.Available, b.PendingStakes, b.UserSeq)
	if c.accepted.Load() != 10 || c.insufficient.Load() != 40 || c.contention.Load() != 0 {
		t.Fatalf("want 10 accepted and 40 insufficient")
	}
	if b.Available != 0 || b.PendingStakes != 1000 || b.UserSeq != 11 {
		t.Fatalf("balance %+v", b)
	}
}

// PL-2
func TestPlaceBet_LedgerZeroSumAndProjectionMatches(t *testing.T) {
	e := newEnv(t)
	e.st.MaxAttempts = 500
	e.seed(t, "u1", "MXN", 1000)
	c := placeConcurrently(t, e, 30)
	if got := len(e.txIDs(t, "u1")); int64(got) != 1+c.accepted.Load() {
		t.Fatalf("%d ledger transactions for %d accepted bets", got, c.accepted.Load())
	}
	if e.betCount(t) != int(c.accepted.Load()) {
		t.Fatalf("%d bets for %d accepted", e.betCount(t), c.accepted.Load())
	}
	e.checkInvariants(t) // zero-sum per currency, projection == postings, gapless user_seq
}

// PL-3
func TestPlaceBet_ReplayReturnsOriginal(t *testing.T) {
	cases := []struct {
		name  string
		seed  int64
		after func(e *env)
	}{
		{"same balance", 1000, func(*env) {}},
		{"balance exhausted", 100, func(*env) {}},
		{"odds moved worse", 1000, func(e *env) { e.quotes.set("m1", odds.Quote{Odds: 15000, Version: 2}) }},
		{"market suspended", 1000, func(e *env) { e.quotes.set("m1", odds.Quote{Odds: 20000, Version: 2, Suspended: true}) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.seed(t, "u1", "MXN", ledgerCents(c.seed))
			r := req("u1", "k1", "MXN", 100)
			first := e.place(t, r)
			c.after(e)
			again, replayed, err := e.placer.Place(ctx, r)
			if err != nil || !replayed || again.ID != first.ID || again.Odds != first.Odds {
				t.Fatalf("replay: %+v replayed=%v err=%v; first %+v", again, replayed, err, first)
			}
			if n := len(e.txIDs(t, "u1")); n != 2 || e.betCount(t) != 1 {
				t.Fatalf("replay wrote: %d ledger transactions, %d bets", n, e.betCount(t))
			}
			if b := e.balance(t, "u1", "MXN"); b.Available != ledgerCents(c.seed)-100 {
				t.Fatalf("debited more than once: %+v", b)
			}
		})
	}
}

// PL-4
func TestPlaceBet_SameKeyDifferentPayloadRejected(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	e.place(t, req("u1", "k1", "MXN", 100))
	for _, r := range []bet.PlaceRequest{req("u1", "k1", "MXN", 200), req("u1", "k1", "MXN", 2000)} {
		// The second one also has insufficient funds: the key reuse must still be reported.
		if _, _, err := e.placer.Place(ctx, r); !errors.Is(err, bet.ErrIdempotencyKeyReuse) {
			t.Fatalf("stake %d: got %v", r.Stake, err)
		}
	}
	if b := e.balance(t, "u1", "MXN"); b.Available != 900 || len(e.txIDs(t, "u1")) != 2 {
		t.Fatalf("key reuse wrote something: %+v", b)
	}
}

// PL-5
func TestPlaceBet_ConcurrentSameKeyWritesOnce(t *testing.T) {
	e := newEnv(t)
	e.st.MaxAttempts = 500
	e.seed(t, "u1", "MXN", 1000)
	var wg sync.WaitGroup
	var fresh atomic.Int64
	ids := make([]string, 20)
	start := make(chan struct{})
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			b, replayed, err := e.placer.Place(ctx, req("u1", "same", "MXN", 100))
			if err != nil {
				t.Errorf("call %d: %v", i, err)
				return
			}
			if !replayed {
				fresh.Add(1)
			}
			ids[i] = b.ID
		}(i)
	}
	close(start)
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("different bets returned for one key: %v", ids)
		}
	}
	if fresh.Load() != 1 || e.betCount(t) != 1 || e.balance(t, "u1", "MXN").Available != 900 {
		t.Fatalf("fresh=%d bets=%d balance=%+v", fresh.Load(), e.betCount(t), e.balance(t, "u1", "MXN"))
	}
}

// PL-6
func TestPlaceBet_CurrencyMismatchRejected(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	if _, _, err := e.placer.Place(ctx, req("u1", "k1", "USD", 100)); !errors.Is(err, wallet.ErrCurrencyMismatch) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.st.GetBalance(ctx, "u1", "USD"); err == nil {
		t.Fatal("a USD balance item was created")
	}
	if e.betCount(t) != 0 || len(e.txIDs(t, "u1")) != 1 || e.balance(t, "u1", "MXN").Available != 1000 {
		t.Fatal("mismatch wrote something")
	}
}

// PL-7
func TestPlaceBet_DebitsBalanceOfBetCurrency(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	e.seed(t, "u1", "USD", 500)
	b := e.place(t, req("u1", "k1", "USD", 100))
	if b.Currency != "USD" || e.balance(t, "u1", "USD").Available != 400 || e.balance(t, "u1", "MXN").Available != 1000 {
		t.Fatalf("bet %+v, USD %+v, MXN %+v", b, e.balance(t, "u1", "USD"), e.balance(t, "u1", "MXN"))
	}
}

// PL-8
func TestPlaceBet_InsufficientFundsWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 99)
	if _, _, err := e.placer.Place(ctx, req("u1", "k1", "MXN", 100)); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("got %v", err)
	}
	if e.betCount(t) != 0 || len(e.txIDs(t, "u1")) != 1 || e.balance(t, "u1", "MXN").Available != 99 {
		t.Fatal("rejected placement wrote something")
	}
}
