//go:build integration

package dynamo_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/settlement"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/store/dynamo"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

func ledgerCents(v int64) ledger.Cents { return ledger.Cents(v) }

// payoutPostings counts postings that pay winnings out of the house for a user.
func payoutPostings(t *testing.T, e *env, user string) int {
	n := 0
	for _, it := range e.txIDs(t, user) {
		ps, _ := dynamo.DecodePostings(it)
		for _, p := range ps {
			if p.Account == ledger.HousePayouts {
				n++
			}
		}
	}
	return n
}

// ST-1
func TestSettleBet_FirstSettlementPaysOnce(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	b := e.place(t, req("u1", "k1", "MXN", 100))
	var settled, noop atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := e.settler.SettleBet(ctx, b.ID, 1, settlement.Won)
			switch {
			case err != nil:
				t.Errorf("settle: %v", err)
			case r == settlement.Settled:
				settled.Add(1)
			case r == settlement.NoOpVersion:
				noop.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if r := e.settle(t, b.ID, 1, settlement.Won); r != settlement.NoOpVersion {
		t.Fatalf("sequential repeat: %v", r)
	}
	bal := e.balance(t, "u1", "MXN")
	if settled.Load() != 1 || noop.Load() != 9 || bal.Available != 1100 || bal.PendingStakes != 0 || payoutPostings(t, e, "u1") != 1 {
		t.Fatalf("settled=%d noop=%d balance=%+v payouts=%d", settled.Load(), noop.Load(), bal, payoutPostings(t, e, "u1"))
	}
}

// ST-2
func TestSettleBet_LostAndVoidPostings(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	lost := e.place(t, req("u1", "k1", "MXN", 100))
	void := e.place(t, req("u1", "k2", "MXN", 300))
	e.settle(t, lost.ID, 1, settlement.Lost)
	if b := e.balance(t, "u1", "MXN"); b.Available != 600 || b.PendingStakes != 300 {
		t.Fatalf("lost must credit nothing: %+v", b)
	}
	e.settle(t, void.ID, 1, settlement.Void)
	if b := e.balance(t, "u1", "MXN"); b.Available != 900 || b.PendingStakes != 0 {
		t.Fatalf("void must return the stake: %+v", b)
	}
	tx := e.txIDs(t, "u1")
	ps, _ := dynamo.DecodePostings(tx[ledger.SettleTxID(lost.ID, 1)])
	if len(ps) != 2 || ps[1].Account != ledger.HouseRevenue || ps[1].Amount != 100 {
		t.Fatalf("lost postings %+v", ps)
	}
}

// ST-3: regression for the double payment found in design review. With a status-only
// guard, v1 would add a second payout here.
func TestSettleBet_VersionRace_OlderWorkerLosesAfterNewerSettled(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	b := e.place(t, req("u1", "k1", "MXN", 100))

	seenByV1 := e.getBet(t, b.ID) // worker v1 reads the bet: open
	planV1, _, err := settlement.MakePlan(seenByV1, 1, settlement.Won)
	if err != nil || planV1.Kind != settlement.First {
		t.Fatalf("plan v1: %+v %v", planV1, err)
	}
	if r := e.settle(t, b.ID, 2, settlement.Won); r != settlement.Settled { // worker v2 first-settles
		t.Fatalf("v2: %v", r)
	}
	if err := e.st.Commit(ctx, planV1); !errors.Is(err, settlement.ErrVersionConflict) { // v1 writes late
		t.Fatalf("late v1 commit must fail the version condition, got %v", err)
	}
	if r := e.settle(t, b.ID, 1, settlement.Won); r != settlement.NoOpVersion { // v1's loop re-reads
		t.Fatalf("v1 after re-read: %v", r)
	}
	tx := e.txIDs(t, "u1")
	if _, ok := tx[ledger.SettleTxID(b.ID, 1)]; ok {
		t.Fatal("settle v1 was written")
	}
	if bal := e.balance(t, "u1", "MXN"); bal.Available != 1100 || payoutPostings(t, e, "u1") != 1 {
		t.Fatalf("paid more than once: %+v, payout postings %d", bal, payoutPostings(t, e, "u1"))
	}
}

// ST-4: mirror of ST-3.
func TestSettleBet_VersionRace_NewerWorkerResettlesAfterOlderCommitted(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	b := e.place(t, req("u1", "k1", "MXN", 100))

	planV2, _, _ := settlement.MakePlan(e.getBet(t, b.ID), 2, settlement.Lost) // v2 reads the bet open
	if r := e.settle(t, b.ID, 1, settlement.Won); r != settlement.Settled {    // v1 completes first
		t.Fatalf("v1: %v", r)
	}
	if err := e.st.Commit(ctx, planV2); !errors.Is(err, settlement.ErrVersionConflict) {
		t.Fatalf("v2 first-settlement must fail, got %v", err)
	}
	if r := e.settle(t, b.ID, 2, settlement.Lost); r != settlement.Resettled {
		t.Fatalf("v2 after re-read must re-settle, got %v", r)
	}
	tx := e.txIDs(t, "u1")
	_, rev := tx[ledger.ReverseTxID(b.ID, 1)]
	_, set := tx[ledger.SettleTxID(b.ID, 2)]
	if bal := e.balance(t, "u1", "MXN"); !rev || !set || bal.Available != 900 || bal.PendingStakes != 0 {
		t.Fatalf("reverse=%v settle2=%v balance=%+v", rev, set, bal)
	}
}

// ST-5
func TestSettleBet_StressMixedVersions(t *testing.T) {
	e := newEnv(t)
	outcomes := map[int64]settlement.Outcome{1: settlement.Lost, 2: settlement.Void, 3: settlement.Won}
	type job struct {
		id string
		v  int64
	}
	var jobs []job
	want := map[string]ledger.Cents{}
	for u := 0; u < 5; u++ {
		user := fmt.Sprintf("u%d", u)
		e.seed(t, user, "MXN", 100_000)
		want[user] = 100_000
		for j := 0; j < 8; j++ {
			r := req(user, fmt.Sprintf("k%d", j), "MXN", ledger.Cents(100*(j+1)))
			b := e.place(t, r)
			want[user] += ledger.Cents(100*(j+1)) * 1 // won at 2.0000 returns twice the stake: -stake +2*stake
			for v := int64(1); v <= 3; v++ {
				jobs = append(jobs, job{b.ID, v})
			}
		}
	}
	rand.Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			<-start
			for { // like an SQS redelivery: retry only the retryable error
				_, err := e.settler.SettleBet(cctx, j.id, j.v, outcomes[j.v])
				if err == nil {
					return
				}
				if !errors.Is(err, wallet.ErrContention) {
					t.Errorf("%s v%d: %v", j.id, j.v, err)
					return
				}
			}
		}(j)
	}
	close(start)
	wg.Wait()
	t.Logf("%d settlement calls, %d contention retries", len(jobs), e.settler.ContentionRetries.Load())
	for _, it := range e.scan(t) {
		if str(it, "SK") == "bet" && (num(it, "effective_version") != 3 || str(it, "outcome") != "won") {
			t.Errorf("bet %s: effective v%d %s", str(it, "bet_id"), num(it, "effective_version"), str(it, "outcome"))
		}
	}
	for user, w := range want {
		if b := e.balance(t, user, "MXN"); b.Available != w || b.PendingStakes != 0 {
			t.Errorf("%s: %+v, want available %d", user, b, w)
		}
	}
}

