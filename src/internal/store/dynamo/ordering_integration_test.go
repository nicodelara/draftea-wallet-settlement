//go:build integration

package dynamo_test

import (
	"fmt"
	"sort"
	"sync"
	"testing"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/settlement"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/store/dynamo"
)

// ST-13, the ordering contract of ADR-003 (U-2): user_seq is per (user_id, currency).
// Each currency has its own sequence, gapless and unique; the two advance independently;
// and nothing here asserts an order between currencies.
func TestUserSeq_IndependentPerCurrency(t *testing.T) {
	e := newEnv(t)
	e.st.MaxAttempts, e.settler.MaxAttempts = 500, 500 // test values: contention is not the subject
	e.seed(t, "u1", "MXN", 1_000_000)
	e.seed(t, "u1", "USD", 1_000_000)

	// A write in one currency must not move the other currency's sequence.
	first := e.place(t, req("u1", "usd-first", "USD", 10))
	if mxn, usd := e.balance(t, "u1", "MXN"), e.balance(t, "u1", "USD"); mxn.UserSeq != 1 || usd.UserSeq != 2 {
		t.Fatalf("MXN seq %d (want 1), USD seq %d (want 2)", mxn.UserSeq, usd.UserSeq)
	}
	e.settle(t, first.ID, 1, settlement.Won)

	// Concurrent placements, then concurrent settlements, in both currencies of the same user.
	const nMXN, nUSD = 12, 19 // different on purpose: the sequences must end at different values
	var mu sync.Mutex
	var bets []bet.Bet
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, spec := range []struct {
		c ledger.Currency
		n int
	}{{"MXN", nMXN}, {"USD", nUSD}} {
		for i := 0; i < spec.n; i++ {
			wg.Add(1)
			go func(c ledger.Currency, i int) {
				defer wg.Done()
				<-start
				b, _, err := e.placer.Place(ctx, req("u1", fmt.Sprintf("%s-%d", c, i), c, 10))
				if err != nil {
					t.Errorf("place %s-%d: %v", c, i, err)
					return
				}
				mu.Lock()
				bets = append(bets, b)
				mu.Unlock()
			}(spec.c, i)
		}
	}
	close(start)
	wg.Wait()
	start = make(chan struct{})
	for _, b := range bets {
		wg.Add(1)
		go func(b bet.Bet) {
			defer wg.Done()
			<-start
			if _, err := e.settler.SettleBet(ctx, b.ID, 1, settlement.Won); err != nil {
				t.Errorf("settle %s: %v", b.ID, err)
			}
		}(b)
	}
	close(start)
	wg.Wait()

	// Group the user's ledger items by their currency attribute.
	seqs := map[ledger.Currency][]int64{}
	for id, it := range e.txIDs(t, "u1") {
		c := ledger.Currency(str(it, "currency"))
		ps, err := dynamo.DecodePostings(it)
		if err != nil || len(ps) == 0 || ps[0].Currency != c {
			t.Fatalf("tx %s: item currency %q, postings %+v, err %v", id, c, ps, err)
		}
		seqs[c] = append(seqs[c], num(it, "user_seq"))
	}
	// Ledger items per currency: seed + (1 + n) placements + (1 + n) settlements.
	want := map[ledger.Currency]int{"MXN": 1 + 2*nMXN, "USD": 1 + 2*(nUSD+1)}
	for c, n := range want {
		got := seqs[c]
		sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
		if len(got) != n {
			t.Fatalf("%s: %d ledger items, want %d", c, len(got), n)
		}
		for i, v := range got {
			if v != int64(i+1) { // gapless and unique: exactly 1..n, one value per balance transaction
				t.Fatalf("%s: user_seq values %v are not exactly 1..%d", c, got, n)
			}
		}
		if b := e.balance(t, "u1", c); b.UserSeq != int64(n) {
			t.Fatalf("%s: balance user_seq %d, ledger has %d transactions", c, b.UserSeq, n)
		}
	}
	// The two sequences are independent: different lengths, and the same numbers appear in both,
	// so a consumer that ordered by user_seq alone, across currencies, would be wrong.
	if len(seqs["MXN"]) == len(seqs["USD"]) {
		t.Fatal("the sequences ended at the same value; the test would not prove independence")
	}
}
