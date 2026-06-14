# How to Run Gatewire

## Quick Start (Local Development)

### Step 1: Build Everything

```bash
# Linux/Mac
go build -o bin/dashboard ./cmd/dashboard
go build -o bin/gatewire-server ./cmd/server
go build -o bin/gatewire ./cmd/gatewire

# Windows
go build -o bin/dashboard.exe ./cmd/dashboard
go build -o bin/gatewire-server.exe ./cmd/server
go build -o bin/gatewire.exe ./cmd/gatewire
```

### Step 2: Start the Dashboard (Terminal 1)

```bash
./bin/dashboard --addr :3000 --db ./data/gatewire.db
```

Dashboard will be available at: http://localhost:3000

### Step 3: Start the Tunnel Server (Terminal 2)

```bash
# Linux (needs sudo for port 80)
sudo ./bin/gatewire-server \
  --control :4443 \
  --data :4444 \
  --http :80 \
  --https :443 \
  --domain localhost \
  --dashboard-url http://localhost:3000

# Without port 80 (use high port)
./bin/gatewire-server \
  --control :4443 \
  --data :4444 \
  --http :8080 \
  --https :8443 \
  --domain localhost \
  --dashboard-url http://localhost:3000
```

HTTPS tunnels are available through `gwire https <local_port>`. If the server
is started without `--tls-cert` and `--tls-key`, it creates a temporary
self-signed certificate for local testing. Use real certificate files for
public deployments.

### Step 4: Register & Get Token

1. Open http://localhost:3000
2. Click "Get Started" to create an account
3. After login, go to "Auth Token" page
4. Copy your token

### Step 5: Configure Client

```bash
./bin/gatewire config <YOUR_TOKEN>
```

For local testing, also set the server address:

```bash
# Create config for local testing
cat > ~/.gatewire/config.json << 'EOF'
{
  "token": "YOUR_TOKEN_HERE",
  "server": "localhost:4443",
  "data_server": "localhost:4444"
}
EOF
```

### Step 6: Create a Tunnel

```bash
# Start a local web server first (example)
python -m http.server 8000

# In another terminal, create tunnel
./bin/gatewire http 8000

# Or create an HTTPS tunnel
./bin/gatewire https 8000
```

You'll see output like:
```
[OK] Tunnel established
  HTTP:  http://abc123.localhost
```

---

## Production Deployment (VPS)

### Step 1: Prerequisites

- Domain with wildcard DNS: `*.tunnel.yourdomain.com` -> Your VPS IP
- VPS with ports open: 80, 443, 3000, 4443, 4444, 20000-40000

### Step 2: Upload Binaries

```bash
# Build for Linux
GOOS=linux GOARCH=amd64 go build -o bin/dashboard-linux ./cmd/dashboard
GOOS=linux GOARCH=amd64 go build -o bin/gatewire-server-linux ./cmd/server

# Upload to VPS
scp bin/dashboard-linux bin/gatewire-server-linux user@your-vps:/opt/gatewire/
```

### Step 3: Create Systemd Services

**Dashboard Service** (`/etc/systemd/system/gatewire-dashboard.service`):

```ini
[Unit]
Description=Gatewire Dashboard
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=/opt/gatewire
ExecStart=/opt/gatewire/dashboard-linux --addr :3000 --db /opt/gatewire/data/gatewire.db
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

**Server Service** (`/etc/systemd/system/gatewire-server.service`):

```ini
[Unit]
Description=GateWire Server
After=network.target gatewire-dashboard.service

[Service]
Type=simple
User=root
WorkingDirectory=/opt/gatewire
ExecStart=/opt/gatewire/gatewire-server-linux \
  --control :4443 \
  --data :4444 \
  --http :80 \
  --domain tunnel.yourdomain.com \
  --dashboard-url http://localhost:3000
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

### Step 4: Start Services

```bash
sudo systemctl daemon-reload
sudo systemctl enable gatewire-dashboard gatewire-server
sudo systemctl start gatewire-dashboard
sudo systemctl start gatewire-server
```

### Step 5: Client Usage

```bash
# Download client binary (or build for your platform)
./gatewire config <YOUR_TOKEN>
./gatewire http 3000
```

---

## Architecture

```
┌─────────────────────────────────────────────────────────────┐
│                         VPS                                  │
│  ┌─────────────────┐    ┌─────────────────────────────────┐ │
│  │    Dashboard    │    │         Tunnel Server           │ │
│  │    :3000        │◄───│  Control: :4443                 │ │
│  │                 │    │  Data:    :4444                 │ │
│  │  /api/tokens    │    │  HTTP:    :80                   │ │
│  │  User Auth      │    │  TCP:     20000-40000           │ │
│  └─────────────────┘    └─────────────────────────────────┘ │
└─────────────────────────────────────────────────────────────┘
                               ▲
                               │
                    ┌──────────┴──────────┐
                    │    gatewire CLI      │
                    │    (your laptop)     │
                    └─────────────────────┘
```

---

## Ports Reference

| Port | Purpose |
|------|---------|
| 3000 | Dashboard web UI |
| 4443 | Control connection (client ↔ server) |
| 4444 | Data connection (proxy traffic) |
| 80   | HTTP tunnels |
| 443  | HTTPS tunnels (if TLS enabled) |
| 20000-40000 | TCP tunnel ports |

---

## Troubleshooting

### "invalid token" error

1. Check dashboard is running: `curl http://localhost:3000/api/tokens`
2. Check server has `--dashboard-url` flag
3. Check token matches: `cat ~/.gatewire/config.json`
4. For local testing, ensure `server` and `data_server` point to localhost

### "connection refused"

1. Check if server is running on the correct ports
2. Check firewall rules
3. For local testing, use `localhost:4443` not `tunnel.example.com:4443`

### Dashboard not loading tokens

- Server refreshes tokens every 60 seconds
- Restart server after creating new account
