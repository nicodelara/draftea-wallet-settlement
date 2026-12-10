// Package settlement settles one bet under the version guard (task 02; ADR-005, ADR-006).
package settlement

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

type Outcome string

const (
	Won  Outcome = "won"
	Lost Outcome = "lost"
	Void Outcome = "void"
)

type Result int

const (
	Settled       Result = iota + 1
	Resettled            // reversal plus new settlement
	NoOpVersion          // effective_version >= v
	NoOpUnchanged        // higher version, same outcome: no write (ADR-006)
)

var (
	ErrVersionConflict    = errors.New("bet version condition failed")
	ErrLedgerIDExists     = errors.New("ledger transaction id already exists")
	ErrInvariantViolation = errors.New("invariant violation")
	ErrInvalidInput       = errors.New("invalid settlement input")
)

type PlanKind int

const (
	First PlanKind = iota + 1
	Resettle
)

// Plan is a settlement decided from one read of the bet. It holds no AWS types.
type Plan struct {
	Kind                 PlanKind
	Bet                  bet.Bet
	Version, PrevVersion int64
	Outcome, PrevOutcome Outcome
	Payout, PrevPayout   ledger.Cents // credit to available, including the returned stake
	Clawback             bool         // re-settlement that lowers available: the only write allowed without "available >= x" (G-09)
}

// Credit is what an outcome credits to available: won pays the payout, void returns the stake.
func Credit(o Outcome, stake, payout ledger.Cents) ledger.Cents {
	switch o {
	case Won:
		return payout
	case Void:
		return stake
	}
	return 0
}

// Postings of a settlement; credit is Credit(o, ...). Signed change per account, zero per currency.
func Postings(o Outcome, stake, credit ledger.Cents, c ledger.Currency) []ledger.Posting {
	ps := []ledger.Posting{{Account: ledger.UserPending, Currency: c, Amount: -stake}}
	switch o {
	case Won:
		ps = append(ps,
			ledger.Posting{Account: ledger.UserAvailable, Currency: c, Amount: stake},
			ledger.Posting{Account: ledger.HousePayouts, Currency: c, Amount: -(credit - stake)},
			ledger.Posting{Account: ledger.UserAvailable, Currency: c, Amount: credit - stake})
	case Lost:
		ps = append(ps, ledger.Posting{Account: ledger.HouseRevenue, Currency: c, Amount: stake})
	case Void:
		ps = append(ps, ledger.Posting{Account: ledger.UserAvailable, Currency: c, Amount: stake})
	}
	return ps
}

// MakePlan decides from one read of the bet what applying version v with outcome o means.
// It returns a no-op Result instead of a plan when nothing must be written.
func MakePlan(b bet.Bet, v int64, o Outcome) (Plan, Result, error) {
	if v < 1 || (o != Won && o != Lost && o != Void) {
		return Plan{}, 0, ErrInvalidInput
	}
	credit := Credit(o, b.Stake, 0)
	if o == Won {
		p, err := odds.Payout(b.Stake, b.Odds)
		if err != nil {
			return Plan{}, 0, err
		}
		credit = p
	}
	plan := Plan{Bet: b, Version: v, Outcome: o, Payout: credit}
	switch {
	case b.EffectiveVersion == 0:
		plan.Kind = First
	case b.EffectiveVersion >= v:
		// An older or repeated version never overwrites a newer one.
		return Plan{}, NoOpVersion, nil
	case Outcome(b.Outcome) == o:
		return Plan{}, NoOpUnchanged, nil
	default:
		plan.Kind = Resettle
		plan.PrevVersion, plan.PrevOutcome, plan.PrevPayout = b.EffectiveVersion, Outcome(b.Outcome), b.Payout
		plan.Clawback = plan.Payout < plan.PrevPayout
	}
	return plan, 0, nil
}

// Store is implemented by internal/store/dynamo. Commit makes one attempt.
type Store interface {
	GetBet(ctx context.Context, id string) (bet.Bet, error)
	// Commit returns ErrVersionConflict, ErrLedgerIDExists, wallet.ErrContention,
	// wallet.ErrCurrencyMismatch or ledger.ErrOverflow.
	Commit(ctx context.Context, p Plan) error
}

type Settler struct {
	Store       Store
	MaxAttempts int
	// ContentionRetries counts retries caused by user_seq or transaction conflicts (U-1).
	ContentionRetries atomic.Int64
}

// SettleBet re-reads the bet on every attempt: the read decides between no-op,
// first settlement and re-settlement, and the conditions protect (ADR-006).
func (s *Settler) SettleBet(ctx context.Context, betID string, v int64, o Outcome) (Result, error) {
	for attempt := 0; attempt < s.MaxAttempts; attempt++ {
		b, err := s.Store.GetBet(ctx, betID)
		if err != nil {
			return 0, err
		}
		plan, noop, err := MakePlan(b, v, o)
		if err != nil || noop != 0 {
			return noop, err
		}
		err = s.Store.Commit(ctx, plan)
		switch {
		case err == nil:
			if plan.Kind == First {
				return Settled, nil
			}
			return Resettled, nil
		case errors.Is(err, ErrVersionConflict):
			// Someone else moved the bet; the next read decides what we are.
		case errors.Is(err, wallet.ErrContention):
			s.ContentionRetries.Add(1)
		case errors.Is(err, ErrLedgerIDExists):
			// The bet condition held but the ledger ID exists: the ledger and the bet disagree.
			return 0, fmt.Errorf("%w: bet %s version %d: %v", ErrInvariantViolation, betID, v, err)
		default:
			return 0, err
		}
		if err := sleep(ctx, attempt); err != nil {
			return 0, err
		}
	}
	return 0, wallet.ErrContention
}

type Item struct {
	BetID, UserID string
	Version       int64
	Outcome       Outcome
}

// SettleBatch settles bets of the same user serially and different users concurrently,
// so a worker never conflicts with itself on user_seq (U-1, ADR-005).
func (s *Settler) SettleBatch(ctx context.Context, items []Item) []error {
	errs := make([]error, len(items))
	byUser := map[string][]int{}
	var order []string
	for i, it := range items {
		if _, ok := byUser[it.UserID]; !ok {
			order = append(order, it.UserID)
		}
		byUser[it.UserID] = append(byUser[it.UserID], i)
	}
	var wg sync.WaitGroup
	for _, u := range order {
		wg.Add(1)
		go func(idx []int) {
			defer wg.Done()
			for _, i := range idx {
				_, errs[i] = s.SettleBet(ctx, items[i].BetID, items[i].Version, items[i].Outcome)
			}
		}(byUser[u])
	}
	wg.Wait()
	return errs
}

// sleep is a jittered, growing backoff between attempts.
func sleep(ctx context.Context, attempt int) error {
	d := time.Duration(1+min(attempt, 20)) * time.Millisecond
	d += time.Duration(rand.Int64N(int64(d)))
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
