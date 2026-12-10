// Package dynamo is the only package that imports the AWS SDK (G-12).
// Items and keys follow docs/data-and-events.md.
package dynamo

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/nicodelara/draftea-wallet-settlement/src/internal/bet"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/ledger"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/odds"
	"github.com/nicodelara/draftea-wallet-settlement/src/internal/wallet"
)

type Store struct {
	DB          *dynamodb.Client
	Table       string
	Shards      int // by_market GSI shard count: configuration, not a business number (G-15)
	MaxAttempts int // optimistic loop bound for placement (U-1)
}

var ErrNotFound = errors.New("not found")

// Keys.
func userPK(userID string) string        { return "user#" + userID }
func balanceSK(c ledger.Currency) string { return "balance#" + string(c) }
func txSK(txID string) string            { return "tx#" + txID }
func betPK(betID string) string          { return "bet#" + betID }
func key(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"PK": s(pk), "SK": s(sk)}
}

func (st *Store) shard(betID string) int {
	h := fnv.New32a()
	h.Write([]byte(betID))
	return int(h.Sum32() % uint32(st.Shards))
}

// Attribute helpers.
func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func getS(m map[string]types.AttributeValue, k string) string {
	if v, ok := m[k].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func getN(m map[string]types.AttributeValue, k string) (int64, error) {
	v, ok := m[k].(*types.AttributeValueMemberN)
	if !ok {
		return 0, nil
	}
	// A number that does not fit int64 is an error, never a wrap (G-02).
	return strconv.ParseInt(v.Value, 10, 64)
}

func (st *Store) getItem(ctx context.Context, k map[string]types.AttributeValue) (map[string]types.AttributeValue, error) {
	out, err := st.DB.GetItem(ctx, &dynamodb.GetItemInput{TableName: &st.Table, Key: k, ConsistentRead: aws.Bool(true)})
	if err != nil {
		return nil, err
	}
	if out.Item == nil {
		return nil, ErrNotFound
	}
	return out.Item, nil
}

// GetBalance is a strongly consistent read (U-1).
func (st *Store) GetBalance(ctx context.Context, userID string, c ledger.Currency) (wallet.Balance, error) {
	it, err := st.getItem(ctx, key(userPK(userID), balanceSK(c)))
	if err != nil {
		return wallet.Balance{}, err
	}
	b := wallet.Balance{UserID: userID, Currency: c}
	var e1, e2, e3 error
	var av, ps int64
	av, e1 = getN(it, "available")
	ps, e2 = getN(it, "pending_stakes")
	b.UserSeq, e3 = getN(it, "user_seq")
	if err := errors.Join(e1, e2, e3); err != nil {
		return b, err
	}
	b.Available, b.PendingStakes = ledger.Cents(av), ledger.Cents(ps)
	return b, nil
}

func (st *Store) GetBet(ctx context.Context, id string) (bet.Bet, error) {
	it, err := st.getItem(ctx, key(betPK(id), "bet"))
	if err != nil {
		return bet.Bet{}, err
	}
	return decodeBet(it)
}

func encodeBet(b bet.Bet, shard int) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": s(betPK(b.ID)), "SK": s("bet"),
		"gsi_pk": s(fmt.Sprintf("market#%s#%d", b.MarketID, shard)), "gsi_sk": s(betPK(b.ID)),
		"bet_id": s(b.ID), "user_id": s(b.UserID), "market_id": s(b.MarketID), "selection": s(b.Selection),
		"currency": s(string(b.Currency)), "stake": n(int64(b.Stake)), "odds": n(int64(b.Odds)),
		"odds_version": n(b.OddsVersion), "status": s(b.Status), "created_at": s(b.CreatedAt.UTC().Format(time.RFC3339Nano)),
	}
}

func decodeBet(it map[string]types.AttributeValue) (bet.Bet, error) {
	b := bet.Bet{ID: getS(it, "bet_id"), UserID: getS(it, "user_id"), MarketID: getS(it, "market_id"),
		Selection: getS(it, "selection"), Currency: ledger.Currency(getS(it, "currency")),
		Status: getS(it, "status"), Outcome: getS(it, "outcome")}
	var stake, o, payout int64
	var errs [5]error
	stake, errs[0] = getN(it, "stake")
	o, errs[1] = getN(it, "odds")
	b.OddsVersion, errs[2] = getN(it, "odds_version")
	payout, errs[3] = getN(it, "payout")
	b.EffectiveVersion, errs[4] = getN(it, "effective_version")
	b.Stake, b.Odds, b.Payout = ledger.Cents(stake), odds.Odds(o), ledger.Cents(payout)
	b.CreatedAt, _ = time.Parse(time.RFC3339Nano, getS(it, "created_at"))
	return b, errors.Join(errs[:]...)
}

func encodePostings(ps []ledger.Posting) types.AttributeValue {
	l := make([]types.AttributeValue, len(ps))
	for i, p := range ps {
		l[i] = &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
			"account": s(p.Account), "currency": s(string(p.Currency)), "amount": n(int64(p.Amount))}}
	}
	return &types.AttributeValueMemberL{Value: l}
}

// DecodePostings is exported for the invariant checks in tests.
func DecodePostings(it map[string]types.AttributeValue) ([]ledger.Posting, error) {
	l, _ := it["postings"].(*types.AttributeValueMemberL)
	if l == nil {
		return nil, nil
	}
	var out []ledger.Posting
	for _, v := range l.Value {
		m, ok := v.(*types.AttributeValueMemberM)
		if !ok {
			return nil, fmt.Errorf("posting is not a map")
		}
		a, err := getN(m.Value, "amount")
		if err != nil {
			return nil, err
		}
		out = append(out, ledger.Posting{Account: getS(m.Value, "account"), Currency: ledger.Currency(getS(m.Value, "currency")), Amount: ledger.Cents(a)})
	}
	return out, nil
}

// cancelReasons returns the per-item codes of a cancelled transaction, in item order.
func cancelReasons(err error) ([]string, bool) {
	var tce *types.TransactionCanceledException
	if !errors.As(err, &tce) {
		return nil, false
	}
	codes := make([]string, len(tce.CancellationReasons))
	for i, r := range tce.CancellationReasons {
		codes[i] = aws.ToString(r.Code)
	}
	return codes, true
}
