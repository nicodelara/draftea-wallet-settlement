//go:build integration

package dynamo_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/settlement"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/store/dynamo"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

var ctx = context.Background()

type quotes struct {
	mu   sync.Mutex
	over map[string]odds.Quote
}

// Quote returns a fresh 2.0000 quote unless a test overrode the market.
func (q *quotes) Quote(market, _ string) (odds.Quote, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if o, ok := q.over[market]; ok {
		o.ReceivedAt = time.Now()
		return o, true
	}
	return odds.Quote{Odds: 20000, Version: 1, ReceivedAt: time.Now()}, true
}

func (q *quotes) set(market string, o odds.Quote) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.over[market] = o
}

type env struct {
	db      *dynamodb.Client
	st      *dynamo.Store
	quotes  *quotes
	placer  *bet.Placer
	settler *settlement.Settler
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ep := os.Getenv("DYNAMODB_ENDPOINT")
	if ep == "" {
		t.Skip("DYNAMODB_ENDPOINT not set; run make test-integration")
	}
	db := dynamodb.New(dynamodb.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(ep),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "local", SecretAccessKey: "local"}, nil
		}),
	})
	rb := make([]byte, 6)
	rand.Read(rb)
	table := "wallet_" + hex.EncodeToString(rb)
	if err := dynamo.CreateTable(ctx, db, table); err != nil {
		t.Fatalf("create table: %v", err)
	}
	// Cleanups run last-in first-out: invariants are checked before the table is deleted.
	t.Cleanup(func() { db.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: &table}) })
	var ids atomic.Int64
	e := &env{db: db, quotes: &quotes{over: map[string]odds.Quote{}}}
	e.st = &dynamo.Store{DB: db, Table: table, Shards: 4, MaxAttempts: 50} // test values (G-15)
	e.placer = &bet.Placer{Store: e.st, Quotes: e.quotes, MaxAge: 2 * time.Second, Now: time.Now,
		NewID: func() string { return fmt.Sprintf("b%05d", ids.Add(1)) }}
	e.settler = &settlement.Settler{Store: e.st, MaxAttempts: 50}
	t.Cleanup(func() { e.checkInvariants(t) })
	return e
}

