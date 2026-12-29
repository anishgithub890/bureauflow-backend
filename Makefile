.DEFAULT_GOAL := help
BACKEND := apps/backend
GOLANGCI := golangci/golangci-lint:v2.16.0-alpine
TRIVY := aquasec/trivy:0.77.0
TOOL := go tool -modfile=tools/go.mod
CORE := ./internal/platform/...,./migrations/...

.PHONY: help setup dev migrate generate generate-check test test-short coverage lint vuln build scan logs down

help: ## List commands
	@awk -F':.*## ' '/^[a-z-]+:.*## /{printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

setup: ## Create .env with random passwords (keeps an existing one)
	@sh infrastructure/docker/setup-env.sh

dev: setup ## Build and start everything, wait until healthy
	docker compose up --build --detach --wait postgres api worker

migrate: setup ## Apply pending migrations
	docker compose run --build --rm migrate

generate: ## Regenerate Go code from the API contract
	cd $(BACKEND) && $(TOOL) oapi-codegen -config oapi-codegen.yaml ../../api/openapi.yaml

generate-check: generate ## Fail if generated code is out of date
	git diff --exit-code -- $(BACKEND)/internal/openapi

test: ## Run all tests with race detection (needs Docker)
	cd $(BACKEND) && go test -race -coverpkg=$(CORE) -coverprofile=coverage.out ./...

test-short: ## Run only the tests that need no Docker
	cd $(BACKEND) && go test -short ./...

coverage: test ## Fail if coverage is below 80%
	cd $(BACKEND) && go tool cover -func=coverage.out | awk '/^total:/{sub("%","",$$3); print "coverage " $$3 "%"; exit ($$3 < 80)}'

lint: ## Check style and common mistakes
	docker run --rm -v "$(CURDIR)/$(BACKEND)":/src -v bureauflow-lint-cache:/root/.cache -v bureauflow-lint-mod:/go/pkg/mod -w /src $(GOLANGCI) golangci-lint run

vuln: ## Check dependencies for known vulnerabilities
	cd $(BACKEND) && $(TOOL) govulncheck ./...

build: setup ## Build the backend image
	docker compose build api

scan: build ## Scan the image for serious vulnerabilities
	docker save bureauflow-backend:dev | docker run --rm -i -v bureauflow-trivy-cache:/root/.cache --entrypoint sh $(TRIVY) -c \
	  'cat > /tmp/image.tar && trivy image --quiet --input /tmp/image.tar --severity HIGH,CRITICAL --ignore-unfixed --exit-code 1'

logs: ## Follow logs
	docker compose logs --follow

down: ## Stop everything (data is kept)
	docker compose down
