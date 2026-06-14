// Package server implements the tunnel server configuration
package server

import (
	"sync"
	"time"
)

// Config holds server configuration
type Config struct {
	// Control plane
	ControlAddr string // Address for control connections (e.g., ":4443")
	DataAddr    string // Address for data connections (e.g., ":4444")

	// HTTP/HTTPS
	HTTPAddr  string // Address for HTTP connections (e.g., ":80")
	HTTPSAddr string // Address for HTTPS connections (e.g., ":443")

	// TLS
	TLSCertFile string // Path to TLS certificate
	TLSKeyFile  string // Path to TLS private key

	// Domain
	Domain string // Base domain for tunnels (e.g., "tunnel.example.com")

	// TCP Port Pool
	TCPPortMin int // Minimum port for TCP tunnels (e.g., 20000)
	TCPPortMax int // Maximum port for TCP tunnels (e.g., 40000)

	// Token validation — two-tier:
	//   1. staticTokens: pre-loaded tokens from --tokens flag (never evicted)
	//   2. tokenCache: sync.Map populated on-demand from dashboard (evictable)
	staticTokens map[string]string // token -> clientID (static, --tokens flag)
	staticMu     sync.RWMutex
	tokenCache   sync.Map // token -> string clientID; populated per-connection, evictable

	// Dashboard integration
	DashboardURL    string // URL of dashboard for stats reporting
	DashboardAPIKey string // Shared secret for dashboard <-> server communication
	ManagementAddr  string // Address for internal management HTTP server (e.g., ":4445")

	// Limits
	MaxTunnelsPerClient     int           // Maximum tunnels per client
	MaxConnectionsPerTunnel int           // Maximum concurrent connections per tunnel
	HeartbeatTimeout        time.Duration // Time before client is considered dead
	TunnelCreationRateLimit int           // Max tunnel creations per minute per client

	// Timeouts
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	ConnectTimeout time.Duration
}

// DefaultConfig returns a default configuration
func DefaultConfig() *Config {
	return &Config{
		ControlAddr:             ":4443",
		DataAddr:                ":4444",
		HTTPAddr:                ":8080",
		HTTPSAddr:               ":8443",
		Domain:                  "localhost",
		TCPPortMin:              20000,
		TCPPortMax:              40000,
		staticTokens:            make(map[string]string),
		ManagementAddr:          "127.0.0.1:4445",
		MaxTunnelsPerClient:     10,
		MaxConnectionsPerTunnel: 100,
		HeartbeatTimeout:        60 * time.Second,
		TunnelCreationRateLimit: 10,
		ReadTimeout:             30 * time.Second,
		WriteTimeout:            30 * time.Second,
		ConnectTimeout:          10 * time.Second,
	}
}

// ValidateToken checks the static map then the dynamic cache.
// Returns clientID and true on hit; empty string and false on miss.
// Thread-safe.
func (c *Config) ValidateToken(token string) (string, bool) {
	// 1. Static pre-loaded tokens (cheapest)
	c.staticMu.RLock()
	clientID, ok := c.staticTokens[token]
	c.staticMu.RUnlock()
	if ok {
		return clientID, true
	}
	// 2. Dynamic cache populated from dashboard
	if v, ok := c.tokenCache.Load(token); ok {
		return v.(string), true
	}
	return "", false
}

// AddStaticToken adds a static token (from --tokens flag). Thread-safe.
func (c *Config) AddStaticToken(token, clientID string) {
	c.staticMu.Lock()
	c.staticTokens[token] = clientID
	c.staticMu.Unlock()
}

// CacheToken stores a dashboard-validated token in the dynamic cache.
func (c *Config) CacheToken(token, clientID string) {
	c.tokenCache.Store(token, clientID)
}

// EvictToken removes a token from the dynamic cache (on revoke/regenerate).
func (c *Config) EvictToken(token string) {
	c.tokenCache.Delete(token)
}

// StaticTokenCount returns the number of static tokens. Thread-safe.
func (c *Config) StaticTokenCount() int {
	c.staticMu.RLock()
	n := len(c.staticTokens)
	c.staticMu.RUnlock()
	return n
}

// ---- kept for backward-compat (used by old callers that haven't been updated yet) ----

// AddToken is an alias for AddStaticToken.
func (c *Config) AddToken(token, clientID string) { c.AddStaticToken(token, clientID) }

// TokenCount returns the total number of known tokens (static + cached).
func (c *Config) TokenCount() int {
	n := c.StaticTokenCount()
	c.tokenCache.Range(func(_, _ interface{}) bool { n++; return true })
	return n
}

// SetTokens bulk-loads a token map into the static store (kept for migration path).
func (c *Config) SetTokens(tokens map[string]string) {
	c.staticMu.Lock()
	c.staticTokens = tokens
	c.staticMu.Unlock()
}

// ---- unused stubs kept so TokenAuth type compiles ----

// TokenAuth holds token-based auth configuration
type TokenAuth struct {
	mu     sync.RWMutex
	tokens map[string]*TokenInfo
}

// TokenInfo holds information about a token
type TokenInfo struct {
	ClientID     string
	MaxTunnels   int
	ReservedSubs []string
}

// NewTokenAuth creates a new token auth manager
func NewTokenAuth() *TokenAuth { return &TokenAuth{tokens: make(map[string]*TokenInfo)} }

func (ta *TokenAuth) AddToken(token string, info *TokenInfo) {
	ta.mu.Lock()
	ta.tokens[token] = info
	ta.mu.Unlock()
}

func (ta *TokenAuth) ValidateToken(token string) (*TokenInfo, bool) {
	ta.mu.RLock()
	info, ok := ta.tokens[token]
	ta.mu.RUnlock()
	return info, ok
}
