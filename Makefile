.PHONY: spec-check test-go test-python test-node test conformance conformance-integration examples clean

ROOT := $(CURDIR)

IT_ENDPOINT ?= http://127.0.0.1:9000
IT_PROVIDER ?= minio
IT_BUCKET ?= storage-kit-it
IT_ACCESS_KEY ?= minioadmin
IT_SECRET_KEY ?= minioadmin
IT_REGION ?= us-east-1
IT_ENV = SK_IT_ENDPOINT=$(IT_ENDPOINT) SK_IT_PROVIDER=$(IT_PROVIDER) SK_IT_BUCKET=$(IT_BUCKET) SK_IT_ACCESS_KEY=$(IT_ACCESS_KEY) SK_IT_SECRET_KEY=$(IT_SECRET_KEY) SK_IT_REGION=$(IT_REGION)

spec-check:
	python3 scripts/check_spec.py

test-go:
	cd $(ROOT)/go && go test ./...
	cd $(ROOT)/go/adapter/opendal && go test ./...
	cd $(ROOT)/go/conformance && go test ./...

test-python:
	cd $(ROOT)/python && python3 -m pytest -q --basetemp=$(ROOT)/python/.pytest_tmp

test-node:
	cd $(ROOT)/node && npm test

test: spec-check test-go test-python test-node

conformance:
	cd $(ROOT)/go/conformance && go test -run TestConformanceFS -v ./...
	cd $(ROOT)/python && python3 -m pytest -q --basetemp=$(ROOT)/python/.pytest_tmp tests/conformance
	cd $(ROOT)/node && npm run build && node --test --test-name-pattern=conformance dist/test/conformance/*.test.js

conformance-integration:
	docker compose -f docker-compose.integration.yml up -d --wait
	cd $(ROOT)/go/conformance && $(IT_ENV) go test -run TestConformanceFS -v ./...
	cd $(ROOT)/python && $(IT_ENV) python3 -m pytest -q --basetemp=$(ROOT)/python/.pytest_tmp tests/conformance
	cd $(ROOT)/node && $(IT_ENV) npm test
	docker compose -f docker-compose.integration.yml down -v

examples:
	cd $(ROOT)/node && npm run build
	cd $(ROOT)/examples/go && go run .
	cd $(ROOT)/examples/python && python3 basic.py
	cd $(ROOT)/examples/node && node basic.js

clean:
	rm -rf $(ROOT)/node/dist $(ROOT)/python/.pytest_cache $(ROOT)/python/.pytest_tmp
	find $(ROOT)/python -type d -name __pycache__ -prune -exec rm -rf {} +
