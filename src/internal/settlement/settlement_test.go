package settlement

import (
	"testing"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

// ST-2 (unit)
func TestPostingsZeroSumPerOutcome(t *testing.T) {
	for _, c := range []struct {
		o                 Outcome
		credit, available ledger.Cents
	}{{Won, 183, 183}, {Lost, 0, 0}, {Void, 100, 100}} {
		ps := Postings(c.o, 100, c.credit, "MXN")
		if err := ledger.CheckZeroSum(ps); err != nil {
			t.Fatalf("%s: %v", c.o, err)
		}
		var av, pend ledger.Cents
		for _, p := range ps {
			switch p.Account {
			case ledger.UserAvailable:
				av += p.Amount
			case ledger.UserPending:
				pend += p.Amount
			}
		}
		if av != c.available || pend != -100 {
			t.Fatalf("%s: available %+d pending %+d", c.o, av, pend)
		}
		if err := ledger.CheckZeroSum(append(ps, ledger.Negate(ps)...)); err != nil {
			t.Fatalf("%s: reversal: %v", c.o, err)
		}
	}
}

func TestMakePlan(t *testing.T) {
	open := bet.Bet{ID: "b", Stake: 100, Odds: 20000, Currency: "MXN"}
	settled := open
	settled.EffectiveVersion, settled.Outcome, settled.Payout = 2, string(Won), 200

	if p, r, err := MakePlan(open, 1, Won); err != nil || r != 0 || p.Kind != First || p.Payout != 200 {
		t.Fatalf("first: %+v %v %v", p, r, err)
	}
	for _, v := range []int64{1, 2} {
		if _, r, _ := MakePlan(settled, v, Lost); r != NoOpVersion {
			t.Fatalf("v%d on effective 2 must be NoOpVersion, got %v", v, r)
		}
	}
	if _, r, _ := MakePlan(settled, 3, Won); r != NoOpUnchanged {
		t.Fatalf("same outcome must be NoOpUnchanged, got %v", r)
	}
	p, _, _ := MakePlan(settled, 3, Lost)
	if p.Kind != Resettle || !p.Clawback || p.PrevVersion != 2 || p.PrevPayout != 200 || p.Payout != 0 {
		t.Fatalf("won->lost must be a clawback re-settlement: %+v", p)
	}
	if p, _, _ := MakePlan(settled, 3, Void); p.Clawback != true || p.Payout != 100 {
		t.Fatalf("won->void lowers available: %+v", p)
	}
	if _, _, err := MakePlan(open, 0, Won); err == nil {
		t.Fatal("version 0 must be rejected")
	}
}
