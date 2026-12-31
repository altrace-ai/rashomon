.PHONY: test test-go test-python

test: test-go test-python

test-go:
	go test ./cmd/calc

test-python:
	python3 -m unittest discover -s pycalc/tests
