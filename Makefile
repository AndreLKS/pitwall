COMPOSE_FILE := deploy/docker-compose.yml
YEAR ?= 2023
GP ?= Sao Paulo
SESSION ?= Q
HZ ?= 60
DATA_FILE ?= data/interlagos_2023_q_60hz.csv

.PHONY: up down restart logs build test bench bench-load fetch-data replay replay-loop

up:
	docker compose -f $(COMPOSE_FILE) up -d --build

down:
	docker compose -f $(COMPOSE_FILE) down

logs:
	docker compose -f $(COMPOSE_FILE) logs -f udp-ingestor track-engine cold-writer nats

build:
	go build -o bin/udp-ingestor ./cmd/udp-ingestor
	go build -o bin/udp-replayer ./cmd/udp-replayer
	go build -o bin/track-engine ./cmd/track-engine
	go build -o bin/cold-writer ./cmd/cold-writer
	go build -o bin/pitwall-bench ./cmd/pitwall-bench

test:
	go test -race -v ./...

bench:
	go test -bench=. -benchmem ./internal/protocol/...

bench-load:
	docker compose -f $(COMPOSE_FILE) --profile tools run --rm --build pitwall-bench

fetch-data:
	docker compose -f $(COMPOSE_FILE) --profile tools run --rm fastf1-fetcher \
		--year $(YEAR) --gp "$(GP)" --session $(SESSION) --hz $(HZ) --output /data/interlagos_2023_q_60hz.csv

replay:
	go run ./cmd/udp-replayer --file $(DATA_FILE) --target 127.0.0.1:20777 --hz $(HZ) --cars 20

replay-loop:
	go run ./cmd/udp-replayer --file $(DATA_FILE) --target 127.0.0.1:20777 --hz $(HZ) --cars 20 --loop
