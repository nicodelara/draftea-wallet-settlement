package dynamo

import (
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/settlement"
)

// ST-9: every built write that lowers available is guarded by "available >= x",
// except a re-settlement flagged as clawback (G-09, ADR-006).
func TestStoreOnlyClawbackOmitsAvailableCondition(t *testing.T) {
	st := &Store{Table: "t", Shards: 4}
	b := bet.Bet{ID: "b1", UserID: "u1", MarketID: "m1", Currency: "MXN", Stake: 100, Odds: 20000}
	place := bet.PlacementPlan{Bet: b, ClientKey: "k", TxID: "place#u1#k", Postings: []ledger.Posting{
		{Account: ledger.UserAvailable, Currency: "MXN", Amount: -100}, {Account: ledger.UserPending, Currency: "MXN", Amount: 100}}}

	type built struct {
		name     string
		items    []types.TransactWriteItem
		clawback bool
	}
	all := []built{{"place", st.buildPlace(place, 7), false}}
	settled := b
	settled.EffectiveVersion, settled.Outcome, settled.Payout = 1, "won", 200
	for _, c := range []struct {
		b bet.Bet
		v int64
		o settlement.Outcome
	}{{b, 1, settlement.Won}, {b, 1, settlement.Lost}, {b, 1, settlement.Void},
		{settled, 2, settlement.Lost}, {settled, 2, settlement.Void}} {
		p, _, err := settlement.MakePlan(c.b, c.v, c.o)
		if err != nil {
			t.Fatal(err)
		}
		items, err := st.buildSettle(p, 7)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, built{string(c.o), items, p.Clawback})
	}
	lost := b
	lost.EffectiveVersion, lost.Outcome = 1, "lost"
	p, _, _ := settlement.MakePlan(lost, 2, settlement.Won)
	items, _ := st.buildSettle(p, 7)
	all = append(all, built{"lost->won", items, p.Clawback})

	sawClawback := false
	for _, bt := range all {
		for _, it := range bt.items {
			u := it.Update
			if u == nil || !strings.HasPrefix(*u.UpdateExpression, "SET #av = #av + :da") {
				continue
			}
			da, _ := strconv.ParseInt(u.ExpressionAttributeValues[":da"].(*types.AttributeValueMemberN).Value, 10, 64)
			guarded := strings.Contains(*u.ConditionExpression, "#av >= :needA")
			if !strings.Contains(*u.ConditionExpression, "#seq = :read") {
				t.Errorf("%s: balance write without the user_seq condition", bt.name)
			}
			switch {
			case da < 0 && bt.clawback:
				sawClawback = true
				if guarded {
					t.Errorf("%s: clawback must be allowed to go negative", bt.name)
				}
			case da < 0 && !guarded:
				t.Errorf("%s: lowers available by %d without the available condition", bt.name, -da)
			}
		}
	}
	if !sawClawback {
		t.Fatal("no clawback case was built; the test proves nothing")
	}
}
