# Gatewire

Gatewire is a self-hosted tunneling service for exposing local TCP and HTTP services through a public server. It includes a tunnel server, a CLI client, and an optional dashboard for account and token management.

## Features

- TCP tunnels for SSH, databases, and other TCP services
- HTTP tunnels with subdomain routing
- HTTPS tunnels with edge TLS termination
- Token-based client authentication
- Optional dashboard-backed token validation
- Per-client tunnel creation rate limits
- Client reconnect with exponential backoff

## Components

| Component | Path | Purpose |
| --- | --- | --- |
| CLI client | `cmd/gatewire` | Runs `gwire http`, `gwire https`, `gwire tcp`, and config commands |
| Tunnel server | `cmd/server` | Accepts client control/data connections and public tunnel traffic |
| Dashboard | `cmd/dashboard` | Provides user login, token management, and tunnel activity views |

## Requirements

- Go 1.21 or newer
- CGO-enabled build environment for the dashboard, because it uses SQLite through `go-sqlite3`
- A public server and wildcard DNS for production HTTP/HTTPS tunneling

## Build

```bash
make build
```

Or build individual binaries:

```bash
go build -o bin/gatewire ./cmd/gatewire
go build -o bin/gatewire-server ./cmd/server
go build -o bin/dashboard ./cmd/dashboard
```

## Local Quick Start

Generate a local token:

```bash
export GATEWIRE_TOKEN="$(openssl rand -hex 32)"
```

Start the tunnel server:

```bash
./bin/gatewire-server \
  --control :4443 \
  --data :4444 \
  --http :8080 \
  --https :8443 \
  --domain localhost \
  --tokens "$GATEWIRE_TOKEN"
```

Configure the client:

```bash
./bin/gatewire config "$GATEWIRE_TOKEN" --server localhost:4443
```

Create tunnels:

```bash
./bin/gwire http 3000
./bin/gwire https 3000
./bin/gwire tcp 22
```

For local HTTPS testing, Gatewire starts an HTTPS listener with an in-memory self-signed certificate if no certificate files are provided. Browsers and clients will show the expected self-signed certificate warning.

## Dashboard Mode

Start the dashboard:

```bash
export API_KEY="$(openssl rand -hex 32)"

./bin/dashboard \
  --addr :3000 \
  --db data/gatewire.db \
  --api-key "$API_KEY" \
  --tunnel-mgmt-url http://127.0.0.1:4445
```

Start the tunnel server using dashboard token validation:

```bash
./bin/gatewire-server \
  --control :4443 \
  --data :4444 \
  --http :8080 \
  --https :8443 \
  --domain localhost \
  --dashboard-url http://localhost:3000 \
  --api-key "$API_KEY" \
  --management 127.0.0.1:4445
```

Then open `http://localhost:3000`, create an account, copy your auth token, and run:

```bash
./bin/gwire config <YOUR_TOKEN> --server localhost:4443
```

## Production Deployment

Production deployments need:

- A domain such as `tunnel.example.com`
- Wildcard DNS pointing `*.tunnel.example.com` to your server
- Open firewall ports for control, data, HTTP, HTTPS, and TCP tunnels
- A real TLS certificate for HTTPS tunnels
- Strong auth tokens or dashboard-issued tokens
- A shared `API_KEY` if using dashboard integration

Example server command:

```bash
export GATEWIRE_TOKEN="$(openssl rand -hex 32)"

./bin/gatewire-server \
  --control :4443 \
  --data :4444 \
  --http :80 \
  --https :443 \
  --domain tunnel.example.com \
  --tls-cert /etc/letsencrypt/live/tunnel.example.com/fullchain.pem \
  --tls-key /etc/letsencrypt/live/tunnel.example.com/privkey.pem \
  --tokens "$GATEWIRE_TOKEN"
```

For HTTPS subdomains, the certificate should cover both:

- `tunnel.example.com`
- `*.tunnel.example.com`

With Let's Encrypt, use a DNS-01 challenge to issue a wildcard certificate.

## Docker Compose

Set a token before running Docker Compose:

```bash
export GATEWIRE_TOKEN="$(openssl rand -hex 32)"
docker compose up --build
```

The compose file exposes a reduced TCP tunnel range by default. Adjust `docker-compose.yml` for your production port range.

## Server Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--control` | `:4443` | Control listener for authenticated client sessions |
| `--data` | `:4444` | Data listener for proxied tunnel traffic |
| `--http` | `:8080` | Public HTTP tunnel listener |
| `--https` | `:8443` | Public HTTPS tunnel listener; set empty to disable |
| `--domain` | `localhost` | Base domain for generated public URLs |
| `--tls-cert` | empty | TLS certificate file for production HTTPS |
| `--tls-key` | empty | TLS private key file for production HTTPS |
| `--tokens` | empty | Comma-separated static client tokens |
| `--dashboard-url` | empty | Dashboard URL for on-demand token validation |
| `--api-key` | empty | Shared key for dashboard and tunnel-server internal APIs |
| `--management` | `127.0.0.1:4445` | Internal management API listener |
| `--tcp-min` | `20000` | First TCP tunnel port |
| `--tcp-max` | `40000` | Last TCP tunnel port |

## Client Commands

```bash
gwire config <TOKEN> --server tunnel.example.com:4443
gwire http 3000
gwire https 3000
gwire tcp 22
gwire status
gwire whoami
```

You can also pass settings per command:

```bash
gwire http 3000 --server tunnel.example.com:4443 --token "$GATEWIRE_TOKEN"
```

## Environment Configuration

Copy `.env.example` and fill in local values:

```bash
cp .env.example .env
```

Do not commit `.env`, tokens, API keys, databases, logs, or generated certificates.

## Security Notes

- Use real TLS certificates for production.
- Keep `--management` bound to loopback or a private network.
- Set `--api-key` when dashboard APIs are reachable outside the local machine.
- Avoid passing long-lived tokens directly on shared shell history.
- Do not expose unauthenticated local services unless you understand the risk.

## Development Checks

```bash
go test ./...
bash -n run.sh scripts/*.sh
```

## License

MIT. See `LICENSE`.
