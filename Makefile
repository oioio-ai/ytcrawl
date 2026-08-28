.PHONY: build test check fmt vet install clean

build:
	go build -o bin/ytcrawl ./cmd/ytcrawl

test:
	go test ./...

fmt:
	gofmt -l -w .

vet:
	go vet ./...

check: fmt vet test

install:
	go install ./cmd/ytcrawl

clean:
	rm -rf bin