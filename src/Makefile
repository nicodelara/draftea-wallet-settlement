# Unit tests need nothing; ARGS=-v shows test names and logs; integration tests need DynamoDB Local (make dynamodb-up).
DYNAMODB_ENDPOINT ?= http://localhost:8000

.PHONY: vet test test-integration test-stress fuzz dynamodb-up dynamodb-down

vet:
	go vet ./...
	go vet -tags=integration ./...

test:
	go test -race ./...

test-integration:
	DYNAMODB_ENDPOINT=$(DYNAMODB_ENDPOINT) go test -race -tags=integration -count=1 $(ARGS) ./...

# The concurrency tests three times in a row, to catch flakiness.
test-stress:
	DYNAMODB_ENDPOINT=$(DYNAMODB_ENDPOINT) go test -race -tags=integration -count=3 ./...

fuzz:
	go test -run='^$$' -fuzz=FuzzPayoutMatchesBigInt -fuzztime=30s ./internal/odds

dynamodb-up:
	docker compose up -d dynamodb

dynamodb-down:
	docker compose down
