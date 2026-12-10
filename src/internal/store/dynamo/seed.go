package dynamo

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

// SeedAccount is a test fixture, not the wallet service (not specified yet): it creates
// a balance item with a deposit ledger transaction, so zero-sum holds from the start.
func (st *Store) SeedAccount(ctx context.Context, userID string, c ledger.Currency, amount ledger.Cents) error {
	ps := []ledger.Posting{
		{Account: ledger.UserAvailable, Currency: c, Amount: amount},
		{Account: ledger.ExternalDeposits, Currency: c, Amount: -amount},
	}
	if err := ledger.CheckZeroSum(ps); err != nil {
		return err
	}
	bal := map[string]types.AttributeValue{
		"PK": s(userPK(userID)), "SK": s(balanceSK(c)), "currency": s(string(c)),
		"available": n(int64(amount)), "pending_stakes": n(0), "user_seq": n(1),
	}
	_, err := st.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: &st.Table, Item: bal, ConditionExpression: ptr("attribute_not_exists(PK)")}},
		st.ledgerPut(userID, ledger.DepositTxID("seed-"+userID+"-"+string(c)), "deposit", 1, ps, nil),
	}})
	return err
}
