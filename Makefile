SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c
export GOTOOLCHAIN := auto

BINARY_NAME := trip-service
OUT_DIR := out
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
OPENAPI_SPEC := contracts/openapi/trip-service.openapi.yaml
OPENAPI_OUTPUT := internal/generated/api.gen.go
PROTO_ROOT := contracts/proto
PROTO_OUT := internal/generated
PROTO_FILES := trip/v1/trip_service.proto push/v1/push.proto
PUSH_GO := github.com/imrtlDrifter/template/internal/generated/push/v1

ENV := set -a; source .env.example; if [ -f .env ]; then source .env; fi; set +a;
PACKAGES := ./internal/domain/... ./internal/service/...

.PHONY: build run test test-integration lint fmt clean deps migrate migrate-down generate generate-api generate-mocks generate-proto check mutation

build:
	mkdir -p $(OUT_DIR)
	go build -o $(OUT_DIR)/$(BINARY_NAME) ./cmd/trip-service

run:
	$(ENV) go run ./cmd/trip-service

test:
	mkdir -p $(OUT_DIR)
	go test -race -coverprofile=$(OUT_DIR)/coverage.out -coverpkg=$(shell go list $(PACKAGES) | paste -sd,) ./...
	go tool cover -func=$(OUT_DIR)/coverage.out

test-integration:
	$(ENV) go test -race -tags=integration -count=1 ./internal/repositories/... ./internal/consumer/...

lint:
	mkdir -p $(OUT_DIR)
	$(GOLANGCI_LINT) run
	$(GOLANGCI_LINT) fmt --diff --diff-colored=false | tee $(OUT_DIR)/format.diff
	test ! -s $(OUT_DIR)/format.diff

fmt:
	$(GOLANGCI_LINT) fmt

migrate:
	$(ENV) go run ./cmd/migrator up

migrate-down:
	$(ENV) go run ./cmd/migrator down

generate: generate-api generate-proto generate-mocks

generate-proto:
	mkdir -p $(OUT_DIR)/protoc $(PROTO_OUT)
	GOBIN="$(abspath $(OUT_DIR)/protoc)" go install google.golang.org/protobuf/cmd/protoc-gen-go google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="$(abspath $(OUT_DIR)/protoc):$$PATH" protoc -I $(PROTO_ROOT) \
		--go_out=$(PROTO_OUT) --go_opt=paths=source_relative --go_opt=Mpush/v1/push.proto=$(PUSH_GO) \
		--go-grpc_out=$(PROTO_OUT) --go-grpc_opt=paths=source_relative --go-grpc_opt=Mpush/v1/push.proto=$(PUSH_GO) \
		$(addprefix $(PROTO_ROOT)/,$(PROTO_FILES))

generate-mocks:
	go generate ./internal/...

generate-api:
	mkdir -p $(dir $(OPENAPI_OUTPUT))
	go tool oapi-codegen \
		-generate types,gin-server \
		-include-operation-ids createTrip,getTrip,finishTrip,createTripPosition,listTripPositions,health,ready \
		-package api \
		-o $(OPENAPI_OUTPUT) \
		$(OPENAPI_SPEC)

deps:
	go mod tidy

define run-mutation
go tool gremlins unleash ./$(1) --workers=2 --timeout-coefficient=50 \
	--output=reports/mutation/after/$(notdir $(1)).json
endef

mutation:
	mkdir -p reports/mutation/after
	$(call run-mutation,internal/domain/models)
	$(call run-mutation,internal/service/trip/create)
	$(call run-mutation,internal/service/trip/get)
	$(call run-mutation,internal/service/trip/finish)

check: lint test test-integration

clean:
	rm -rf $(OUT_DIR)
