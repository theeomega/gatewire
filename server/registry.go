// Package server implements the tunnel server
package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"gatewire/protocol"
)

// Tunnel represents an active tunnel
type Tunnel struct {
	ID          string
	Type        string // tcp, http, https
	LocalHost   string
	LocalPort   int
	PublicURL   string // for http/https
	PublicPort  int    // for tcp
	ClientID    string
	CreatedAt   time.Time
	Listener    net.Listener // TCP listener for this tunnel (tcp type only)
	Stats       *TunnelStats // Stats tracking for this tunnel
	ActiveConns int64        // current number of active connections (atomic)
}

// ClientSession represents a connected client
type ClientSession struct {
	ID            string
	Token         string
	Transport     *protocol.Transport
	LastHeartbeat time.Time
	Tunnels       map[string]*Tunnel // tunnel_id -> Tunnel
	CreatedAt     time.Time
	mu            sync.RWMutex
}

// NewClientSession creates a new client session
func NewClientSession(id, token string, transport *protocol.Transport) *ClientSession {
	return &ClientSession{
		ID:            id,
		Token:         token,
		Transport:     transport,
		LastHeartbeat: time.Now(),
		Tunnels:       make(map[string]*Tunnel),
		CreatedAt:     time.Now(),
	}
}

// AddTunnel adds a tunnel to the session
func (cs *ClientSession) AddTunnel(tunnel *Tunnel) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.Tunnels[tunnel.ID] = tunnel
}

// RemoveTunnel removes a tunnel from the session
func (cs *ClientSession) RemoveTunnel(tunnelID string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.Tunnels, tunnelID)
}

// GetTunnel gets a tunnel by ID
func (cs *ClientSession) GetTunnel(tunnelID string) *Tunnel {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.Tunnels[tunnelID]
}

// UpdateHeartbeat updates the last heartbeat time
func (cs *ClientSession) UpdateHeartbeat() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.LastHeartbeat = time.Now()
}

// Registry manages all client sessions and tunnels.
// Uses sharded maps to reduce lock contention at 1M+ concurrent clients.
type Registry struct {
	clientShards    [32]clientShard    // session_id -> ClientSession
	hostShards      [32]hostShard      // hostname -> tunnel_id
	tcpPortToTunnel map[int]string     // port -> tunnel_id (smaller map, single lock OK)
	tunnelToClient  map[string]string  // tunnel_id -> client_id
	portMu          sync.RWMutex
	tcMu            sync.RWMutex
}

type clientShard struct {
	mu      sync.RWMutex
	clients map[string]*ClientSession
}

type hostShard struct {
	mu    sync.RWMutex
	hosts map[string]string
}

// hashStr returns a shard index [0, 31].
func hashStr(s string) int {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return int(h & 31)
}

// NewRegistry creates a new registry
func NewRegistry() *Registry {
	r := &Registry{
		tcpPortToTunnel: make(map[int]string),
		tunnelToClient:  make(map[string]string),
	}
	for i := range r.clientShards {
		r.clientShards[i].clients = make(map[string]*ClientSession)
	}
	for i := range r.hostShards {
		r.hostShards[i].hosts = make(map[string]string)
	}
	return r
}

// AddClient adds a client session
func (r *Registry) AddClient(session *ClientSession) {
	sh := &r.clientShards[hashStr(session.ID)]
	sh.mu.Lock()
	sh.clients[session.ID] = session
	sh.mu.Unlock()
	log.Printf("[Registry] Added client: %s", session.ID)
}

// RemoveClient removes a client and all its tunnels
func (r *Registry) RemoveClient(clientID string) {
	sh := &r.clientShards[hashStr(clientID)]
	sh.mu.Lock()
	session, ok := sh.clients[clientID]
	if !ok {
		sh.mu.Unlock()
		return
	}
	delete(sh.clients, clientID)
	sh.mu.Unlock()

	// Clean up all tunnels for this client
	session.mu.RLock()
	for tunnelID, tunnel := range session.Tunnels {
		// Remove HTTP host mapping (derive host from PublicURL)
		if tunnel.PublicURL != "" {
			idx := len("http://")
			if len(tunnel.PublicURL) > 8 && tunnel.PublicURL[4] == 's' {
				idx = len("https://")
			}
			if idx < len(tunnel.PublicURL) {
				host := tunnel.PublicURL[idx:]
				hsh := &r.hostShards[hashStr(host)]
				hsh.mu.Lock()
				delete(hsh.hosts, host)
				hsh.mu.Unlock()
			}
		}
		// Remove TCP port mapping
		if tunnel.PublicPort > 0 {
			r.portMu.Lock()
			delete(r.tcpPortToTunnel, tunnel.PublicPort)
			r.portMu.Unlock()
		}
		// Close TCP listener if exists
		if tunnel.Listener != nil {
			tunnel.Listener.Close()
		}
		r.tcMu.Lock()
		delete(r.tunnelToClient, tunnelID)
		r.tcMu.Unlock()
		log.Printf("[Registry] Removed tunnel: %s (type: %s)", tunnelID, tunnel.Type)
	}
	session.mu.RUnlock()

	log.Printf("[Registry] Removed client: %s", clientID)
}

