.DEFAULT_GOAL := help
TARGET ?= 2000000
BATCH ?= 384
INFERENCE_BATCH ?= 64
CATEGORIES ?= Electronics,Home_and_Kitchen,Clothing_Shoes_and_Jewelry
export API_PORT ?= 8080

.PHONY: help up seed index lab stats smoke bench logs stop
help:
	@printf '%s\n' 'make lab [TARGET=2000000]  Start services, import catalog and build indexes' \
		'make up                   Start API, embedder and database' \
		'make seed [TARGET=3000]    Import/resume to an absolute target' \
		'make index                Build indexes, analyze and publish' \
		'make stats                Show counts, index size and settings' \
		'make smoke                Verify real API paths' \
		'make bench                Compare recall and load-test the API' \
		'make logs                 Follow runtime logs' \
		'make stop                 Stop services and preserve volumes'
up:
	docker compose up -d --build
seed:
	docker compose run --rm --build worker seed --target "$(TARGET)" --batch "$(BATCH)" --inference-batch "$(INFERENCE_BATCH)" --categories "$(CATEGORIES)"
index:
	docker compose run --rm worker index
lab:
	$(MAKE) up
	$(MAKE) seed
	$(MAKE) index
stats:
	docker compose exec -T db psql -X -U catalog_owner -d catalog -v ON_ERROR_STOP=1 < sql/stats.sql
smoke:
	python3 bench/smoke.py --url "http://127.0.0.1:$(API_PORT)"
bench:
	python3 bench/bench.py --url "http://127.0.0.1:$(API_PORT)"
logs:
	docker compose logs -f db embed api
stop:
	docker compose down

.PHONY: marine-fetch marine-import marine-lab
marine-fetch:
	python3 worker/marine.py --output data/marine
marine-import:
	docker compose run --rm --build -v "$(CURDIR)/data/marine:/dataset:ro" --entrypoint python worker marine_import.py /dataset
marine-lab:
	$(MAKE) marine-fetch
	$(MAKE) up
	$(MAKE) marine-import
