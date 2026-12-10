package dynamo

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// CreateTable creates the single table and the by_market GSI (data-and-events.md).
func CreateTable(ctx context.Context, db *dynamodb.Client, name string) error {
	str := types.ScalarAttributeTypeS
	_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:   &name,
		BillingMode: types.BillingModePayPerRequest,
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: ptr("PK"), AttributeType: str}, {AttributeName: ptr("SK"), AttributeType: str},
			{AttributeName: ptr("gsi_pk"), AttributeType: str}, {AttributeName: ptr("gsi_sk"), AttributeType: str},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: ptr("PK"), KeyType: types.KeyTypeHash}, {AttributeName: ptr("SK"), KeyType: types.KeyTypeRange},
		},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndex{{
			IndexName: ptr("by_market"),
			KeySchema: []types.KeySchemaElement{
				{AttributeName: ptr("gsi_pk"), KeyType: types.KeyTypeHash}, {AttributeName: ptr("gsi_sk"), KeyType: types.KeyTypeRange},
			},
			Projection: &types.Projection{ProjectionType: types.ProjectionTypeInclude, NonKeyAttributes: []string{
				"user_id", "currency", "selection", "stake", "odds", "status", "outcome", "effective_version"}},
		}},
	})
	if err != nil {
		return err
	}
	return dynamodb.NewTableExistsWaiter(db).Wait(ctx, &dynamodb.DescribeTableInput{TableName: &name}, 60e9)
}
