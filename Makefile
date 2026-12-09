-include .env
export

MIGRATIONS_DIR := migrations
OPENAPI_SPEC := contracts/openapi/trip-service.openapi.yaml
GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT := $(CURDIR)/bin/golangci-lint/$(GOLANGCI_LINT_VERSION)/golangci-lint
GREMLINS_VERSION := v0.6.0
GREMLINS := $(CURDIR)/bin/gremlins/$(GREMLINS_VERSION)/gremlins
MUTATION_REPORT_DIR ?= reports/mutation/latest
IMAGE ?= trip-service:lab4
DOCKER_NODE ?= tripgo-local-control-plane
DOCKER_NETWORK ?= kind
DOCKER_CONTAINER_NAME ?= trip-service
DOCKER_HTTP_PORT ?= 8080
DOCKER_GRPC_PORT ?= 9091
DOCKER_ENV_FILE ?= .env
DOCKER_DATABASE_URL ?= postgres://tripgo:tripgo@$(DOCKER_NODE):30403/tripgo?sslmode=disable
DOCKER_PUSH_HTTP_URL ?= http://$(DOCKER_NODE):30408
DOCKER_PUSH_GRPC_ADDR ?= $(DOCKER_NODE):30409
DOCKER_OTLP_ENDPOINT ?= http://$(DOCKER_NODE):30406
DOCKER_BROKER_BROKERS ?= $(DOCKER_NODE):30402
DOCKER_BROKER_DIAL_ADDRESS_MAP ?= $(BROKER_BROKERS)=$(DOCKER_BROKER_BROKERS)

.PHONY: build run migrate migrate-down migrate-status generate docker-build docker-run lint fmt test test-integration test-position-pool-load cover test-mutation

run:
	go run ./cmd/trip-service

build:
	go build -o bin/trip-service ./cmd/trip-service

migrate:
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" up

migrate-down:
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" down-to 0

migrate-status:
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" status

generate:
	go tool oapi-codegen \
		-generate types,chi-server \
		-package generated \
		-o internal/generated/api.gen.go \
		-include-operation-ids createTrip,getTrip,finishTrip,createTripPosition,listTripPositions,health,ready \
		$(OPENAPI_SPEC)
	protoc \
		--plugin=protoc-gen-go="$$(go tool -n protoc-gen-go)" \
		--plugin=protoc-gen-go-grpc="$$(go tool -n protoc-gen-go-grpc)" \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/fancyqqq/tripgo-avito/internal/generated/push/v1 \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/fancyqqq/tripgo-avito/internal/generated/push/v1 \
		-I contracts/proto contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	go tool mockgen -source internal/grpc/contract.go -destination internal/grpc/mocks_test.go -package grpc
	go tool mockgen -destination internal/gateway/push/grpc_mocks_test.go -package push github.com/fancyqqq/tripgo-avito/internal/generated/push/v1 PushServiceClient
	go tool mockgen -source internal/infra/kafka/contract.go -destination internal/infra/kafka/mocks_test.go -package kafka
	go tool mockgen -source internal/gateway/events/contract.go -destination internal/gateway/events/mocks_test.go -package events
	go tool mockgen -source internal/usecase/trip/finish/events_contract.go -destination internal/usecase/trip/finish/events_mocks_test.go -package finish_test
	go tool mockgen -source internal/consumer/tripcommands/contract.go -destination internal/consumer/tripcommands/mocks_test.go -package tripcommands
	go tool mockgen -source internal/usecase/trip/createcommand/contract.go -destination internal/usecase/trip/createcommand/mocks_test.go -package createcommand
	PATH="$$(dirname "$$(go tool -n mockgen)"):$$PATH" go generate ./...

docker-build:
	docker build -f deploy/Dockerfile -t "$(IMAGE)" .

docker-run:
	docker run --rm --name "$(DOCKER_CONTAINER_NAME)" --network "$(DOCKER_NETWORK)" -p "$(DOCKER_HTTP_PORT):8080" -p "$(DOCKER_GRPC_PORT):9091" \
		--env-file "$(DOCKER_ENV_FILE)" \
		-e HTTP_ADDR=:8080 \
		-e GRPC_ADDR=:9091 \
		-e DATABASE_URL='$(DOCKER_DATABASE_URL)' \
		-e PUSH_HTTP_URL='$(DOCKER_PUSH_HTTP_URL)' \
		-e PUSH_GRPC_ADDR='$(DOCKER_PUSH_GRPC_ADDR)' \
		-e BROKER_BROKERS='$(DOCKER_BROKER_BROKERS)' \
		-e BROKER_DIAL_ADDRESS_MAP='$(DOCKER_BROKER_DIAL_ADDRESS_MAP)' \
		-e OTEL_EXPORTER_OTLP_ENDPOINT='$(DOCKER_OTLP_ENDPOINT)' \
		"$(IMAGE)"

$(GOLANGCI_LINT):
	mkdir -p "$(@D)"
	curl -sSfL https://golangci-lint.run/install.sh -o "$(@D)/install.sh"
	sh "$(@D)/install.sh" -b "$(@D)" $(GOLANGCI_LINT_VERSION)
	rm "$(@D)/install.sh"

lint: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" run ./...

fmt: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" fmt ./...

test:
	go test -race -cover ./...

test-integration:
	go test -race -count=1 -tags integration ./...

test-position-pool-load: build
	python3 scripts/position-pool-load.py

$(GREMLINS):
	GOBIN="$(@D)" go install github.com/go-gremlins/gremlins/cmd/gremlins@$(GREMLINS_VERSION)

test-mutation: $(GREMLINS)
	mkdir -p "$(MUTATION_REPORT_DIR)"
	"$(GREMLINS)" unleash --config .gremlins.yaml --output "$(MUTATION_REPORT_DIR)/domain.json" "$(CURDIR)/internal/domain"
	"$(GREMLINS)" unleash --config .gremlins.yaml --output "$(MUTATION_REPORT_DIR)/usecase.json" "$(CURDIR)/internal/usecase"

cover:
	go test -coverpkg=./internal/usecase/...,./internal/domain/... -coverprofile=coverage.out ./internal/usecase/... ./internal/domain/...
	go tool cover -func=coverage.out | tail -n 1
