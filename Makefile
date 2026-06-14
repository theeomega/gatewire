.PHONY: build build-client build-server clean test run-server run-client

DEV_TOKEN ?= dev-$(shell openssl rand -hex 24 2>/dev/null || date +%s)

# Build all
build: build-client build-server

# Build client (both gatewire and gwire aliases)
build-client:
	go build -o bin/gatewire ./cmd/gatewire
	cp bin/gatewire bin/gwire

# Build server
build-server:
	go build -o bin/gatewire-server ./cmd/server

# Clean build artifacts
clean:
	rm -rf bin/

# Run tests
test:
	go test -v ./...

# Run server (development)
run-server:
	go run ./cmd/server --tokens "$(DEV_TOKEN)"

# Run client TCP tunnel example
run-client-tcp:
	go run ./cmd/gatewire tcp 8000 --server localhost:4443 --token "$(DEV_TOKEN)"

# Run client HTTP tunnel example
run-client-http:
	go run ./cmd/gatewire http 3000 --server localhost:4443 --token "$(DEV_TOKEN)"

# Generate self-signed certificates for testing
gen-certs:
	openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
		-keyout server.key -out server.crt \
		-subj "/CN=localhost"

# Install dependencies
deps:
	go mod tidy
	go mod download

# Build for multiple platforms
build-all:
	GOOS=linux GOARCH=amd64 go build -o bin/gatewire-linux-amd64 ./cmd/gatewire
	GOOS=linux GOARCH=amd64 go build -o bin/gwire-linux-amd64 ./cmd/gatewire
	GOOS=linux GOARCH=amd64 go build -o bin/gatewire-server-linux-amd64 ./cmd/server
	GOOS=darwin GOARCH=amd64 go build -o bin/gatewire-darwin-amd64 ./cmd/gatewire
	GOOS=darwin GOARCH=amd64 go build -o bin/gwire-darwin-amd64 ./cmd/gatewire
	GOOS=darwin GOARCH=amd64 go build -o bin/gatewire-server-darwin-amd64 ./cmd/server
	GOOS=windows GOARCH=amd64 go build -o bin/gatewire-windows-amd64.exe ./cmd/gatewire
	GOOS=windows GOARCH=amd64 go build -o bin/gwire-windows-amd64.exe ./cmd/gatewire
	GOOS=windows GOARCH=amd64 go build -o bin/gatewire-server-windows-amd64.exe ./cmd/server
