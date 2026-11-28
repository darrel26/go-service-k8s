BINARY := go-service-k8s

.PHONY: run build debug test tidy fmt help

help:
	@echo "Targets:"
	@echo "  run    - build and run the binary (Ctrl+C shuts down gracefully)"
	@echo "  build  - build the binary to ./$(BINARY)"
	@echo "  test   - run all tests"
	@echo "  fmt    - format Go sources"
	@echo "  tidy   - tidy go modules"

run: build
	./$(BINARY)

build:
	go build -o $(BINARY) ./cmd/server

test:
	go test ./...

fmt:
	gofmt -w .

tidy:
	go mod tidy
