BINARY := mgbd
COMPOSE ?= docker compose
TEST_COMPOSE ?= docker compose -f compose.test.yaml
TEST_DATABASE_URL ?= postgres://mgb:mgb@127.0.0.1:55432/mgb_test?sslmode=disable

.PHONY: build test race vet check migrate serve doctor dry-run fixture-sync clean \
	docker-config docker-build docker-up docker-down docker-ps docker-logs \
	test-db-up test-db-down test-db-reset db-shell backup

build:
	go build -o $(BINARY) ./cmd/mgbd

test-db-up:
	$(TEST_COMPOSE) up -d --wait

test-db-down:
	$(TEST_COMPOSE) down

test-db-reset:
	$(TEST_COMPOSE) down -v
	$(TEST_COMPOSE) up -d --wait

test: test-db-up
	MGB_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -count=1 ./...

race: test-db-up
	MGB_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 ./...

vet:
	go vet ./...

check: test race vet build

migrate: build test-db-up
	MGB_DATABASE_URL='$(TEST_DATABASE_URL)' \
	MGB_DATA_DIR=$${MGB_DATA_DIR:-/tmp/mgb-pg-dev} \
	./$(BINARY) migrate

serve: build
	./$(BINARY) serve

doctor: build test-db-up
	MGB_DATABASE_URL='$(TEST_DATABASE_URL)' \
	MGB_DATA_DIR=$${MGB_DATA_DIR:-/tmp/mgb-pg-dev} \
	./$(BINARY) doctor

dry-run: build
	./$(BINARY) search --code EBWH-361 --dry-run

fixture-sync: build test-db-up
	MGB_DATABASE_URL='$(TEST_DATABASE_URL)' \
	MGB_DATA_DIR=$${MGB_DATA_DIR:-/tmp/mgb-pg-dev} \
	./$(BINARY) sync avfan --kind hot_24h --fixture testdata/avfan/ranking-last24h.html

db-shell: test-db-up
	$(TEST_COMPOSE) exec postgres psql -U mgb -d mgb_test

backup:
	./deploy/backup.sh

docker-config:
	$(COMPOSE) config -q

docker-build:
	$(COMPOSE) build

docker-up:
	$(COMPOSE) up -d --build

docker-down:
	$(COMPOSE) down

docker-ps:
	$(COMPOSE) ps

docker-logs:
	$(COMPOSE) logs -f --tail=100

clean:
	rm -f $(BINARY)
