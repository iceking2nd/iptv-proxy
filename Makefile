VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)

.PHONY: fmt test vet build build-amd64 build-arm64 web-install web-build web-dev clean

fmt:
	gofmt -w .

test:
	go test ./...

vet:
	go vet ./...

web-install:
	cd webui && npm ci

web-build:
	cd webui && npm ci && npm run build

web-dev:
	cd webui && npm run dev

build: build-arm64

build-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION)" \
		-o dist/iptv-proxy-linux-arm64 ./cmd/iptv-proxy

build-amd64:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION)" \
		-o dist/iptv-proxy-linux-amd64 ./cmd/iptv-proxy

clean:
	rm -rf dist
