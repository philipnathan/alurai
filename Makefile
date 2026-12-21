.PHONY: build test vet fmt

build:
	go build -o bin/alurai ./cmd/alurai

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l .
