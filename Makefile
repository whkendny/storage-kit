.PHONY: spec-check test-go test-python test-node test conformance examples clean

ROOT := $(CURDIR)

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
	cd $(ROOT)/go/conformance && go test -run TestConformance -v ./...
	cd $(ROOT)/python && python3 -m pytest -q --basetemp=$(ROOT)/python/.pytest_tmp tests/conformance
	cd $(ROOT)/node && npm run build && node --test --test-name-pattern=conformance-fs dist/test/conformance/*.test.js

examples:
	cd $(ROOT)/node && npm run build
	cd $(ROOT)/examples/go && go run .
	cd $(ROOT)/examples/python && python3 basic.py
	cd $(ROOT)/examples/node && node basic.js

clean:
	rm -rf $(ROOT)/node/dist $(ROOT)/python/.pytest_cache $(ROOT)/python/.pytest_tmp
	find $(ROOT)/python -type d -name __pycache__ -prune -exec rm -rf {} +
