.PHONY: test lint build up down demo chaos heal load run run-cloud

test:            ## unit + integration tests (no Docker needed)
	go test -race ./...

lint:
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

build:
	go build -o bin/gateway ./cmd/gateway
	go build -o bin/mockllm ./cmd/mockllm

run:             ## run WITHOUT Docker: mock models + gateway (only Go needed)
	./scripts/run-local.sh

run-cloud:       ## run WITHOUT Docker against real models (set GROQ_API_KEY etc.)
	PROVIDERS_FILE=config/providers.cloud.json ./scripts/run-local.sh

up:              ## start the whole stack
	docker compose up -d --build

down:
	docker compose down -v

demo:            ## walk through routing, cache, guardrails, failover
	./scripts/demo.sh

chaos:           ## kill the primary large provider (100% errors)
	curl -s -XPOST localhost:9003/admin/chaos -d '{"fail_rate":1}'

heal:
	curl -s -XPOST localhost:9003/admin/chaos -d '{"fail_rate":0}'

load:            ## k6 load test (needs k6 installed or uses docker)
	docker run --rm -i --network host grafana/k6:0.55.0 run - < loadtest/smoke.js
