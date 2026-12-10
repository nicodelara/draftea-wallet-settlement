package dynamo

import (
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
)

// balanceChange is the only way a transaction touches a balance item (G-03).
type balanceChange struct {
	UserID     string
	Currency   ledger.Currency
	DAvailable ledger.Cents
	DPending   ledger.Cents
	ReadSeq    int64 // user_seq seen by the strongly consistent read (U-1)
	Clawback   bool  // only a re-settlement that lowers available sets this (G-09)
}

func (st *Store) balanceUpdate(c balanceChange) types.TransactWriteItem {
	names := map[string]string{"#av": "available", "#ps": "pending_stakes", "#seq": "user_seq"}
	vals := map[string]types.AttributeValue{
		":da": n(int64(c.DAvailable)), ":dp": n(int64(c.DPending)),
		":read": n(c.ReadSeq), ":next": n(c.ReadSeq + 1),
	}
	// attribute_exists: no balance in this currency means currency_mismatch, never an implicit create (A-09).
	// user_seq = :read: optimistic lock, so :next is the value written on the ledger items too (U-1).
	cond := "attribute_exists(PK) AND #seq = :read"
	if c.DAvailable < 0 && !c.Clawback {
		// The guard against overdraft lives in the write, not in the read (ADR-002).
		cond += " AND #av >= :needA"
		vals[":needA"] = n(-int64(c.DAvailable))
	}
	if c.DPending < 0 {
		// A settlement can only release a stake that is pending.
		cond += " AND #ps >= :needP"
		vals[":needP"] = n(-int64(c.DPending))
	}
	return types.TransactWriteItem{Update: &types.Update{
		TableName: &st.Table, Key: key(userPK(c.UserID), balanceSK(c.Currency)),
		UpdateExpression:          ptr("SET #av = #av + :da, #ps = #ps + :dp, #seq = :next"),
		ConditionExpression:       ptr(cond),
		ExpressionAttributeNames:  names,
		ExpressionAttributeValues: vals,
	}}
}

// ledgerPut appends one ledger transaction. attribute_not_exists makes the ID the
// idempotency guard (ADR-003); the ledger is never updated (G-04).
func (st *Store) ledgerPut(userID, txID, typ string, seq int64, ps []ledger.Posting, extra map[string]types.AttributeValue) types.TransactWriteItem {
	it := map[string]types.AttributeValue{
		"PK": s(userPK(userID)), "SK": s(txSK(txID)), "tx_id": s(txID), "type": s(typ),
		// One currency per ledger item, so the translator can key on (user, currency, user_seq) (U-2).
		"currency": s(string(ps[0].Currency)),
		"user_seq": n(seq), "postings": encodePostings(ps), "created_at": s(time.Now().UTC().Format(time.RFC3339Nano)),
	}
	for k, v := range extra {
		it[k] = v
	}
	return types.TransactWriteItem{Put: &types.Put{TableName: &st.Table, Item: it, ConditionExpression: ptr("attribute_not_exists(PK)")}}
}

func ptr(v string) *string { return &v }