// ST-6
func TestResettle_UnchangedOutcomeWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	b := e.place(t, req("u1", "k1", "MXN", 100))
	e.settle(t, b.ID, 1, settlement.Won)
	before := len(e.txIDs(t, "u1"))
	if r := e.settle(t, b.ID, 2, settlement.Won); r != settlement.NoOpUnchanged {
		t.Fatalf("got %v", r)
	}
	if got := e.getBet(t, b.ID); got.EffectiveVersion != 1 || len(e.txIDs(t, "u1")) != before {
		t.Fatalf("unchanged outcome wrote: %+v", got)
	}
}

// ST-7
func TestResettle_ReversalAndNewSettlementAtomic(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	b := e.place(t, req("u1", "k1", "MXN", 100))
	e.settle(t, b.ID, 1, settlement.Won)
	before := e.balance(t, "u1", "MXN")

	// Sabotage: the new settlement's ledger ID already exists, so the 4-item transaction must fail whole.
	bogus := map[string]types.AttributeValue{"PK": &types.AttributeValueMemberS{Value: "user#u1"},
		"SK": &types.AttributeValueMemberS{Value: "tx#" + ledger.SettleTxID(b.ID, 2)}}
	if _, err := e.db.PutItem(ctx, &dynamodb.PutItemInput{TableName: &e.st.Table, Item: bogus}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.settler.SettleBet(ctx, b.ID, 2, settlement.Lost); !errors.Is(err, settlement.ErrInvariantViolation) {
		t.Fatalf("got %v", err)
	}
	tx := e.txIDs(t, "u1")
	if _, rev := tx[ledger.ReverseTxID(b.ID, 1)]; rev || e.balance(t, "u1", "MXN") != before || e.getBet(t, b.ID).EffectiveVersion != 1 {
		t.Fatal("a partial re-settlement was written")
	}
	if _, err := e.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: &e.st.Table, Key: map[string]types.AttributeValue{
		"PK": bogus["PK"], "SK": bogus["SK"]}}); err != nil {
		t.Fatal(err)
	}
	if r := e.settle(t, b.ID, 2, settlement.Lost); r != settlement.Resettled {
		t.Fatalf("got %v", r)
	}
	after := e.balance(t, "u1", "MXN")
	if after.Available != 900 || after.UserSeq != before.UserSeq+1 {
		t.Fatalf("re-settlement: %+v (before %+v); want one user_seq step for the whole transaction", after, before)
	}
}