func (e *env) seed(t *testing.T, user string, c ledger.Currency, amount ledger.Cents) {
	t.Helper()
	if err := e.st.SeedAccount(ctx, user, c, amount); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func req(user, key string, c ledger.Currency, stake ledger.Cents) bet.PlaceRequest {
	return bet.PlaceRequest{UserID: user, ClientKey: key, MarketID: "m1", Selection: "home", Currency: c,
		Stake: stake, Offer: odds.Offer{Odds: 20000, Version: 1}}
}

func (e *env) place(t *testing.T, r bet.PlaceRequest) bet.Bet {
	t.Helper()
	b, _, err := e.placer.Place(ctx, r)
	if err != nil {
		t.Fatalf("place %s: %v", r.ClientKey, err)
	}
	return b
}

func (e *env) balance(t *testing.T, user string, c ledger.Currency) wallet.Balance {
	t.Helper()
	b, err := e.st.GetBalance(ctx, user, c)
	if err != nil {
		t.Fatalf("balance %s %s: %v", user, c, err)
	}
	return b
}

func (e *env) getBet(t *testing.T, id string) bet.Bet {
	t.Helper()
	b, err := e.st.GetBet(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (e *env) settle(t *testing.T, id string, v int64, o settlement.Outcome) settlement.Result {
	t.Helper()
	r, err := e.settler.SettleBet(ctx, id, v, o)
	if err != nil {
		t.Fatalf("settle %s v%d: %v", id, v, err)
	}
	return r
}

type item = map[string]types.AttributeValue

func str(it item, k string) string {
	if v, ok := it[k].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func num(it item, k string) int64 {
	if v, ok := it[k].(*types.AttributeValueMemberN); ok {
		x, _ := strconv.ParseInt(v.Value, 10, 64)
		return x
	}
	return 0
}

func (e *env) scan(t *testing.T) []item {
	t.Helper()
	var out []item
	p := dynamodb.NewScanPaginator(e.db, &dynamodb.ScanInput{TableName: &e.st.Table, ConsistentRead: aws.Bool(true)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, page.Items...)
	}
	return out
}

// txIDs returns the ledger transaction IDs of a user.
func (e *env) txIDs(t *testing.T, user string) map[string]item {
	out := map[string]item{}
	for _, it := range e.scan(t) {
		if str(it, "PK") == "user#"+user && strings.HasPrefix(str(it, "SK"), "tx#") {
			out[strings.TrimPrefix(str(it, "SK"), "tx#")] = it
		}
	}
	return out
}

func (e *env) betCount(t *testing.T) int {
	c := 0
	for _, it := range e.scan(t) {
		if str(it, "SK") == "bet" {
			c++
		}
	}
	return c
}

// checkInvariants is guardrail G-14, run at the end of every integration test:
//   - every ledger transaction and the whole ledger sum to zero per currency;
//   - every balance equals the sum of its account's postings; pending_stakes is never negative;
//   - user_seq is gapless and unique per balance item: the ledger transactions carry exactly 1..user_seq;
//   - per bet: settled <=> effective_version set; settle#bet#ev exists and is not reversed;
//     every other settle#bet#p is reversed exactly once (one effective settlement).
func (e *env) checkInvariants(t *testing.T) {
	t.Helper()
	items := e.scan(t)
	global := map[ledger.Currency]ledger.Cents{}
	type acct struct {
		user string
		c    ledger.Currency
	}
	avail, pend := map[acct]ledger.Cents{}, map[acct]ledger.Cents{}
	seqs := map[acct]map[int64][]string{} // user_seq -> ledger tx IDs
	txByID := map[string]bool{}
	for _, it := range items {
		if !strings.HasPrefix(str(it, "SK"), "tx#") {
			continue
		}
		user := strings.TrimPrefix(str(it, "PK"), "user#")
		txByID[strings.TrimPrefix(str(it, "SK"), "tx#")] = true
		ps, err := dynamo.DecodePostings(it)
		if err != nil || ledger.CheckZeroSum(ps) != nil {
			t.Errorf("tx %s: postings %v err %v", str(it, "SK"), ps, err)
			continue
		}
		k := acct{user, ps[0].Currency}
		for _, p := range ps {
			if p.Currency != ledger.Currency(str(it, "currency")) {
				t.Errorf("tx %s: posting currency %s differs from the item's currency %q", str(it, "SK"), p.Currency, str(it, "currency"))
			}
		}
		if seqs[k] == nil {
			seqs[k] = map[int64][]string{}
		}
		seqs[k][num(it, "user_seq")] = append(seqs[k][num(it, "user_seq")], str(it, "tx_id"))
		for _, p := range ps {
			global[p.Currency] += p.Amount
			switch p.Account {
			case ledger.UserAvailable:
				avail[acct{user, p.Currency}] += p.Amount
			case ledger.UserPending:
				pend[acct{user, p.Currency}] += p.Amount
			}
		}
	}
	for c, s := range global {
		if s != 0 {
			t.Errorf("ledger does not sum to zero in %s: %d", c, s)
		}
	}
	for _, it := range items {
		sk := str(it, "SK")
		switch {
		case strings.HasPrefix(sk, "balance#"):
			k := acct{strings.TrimPrefix(str(it, "PK"), "user#"), ledger.Currency(strings.TrimPrefix(sk, "balance#"))}
			if str(it, "currency") != string(k.c) {
				t.Errorf("balance %v: currency attribute %q differs from key", k, str(it, "currency"))
			}
			a, p, seq := ledger.Cents(num(it, "available")), ledger.Cents(num(it, "pending_stakes")), num(it, "user_seq")
			if a != avail[k] || p != pend[k] {
				t.Errorf("balance %v: projection %d/%d, postings %d/%d", k, a, p, avail[k], pend[k])
			}
			if p < 0 {
				t.Errorf("balance %v: negative pending_stakes %d", k, p)
			}
			if int64(len(seqs[k])) != seq {
				t.Errorf("balance %v: user_seq %d but ledger has %d distinct values", k, seq, len(seqs[k]))
			}
			for i := int64(1); i <= seq; i++ {
				ids := seqs[k][i]
				if len(ids) == 0 {
					t.Errorf("balance %v: user_seq gap at %d", k, i)
				}
				// One user_seq per balance transaction: two ledger items share it only as reversal plus new settlement.
				if len(ids) > 2 || (len(ids) == 2 && strings.HasPrefix(ids[0], "settle#") == strings.HasPrefix(ids[1], "settle#")) {
					t.Errorf("balance %v: user_seq %d used by %v", k, i, ids)
				}
			}
		case sk == "bet":
			id, ev := str(it, "bet_id"), num(it, "effective_version")
			if (str(it, "status") == "settled") != (ev > 0) {
				t.Errorf("bet %s: status %s with effective_version %d", id, str(it, "status"), ev)
			}
			if ev > 0 && (!txByID[ledger.SettleTxID(id, ev)] || txByID[ledger.ReverseTxID(id, ev)]) {
				t.Errorf("bet %s: effective settlement v%d missing or reversed", id, ev)
			}
			for v := int64(1); v < 100; v++ {
				if v != ev && txByID[ledger.SettleTxID(id, v)] && !txByID[ledger.ReverseTxID(id, v)] {
					t.Errorf("bet %s: settle v%d is in effect next to v%d (paid twice)", id, v, ev)
				}
			}
		}
	}
}
