package dynamo

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

const placeLedgerIdx = 1 // item order: balance, ledger, bet

func (st *Store) buildPlace(p bet.PlacementPlan, readSeq int64) []types.TransactWriteItem {
	b := p.Bet
	betPut := types.TransactWriteItem{Put: &types.Put{TableName: &st.Table, Item: encodeBet(b, st.shard(b.ID)),
		ConditionExpression: ptr("attribute_not_exists(PK)")}}
	return []types.TransactWriteItem{
		st.balanceUpdate(balanceChange{UserID: b.UserID, Currency: b.Currency, DAvailable: -b.Stake, DPending: b.Stake, ReadSeq: readSeq}),
		st.ledgerPut(b.UserID, p.TxID, "place", readSeq+1, p.Postings, map[string]types.AttributeValue{
			"bet_id": s(b.ID), "request_hash": s(p.RequestHash)}),
		betPut,
	}
}

// Place runs the optimistic loop of U-1: strongly consistent read, conditional write, retry.
// The read picks the error; the conditions in buildPlace protect correctness.
func (st *Store) Place(ctx context.Context, p bet.PlacementPlan) (bet.Bet, bool, error) {
	b := p.Bet
	for attempt := 0; attempt < st.MaxAttempts; attempt++ {
		bal, err := st.GetBalance(ctx, b.UserID, b.Currency)
		switch {
		case errors.Is(err, ErrNotFound):
			return st.rejectUnlessReplay(ctx, p, wallet.ErrCurrencyMismatch)
		case err != nil:
			return bet.Bet{}, false, err
		case bal.Available < b.Stake:
			// An earlier attempt with this key may be what spent the funds: replay first.
			return st.rejectUnlessReplay(ctx, p, wallet.ErrInsufficientFunds)
		}
		if _, err := bal.Apply(-b.Stake, b.Stake); err != nil {
			return bet.Bet{}, false, err
		}
		_, err = st.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: st.buildPlace(p, bal.UserSeq)})
		if err == nil {
			return b, false, nil
		}
		codes, cancelled := cancelReasons(err)
		if !cancelled {
			return bet.Bet{}, false, err
		}
		if len(codes) > placeLedgerIdx && codes[placeLedgerIdx] == "ConditionalCheckFailed" {
			// The ledger ID exists: this key is already committed.
			if rb, replayed, rerr := st.replay(ctx, p); rerr != nil || replayed {
				return rb, replayed, rerr
			}
		}
		// Balance moved (user_seq or funds) or a transaction conflict: the next read decides.
		if err := backoff(ctx, attempt); err != nil {
			return bet.Bet{}, false, err
		}
	}
	return bet.Bet{}, false, wallet.ErrContention
}

func (st *Store) rejectUnlessReplay(ctx context.Context, p bet.PlacementPlan, cause error) (bet.Bet, bool, error) {
	b, replayed, err := st.replay(ctx, p)
	if err != nil || replayed {
		return b, replayed, err
	}
	return bet.Bet{}, false, cause
}

// replay returns the committed bet for this key, or replayed=false if there is none.
func (st *Store) replay(ctx context.Context, p bet.PlacementPlan) (bet.Bet, bool, error) {
	b, hash, found, err := st.FindPlacement(ctx, p.Bet.UserID, p.ClientKey)
	if err != nil || !found {
		return bet.Bet{}, false, err
	}
	if hash != p.RequestHash {
		return bet.Bet{}, false, bet.ErrIdempotencyKeyReuse
	}
	return b, true, nil
}

func (st *Store) FindPlacement(ctx context.Context, userID, clientKey string) (bet.Bet, string, bool, error) {
	tx, err := st.getItem(ctx, key(userPK(userID), txSK(ledger.PlaceTxID(userID, clientKey))))
	if errors.Is(err, ErrNotFound) {
		return bet.Bet{}, "", false, nil
	}
	if err != nil {
		return bet.Bet{}, "", false, err
	}
	b, err := st.GetBet(ctx, getS(tx, "bet_id"))
	if err != nil {
		return bet.Bet{}, "", false, err
	}
	return b, getS(tx, "request_hash"), true, nil
}

func backoff(ctx context.Context, attempt int) error {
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
