.PHONY: generate migrate migrate-down run test test-integration lint

# Подхватывает .env, который создаёт tripgoctl environment start.
load_env = set -a; [ -f .env ] && . ./.env; set +a;

generate:
	go tool oapi-codegen \
		-generate types,chi-server \
		-package api \
		-include-operation-ids createTrip,getTrip,finishTrip,createTripPosition,listTripPositions,health,ready \
		-o api/api.gen.go \
		contracts/openapi/trip-service.openapi.yaml
	mkdir -p internal/generated
	@set -e; plugins=$$(mktemp -d); trap 'rm -rf "$$plugins"' EXIT; \
	go build -o "$$plugins/protoc-gen-go" google.golang.org/protobuf/cmd/protoc-gen-go; \
	go build -o "$$plugins/protoc-gen-go-grpc" google.golang.org/grpc/cmd/protoc-gen-go-grpc; \
	PATH="$$plugins:$$PATH" protoc -I contracts/proto \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/sonjiwu2/tripgo/internal/generated/push/v1 \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/sonjiwu2/tripgo/internal/generated/push/v1 \
		trip/v1/trip_service.proto push/v1/push.proto
	go generate ./...

migrate:
	$(load_env) go tool goose -dir migrations postgres "$$DATABASE_URL" up

migrate-down:
	$(load_env) go tool goose -dir migrations postgres "$$DATABASE_URL" down

run:
	$(load_env) go run ./cmd/trip-service

test:
	$(load_env) go test -race ./...
	$(load_env) go test -race -coverprofile=cover.out ./internal/domain/... ./internal/usecase/...
	go tool cover -func=cover.out | grep total

test-integration:
	$(load_env) go test -race -p 1 -tags=integration ./internal/repository/... ./internal/consumer/...

lint:
	$(load_env) golangci-lint run ./...
