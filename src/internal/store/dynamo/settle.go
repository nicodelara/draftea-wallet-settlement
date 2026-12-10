package dynamo

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/settlement"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

// buildSettle returns the transaction items for a plan: balance first, bet last.
func (st *Store) buildSettle(p settlement.Plan, readSeq int64) ([]types.TransactWriteItem, error) {
	b := p.Bet
	newPs := settlement.Postings(p.Outcome, b.Stake, p.Payout, b.Currency)
	if err := ledger.CheckZeroSum(newPs); err != nil {
		return nil, err
	}
	seq := readSeq + 1 // one user_seq per balance transaction, shared by its ledger items (U-1)
	settleExtra := map[string]types.AttributeValue{"bet_id": s(b.ID), "outcome": s(string(p.Outcome)), "payout": n(int64(p.Payout)), "result_version": n(p.Version)}
	betNames := map[string]string{"#st": "status", "#oc": "outcome", "#pay": "payout", "#ev": "effective_version"}
	betVals := map[string]types.AttributeValue{":st": s("settled"), ":oc": s(string(p.Outcome)), ":pay": n(int64(p.Payout)), ":v": n(p.Version)}

	var items []types.TransactWriteItem
	var betCond string
	switch p.Kind {
	case settlement.First:
		items = append(items,
			st.balanceUpdate(balanceChange{UserID: b.UserID, Currency: b.Currency, DAvailable: p.Payout, DPending: -b.Stake, ReadSeq: readSeq}),
			st.ledgerPut(b.UserID, ledger.SettleTxID(b.ID, p.Version), "settle", seq, newPs, settleExtra))
		// First settlement only if the bet was never settled. A status check here
		// would let a late older version pay a second time (ADR-006, G-08).
		betCond = "attribute_exists(PK) AND attribute_not_exists(#ev)"
	case settlement.Resettle:
		prevPs := settlement.Postings(p.PrevOutcome, b.Stake, p.PrevPayout, b.Currency)
		settleExtra["supersedes_tx"] = s(ledger.SettleTxID(b.ID, p.PrevVersion))
		settleExtra["previous_outcome"] = s(string(p.PrevOutcome))
		settleExtra["previous_payout"] = n(int64(p.PrevPayout))
		items = append(items,
			// Reversal and new settlement cancel out on pending_stakes; available moves by the difference.
			st.balanceUpdate(balanceChange{UserID: b.UserID, Currency: b.Currency, DAvailable: p.Payout - p.PrevPayout, ReadSeq: readSeq, Clawback: p.Clawback}),
			st.ledgerPut(b.UserID, ledger.ReverseTxID(b.ID, p.PrevVersion), "reverse", seq, ledger.Negate(prevPs), map[string]types.AttributeValue{"bet_id": s(b.ID)}),
			st.ledgerPut(b.UserID, ledger.SettleTxID(b.ID, p.Version), "settle", seq, newPs, settleExtra))
		// Re-settle only from the version we read, and only upwards.
		betCond = "#ev = :p AND :p < :v"
		betVals[":p"] = n(p.PrevVersion)
	default:
		return nil, fmt.Errorf("unknown plan kind %d", p.Kind)
	}
	items = append(items, types.TransactWriteItem{Update: &types.Update{
		TableName: &st.Table, Key: key(betPK(b.ID), "bet"),
		UpdateExpression:          ptr("SET #st = :st, #oc = :oc, #pay = :pay, #ev = :v"),
		ConditionExpression:       ptr(betCond),
		ExpressionAttributeNames:  betNames,
		ExpressionAttributeValues: betVals,
	}})
	return items, nil
}

// Commit makes one attempt; the Settler owns the retry loop.
func (st *Store) Commit(ctx context.Context, p settlement.Plan) error {
	b := p.Bet
	bal, err := st.GetBalance(ctx, b.UserID, b.Currency) // strongly consistent (U-1)
	if errors.Is(err, ErrNotFound) {
		return wallet.ErrCurrencyMismatch // credit only the currency stored on the bet (A-09)
	}
	if err != nil {
		return err
	}
	dA, dP := p.Payout-p.PrevPayout, -b.Stake
	if p.Kind == settlement.Resettle {
		dP = 0
	}
	if _, err := bal.Apply(dA, dP); err != nil {
		return err // overflow: refuse before writing (G-02)
	}
	items, err := st.buildSettle(p, bal.UserSeq)
	if err != nil {
		return err
	}
	_, err = st.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if err == nil {
		return nil
	}
	codes, cancelled := cancelReasons(err)
	if !cancelled {
		return err
	}
	last := len(items) - 1
	switch {
	case len(codes) == len(items) && codes[last] == "ConditionalCheckFailed":
		return settlement.ErrVersionConflict
	case len(codes) == len(items) && anyCode(codes[1:last], "ConditionalCheckFailed"):
		return fmt.Errorf("%w: %v", settlement.ErrLedgerIDExists, codes)
	}
	// Balance condition (user_seq moved) or TransactionConflict.
	return wallet.ErrContention
}

func anyCode(codes []string, c string) bool {
	for _, x := range codes {
		if x == c {
			return true
		}
	}
	return false
}
