FROM golang:1.21-alpine AS builder

WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# NOTE: CGO_ENABLED=0 is fine for the tunnel server (pure Go).
# If building the dashboard (which uses go-sqlite3/CGO), use a separate Dockerfile
# with CGO_ENABLED=1 and appropriate C build tools.
RUN CGO_ENABLED=0 GOOS=linux go build -a -installsuffix cgo -o gatewire-server ./cmd/server

# Runtime image
FROM alpine:latest

RUN apk --no-cache add ca-certificates

WORKDIR /root/

# Copy binary from builder
COPY --from=builder /app/gatewire-server .

# Expose ports
EXPOSE 4443 4444 80 443 20000-40000

ENTRYPOINT ["./gatewire-server"]
