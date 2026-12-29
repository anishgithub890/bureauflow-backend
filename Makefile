.DEFAULT_GOAL := help
GOLANGCI := golangci/golangci-lint:v2.16.0-alpine
SQLC := sqlc/sqlc:1.32.0
PROMETHEUS := prom/prometheus:v3.17.0
TRIVY := aquasec/trivy:0.77.0
TOOL := go tool -modfile=tools/go.mod
CORE := $(shell go list ./internal/... ./migrations/... | grep -v -e /store$$ -e /openapi$$ | paste -sd, -)

.PHONY: help setup dev monitoring alerts-check migrate generate generate-check test test-short coverage lint vuln build scan scan-production production-env production-images trial load token logs down

help: ## List commands
	@awk -F':.*## ' '/^[a-z-]+:.*## /{printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

setup: ## Create .env with random passwords (keeps an existing one)
	@sh infrastructure/docker/setup-env.sh

dev: setup ## Build and start everything, wait until healthy
	docker compose up --build --detach --wait postgres redis mailpit keycloak storage scanner api worker
	docker compose run --rm storage-setup

monitoring: dev ## Also start dashboards, alerts and traces
	OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318 docker compose --profile monitoring up --detach --wait api worker prometheus alertmanager grafana jaeger

alerts-check: ## Test the alert rules
	docker run --rm -v "$(CURDIR)/infrastructure/monitoring":/rules:ro -w /rules --entrypoint promtool $(PROMETHEUS) test rules alerts_test.yml

migrate: setup ## Apply pending migrations
	docker compose run --build --rm migrate

generate: ## Regenerate Go code from the API contract and SQL queries
	$(TOOL) oapi-codegen -config oapi-codegen.yaml api/openapi.yaml
	docker run --rm -v "$(CURDIR)":/src -w /src $(SQLC) generate

generate-check: generate ## Fail if generated code is out of date
	git diff --exit-code -- internal

test: ## Run all tests with race detection (needs Docker)
	go test -race -coverpkg=$(CORE) -coverprofile=coverage.out ./...

test-short: ## Run only the tests that need no Docker
	go test -short ./...

coverage: test ## Fail if coverage is below 80%
	go tool cover -func=coverage.out | awk '/^total:/{sub("%","",$$3); print "coverage " $$3 "%"; exit ($$3 < 80)}'

lint: ## Check style and common mistakes
	docker run --rm -v "$(CURDIR)":/src -v bureauflow-lint-cache:/root/.cache -v bureauflow-lint-mod:/go/pkg/mod -w /src $(GOLANGCI) golangci-lint run

vuln: ## Check dependencies for known vulnerabilities
	$(TOOL) govulncheck ./...

build: setup ## Build the backend image
	docker compose build api

scan: build ## Scan the image for serious vulnerabilities
	docker save bureauflow-backend:dev | docker run --rm -i -v bureauflow-trivy-cache:/root/.cache --entrypoint sh $(TRIVY) -c \
	  'cat > /tmp/image.tar && trivy image --quiet --input /tmp/image.tar --severity HIGH,CRITICAL --ignore-unfixed --exit-code 1'

scan-production: production-images ## Scan the images that only production needs
	for image in bureauflow-caddy:dev bureauflow-backup:dev; do \
	  docker save $$image | docker run --rm -i -v "$(CURDIR)/infrastructure/backup/trivyignore.yaml":/ignore.yaml:ro --entrypoint sh $(TRIVY) -c \
	    'cat > /tmp/image.tar && trivy image --quiet --input /tmp/image.tar --ignorefile /ignore.yaml --severity HIGH,CRITICAL --ignore-unfixed --exit-code 1' \
	  || exit 1; done

production-env: ## On the server: create .env.production with random passwords
	@sh infrastructure/docker/setup-env.sh infrastructure/production/.env.example .env.production

production-images: ## Build the images that only production needs
	docker build --tag bureauflow-caddy:dev infrastructure/production/caddy
	docker build --tag bureauflow-backup:dev infrastructure/backup

trial: build production-images ## Rehearse production here: deploy, back up, lose everything, restore
	bash infrastructure/production/trial.sh

load: build ## Measure speed with 100 companies and up to 500 people (4 minutes)
	bash tests/load/run.sh

token: ## Print an access token for a demo user, e.g. make token USER_NAME=amira
	@sh infrastructure/docker/dev-token.sh $(or $(USER_NAME),amira)

logs: ## Follow logs
	docker compose logs --follow

down: ## Stop everything (data is kept)
	docker compose --profile monitoring down