// ST-8
func TestResettle_ClawbackMayGoNegative(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 100)
	b := e.place(t, req("u1", "k1", "MXN", 100))
	e.settle(t, b.ID, 1, settlement.Won)    // available 200
	e.place(t, req("u1", "k2", "MXN", 200)) // winnings spent: available 0
	if r := e.settle(t, b.ID, 2, settlement.Lost); r != settlement.Resettled {
		t.Fatalf("got %v", r)
	}
	if bal := e.balance(t, "u1", "MXN"); bal.Available != -200 || bal.PendingStakes != 200 {
		t.Fatalf("clawback: %+v", bal)
	}
	if _, _, err := e.placer.Place(ctx, req("u1", "k3", "MXN", 1)); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("placement with negative balance: %v", err)
	}
}

// ST-10
func TestSettleBet_CreditsCurrencyStoredOnBet(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", 1000)
	e.seed(t, "u1", "USD", 1000)
	b := e.place(t, req("u1", "k1", "USD", 100))
	e.settle(t, b.ID, 1, settlement.Won)
	if usd, mxn := e.balance(t, "u1", "USD"), e.balance(t, "u1", "MXN"); usd.Available != 1100 || mxn.Available != 1000 || mxn.UserSeq != 1 {
		t.Fatalf("USD %+v MXN %+v", usd, mxn)
	}
}

// ST-10
func TestSettleBet_MissingAccountWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "USD", 1000)
	b := e.place(t, req("u1", "k1", "USD", 100))
	k := map[string]types.AttributeValue{"PK": &types.AttributeValueMemberS{Value: "user#u1"}, "SK": &types.AttributeValueMemberS{Value: "balance#USD"}}
	saved, err := e.db.GetItem(ctx, &dynamodb.GetItemInput{TableName: &e.st.Table, Key: k})
	if err != nil {
		t.Fatal(err)
	}
	e.db.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: &e.st.Table, Key: k}) // sabotage
	if _, err := e.settler.SettleBet(ctx, b.ID, 1, settlement.Won); !errors.Is(err, wallet.ErrCurrencyMismatch) {
		t.Fatalf("got %v", err)
	}
	if got := e.getBet(t, b.ID); got.EffectiveVersion != 0 || len(e.txIDs(t, "u1")) != 2 {
		t.Fatalf("wrote without an account: %+v", got)
	}
	e.db.PutItem(ctx, &dynamodb.PutItemInput{TableName: &e.st.Table, Item: saved.Item}) // restore for the invariant check
}

// ST-11
func TestSettleBet_CreditOverflowIsError(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "u1", "MXN", math.MaxInt64-50)
	b := e.place(t, req("u1", "k1", "MXN", 100))
	before := e.balance(t, "u1", "MXN")
	if _, err := e.settler.SettleBet(ctx, b.ID, 1, settlement.Won); !errors.Is(err, ledger.ErrOverflow) {
		t.Fatalf("got %v", err)
	}
	if e.balance(t, "u1", "MXN") != before || e.getBet(t, b.ID).EffectiveVersion != 0 {
		t.Fatal("overflowing credit was written")
	}
}

// ST-12
func TestSettleBatch_SameUserSerialNoSelfConflict(t *testing.T) {
	e := newEnv(t)
	e.seed(t, "heavy", "MXN", 100_000)
	var items []settlement.Item
	for i := 0; i < 30; i++ {
		b := e.place(t, req("heavy", fmt.Sprintf("k%d", i), "MXN", 100))
		items = append(items, settlement.Item{BetID: b.ID, UserID: "heavy", Version: 1, Outcome: settlement.Won})
		if i%3 == 0 {
			other := fmt.Sprintf("o%d", i)
			e.seed(t, other, "MXN", 1000)
			ob := e.place(t, req(other, "k", "MXN", 100))
			items = append(items, settlement.Item{BetID: ob.ID, UserID: other, Version: 1, Outcome: settlement.Lost})
		}
	}
	for i, err := range e.settler.SettleBatch(ctx, items) {
		if err != nil {
			t.Errorf("item %d: %v", i, err)
		}
	}
	bal := e.balance(t, "heavy", "MXN")
	if e.settler.ContentionRetries.Load() != 0 || bal.UserSeq != 61 || bal.Available != 100_000+3000 {
		t.Fatalf("retries=%d balance=%+v", e.settler.ContentionRetries.Load(), bal)
	}

	// Evidence for the adjustment, not an assertion: the same bets of one user settled in parallel.
	e.seed(t, "parallel", "MXN", 100_000)
	var ids []string
	for i := 0; i < 30; i++ {
		ids = append(ids, e.place(t, req("parallel", fmt.Sprintf("k%d", i), "MXN", 100)).ID)
	}
	par := &settlement.Settler{Store: e.st, MaxAttempts: 200}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) { defer wg.Done(); par.SettleBet(ctx, id, 1, settlement.Won) }(id)
	}
	wg.Wait()
	t.Logf("same 30 bets of one user in parallel: %d contention retries (serial: 0)", par.ContentionRetries.Load())
}