// GetClient gets a client by ID
func (r *Registry) GetClient(clientID string) *ClientSession {
	sh := &r.clientShards[hashStr(clientID)]
	sh.mu.RLock()
	c := sh.clients[clientID]
	sh.mu.RUnlock()
	return c
}

// GetClientByTunnel gets a client by tunnel ID
func (r *Registry) GetClientByTunnel(tunnelID string) *ClientSession {
	r.tcMu.RLock()
	clientID, ok := r.tunnelToClient[tunnelID]
	r.tcMu.RUnlock()
	if !ok {
		return nil
	}
	return r.GetClient(clientID)
}

// RegisterHTTPTunnel registers an HTTP/HTTPS tunnel
func (r *Registry) RegisterHTTPTunnel(hostname, tunnelID, clientID string) {
	hsh := &r.hostShards[hashStr(hostname)]
	hsh.mu.Lock()
	hsh.hosts[hostname] = tunnelID
	hsh.mu.Unlock()
	r.tcMu.Lock()
	r.tunnelToClient[tunnelID] = clientID
	r.tcMu.Unlock()
	log.Printf("[Registry] Registered HTTP tunnel: %s -> %s", hostname, tunnelID)
}

// RegisterHTTPTunnelIfAvailable atomically checks if a hostname is available and registers it.
// Returns true if the registration succeeded, false if the hostname is already taken.
func (r *Registry) RegisterHTTPTunnelIfAvailable(hostname, tunnelID, clientID string) bool {
	hsh := &r.hostShards[hashStr(hostname)]
	hsh.mu.Lock()
	if _, taken := hsh.hosts[hostname]; taken {
		hsh.mu.Unlock()
		return false
	}
	hsh.hosts[hostname] = tunnelID
	hsh.mu.Unlock()
	r.tcMu.Lock()
	r.tunnelToClient[tunnelID] = clientID
	r.tcMu.Unlock()
	log.Printf("[Registry] Registered HTTP tunnel: %s -> %s", hostname, tunnelID)
	return true
}

// RegisterTCPTunnel registers a TCP tunnel
func (r *Registry) RegisterTCPTunnel(port int, tunnelID, clientID string) {
	r.portMu.Lock()
	r.tcpPortToTunnel[port] = tunnelID
	r.portMu.Unlock()
	r.tcMu.Lock()
	r.tunnelToClient[tunnelID] = clientID
	r.tcMu.Unlock()
	log.Printf("[Registry] Registered TCP tunnel: port %d -> %s", port, tunnelID)
}

// GetTunnelByHost gets tunnel ID by hostname
func (r *Registry) GetTunnelByHost(hostname string) (string, bool) {
	hsh := &r.hostShards[hashStr(hostname)]
	hsh.mu.RLock()
	tunnelID, ok := hsh.hosts[hostname]
	hsh.mu.RUnlock()
	return tunnelID, ok
}

// GetTunnelByPort gets tunnel ID by TCP port
func (r *Registry) GetTunnelByPort(port int) (string, bool) {
	r.portMu.RLock()
	tunnelID, ok := r.tcpPortToTunnel[port]
	r.portMu.RUnlock()
	return tunnelID, ok
}

// IsHostTaken checks if a hostname is already in use
func (r *Registry) IsHostTaken(hostname string) bool {
	_, ok := r.GetTunnelByHost(hostname)
	return ok
}

// IsPortTaken checks if a port is already in use
func (r *Registry) IsPortTaken(port int) bool {
	_, ok := r.GetTunnelByPort(port)
	return ok
}

// GetClientCount returns the number of connected clients
func (r *Registry) GetClientCount() int {
	total := 0
	for i := range r.clientShards {
		sh := &r.clientShards[i]
		sh.mu.RLock()
		total += len(sh.clients)
		sh.mu.RUnlock()
	}
	return total
}

// GetTunnelCount returns the total number of tunnels
func (r *Registry) GetTunnelCount() int {
	r.tcMu.RLock()
	n := len(r.tunnelToClient)
	r.tcMu.RUnlock()
	return n
}

// ForEachClient iterates over all clients in all shards.
// The callback must not call other Registry methods (to avoid deadlocks).
func (r *Registry) ForEachClient(fn func(session *ClientSession)) {
	for i := range r.clientShards {
		sh := &r.clientShards[i]
		sh.mu.RLock()
		for _, session := range sh.clients {
			fn(session)
		}
		sh.mu.RUnlock()
	}
}

// GenerateID generates a random ID
func GenerateID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback: use timestamp-based ID if crypto/rand fails
		log.Printf("[Registry] WARNING: crypto/rand.Read failed: %v, using fallback", err)
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}

// GenerateSubdomain generates a random subdomain
func GenerateSubdomain() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		log.Printf("[Registry] WARNING: crypto/rand.Read failed: %v, using fallback", err)
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xFFFFFFFF)
	}
	return hex.EncodeToString(b)
}
