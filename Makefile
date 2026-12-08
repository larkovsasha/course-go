ifneq (,$(wildcard ./.env))
    include .env
    export
endif

.PHONY: generate migrate run test test-integration lint

generate:
	go tool oapi-codegen -config openapi.yaml contracts/openapi/trip-service.openapi.yaml
	go build -o bin/ google.golang.org/protobuf/cmd/protoc-gen-go google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="$(CURDIR)/bin:$$PATH" protoc -I contracts/proto \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/larkovsasha/course-go/internal/generated/push/v1 \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/larkovsasha/course-go/internal/generated/push/v1 \
		contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	go generate ./internal/...

migrate:
	go tool goose -dir ./migrations postgres "$(DATABASE_URL)" up

run:
	go run ./cmd/trip-service

test:
	go test -race -count=2 -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

test-integration:
	go test -race -count=2 -tags=integration ./internal/repository/... ./internal/infra/kafka

lint:
	golangci-lint run ./...
