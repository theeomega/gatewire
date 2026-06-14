// Package server implements the tunnel server
package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gatewire/protocol"
)

// Server is the main tunnel server
type Server struct {
	config   *Config
	registry *Registry

	// Listeners
	controlListener net.Listener
	dataListener    net.Listener
	httpListener    net.Listener
	httpsListener   net.Listener

	// Sharded pending data connections for reduced lock contention
	// Shard by hashing conn_id to one of N buckets
	pendingShards [64]pendingShard

	// Port allocator for TCP tunnels
	portAllocator *PortAllocator

	// Rate limiter
	rateLimiter *RateLimiter

	// Stats reporter
	stats *StatsReporter

	// Reusable buffer pool (saves GC pressure at 1M+ connections)
	bufPool sync.Pool

	// Management HTTP server (for push revocation from dashboard)
	mgmtServer *http.Server

	// Pre-warmed data connections, keyed by clientID → chan *readyConn.
	// The client continuously fills this pool; requests pop from it for ~0 latency.
	readyConns sync.Map

	// Shutdown
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// pendingShard holds one shard of the pending-data-connections map.
type pendingShard struct {
	mu    sync.Mutex
	conns map[string]chan net.Conn
}

// readyConn is a pre-warmed data connection sitting in the per-client pool.
type readyConn struct {
	conn      net.Conn
	transport *protocol.Transport
}

// shardFor returns the shard index for a connection ID.
func shardFor(connID string) int {
	// FNV-1a-like hash — fast, good distribution
	h := uint32(2166136261)
	for i := 0; i < len(connID); i++ {
		h ^= uint32(connID[i])
		h *= 16777619
	}
	return int(h & 63) // 64 shards
}

// setNoDelay disables Nagle's algorithm on TCP connections.
// Without this, small writes (HTTP headers, framing) may be delayed up to 40 ms.
func setNoDelay(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
}

// NewServer creates a new tunnel server
func NewServer(config *Config) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		config:        config,
		registry:      NewRegistry(),
		portAllocator: NewPortAllocator(config.TCPPortMin, config.TCPPortMax),
		rateLimiter:   NewRateLimiter(config.TunnelCreationRateLimit),
		stats:         NewStatsReporter(config.DashboardURL, config.DashboardAPIKey),
		bufPool: sync.Pool{
			New: func() interface{} {
				buf := make([]byte, 64*1024) // 64 KB — better throughput than 32 KB
				return &buf
			},
		},
		ctx:    ctx,
		cancel: cancel,
	}
	// Initialize sharded pending maps
	for i := range s.pendingShards {
		s.pendingShards[i].conns = make(map[string]chan net.Conn)
	}
	return s
}

// Start starts all server listeners
func (s *Server) Start() error {
	var err error

	// Start control listener
	if s.config.TLSCertFile != "" && s.config.TLSKeyFile != "" {
		s.controlListener, err = s.startTLSListener(s.config.ControlAddr)
	} else {
		s.controlListener, err = net.Listen("tcp", s.config.ControlAddr)
	}
	if err != nil {
		return fmt.Errorf("failed to start control listener: %w", err)
	}
	log.Printf("[Server] Control listener started on %s", s.config.ControlAddr)

	// Start data listener (for data connections)
	s.dataListener, err = net.Listen("tcp", s.config.DataAddr)
	if err != nil {
		return fmt.Errorf("failed to start data listener: %w", err)
	}
	log.Printf("[Server] Data listener started on %s", s.config.DataAddr)

	// Start HTTP listener
	s.httpListener, err = net.Listen("tcp", s.config.HTTPAddr)
	if err != nil {
		return fmt.Errorf("failed to start HTTP listener: %w", err)
	}
	log.Printf("[Server] HTTP listener started on %s", s.config.HTTPAddr)

	// Start HTTPS listener. If no cert files are configured, use an
	// in-memory self-signed certificate so local HTTPS tunnels work by default.
	if s.config.HTTPSAddr != "" {
		s.httpsListener, err = s.startHTTPSListener(s.config.HTTPSAddr)
		if err != nil {
			return fmt.Errorf("failed to start HTTPS listener: %w", err)
		}
		log.Printf("[Server] HTTPS listener started on %s", s.config.HTTPSAddr)
	}

	// Start accepting connections
	s.wg.Add(3)
	go s.acceptControlConnections()
	go s.acceptDataConnections()
	go s.acceptHTTPConnections()

	if s.httpsListener != nil {
		s.wg.Add(1)
		go s.acceptHTTPSConnections()
	}

	// Start heartbeat monitor
	s.wg.Add(1)
	go s.heartbeatMonitor()

	// Start rate-limiter cleanup so disconnected clients do not leave idle limiters forever.
	s.rateLimiter.StartCleanup(s.ctx, 5*time.Minute)

	// Start stats reporting (every 30 seconds)
	s.stats.StartPeriodicReporting(s.ctx, 30*time.Second)

	return nil
}

// startTLSListener starts a TLS listener
func (s *Server) startTLSListener(addr string) (net.Listener, error) {
	cert, err := tls.LoadX509KeyPair(s.config.TLSCertFile, s.config.TLSKeyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load TLS cert: %w", err)
	}

	config := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}

	return tls.Listen("tcp", addr, config)
}

func (s *Server) startHTTPSListener(addr string) (net.Listener, error) {
	if (s.config.TLSCertFile == "") != (s.config.TLSKeyFile == "") {
		return nil, fmt.Errorf("both --tls-cert and --tls-key are required")
	}
	if s.config.TLSCertFile != "" {
		return s.startTLSListener(addr)
	}

	cert, err := generateSelfSignedCert(s.config.Domain)
	if err != nil {
		return nil, err
	}
	log.Printf("[Server] HTTPS using generated self-signed certificate for local/testing use")
	return tls.Listen("tcp", addr, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
}

func generateSelfSignedCert(domain string) (tls.Certificate, error) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to generate TLS key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to generate TLS serial: %w", err)
	}

	dnsNames := []string{"localhost"}
	ipAddresses := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if domain != "" && domain != "localhost" {
		if ip := net.ParseIP(domain); ip != nil {
			ipAddresses = append(ipAddresses, ip)
		} else {
			dnsNames = append(dnsNames, domain, "*."+domain)
		}
	}

	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "Gatewire self-signed HTTPS",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddresses,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to generate TLS certificate: %w", err)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to load generated TLS certificate: %w", err)
	}
	return cert, nil
}

// Stop stops the server
func (s *Server) Stop() {
	log.Println("[Server] Shutting down...")
	s.cancel()

	if s.controlListener != nil {
		s.controlListener.Close()
	}
	if s.dataListener != nil {
		s.dataListener.Close()
	}
	if s.httpListener != nil {
		s.httpListener.Close()
	}
	if s.httpsListener != nil {
		s.httpsListener.Close()
	}
	if s.mgmtServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.mgmtServer.Shutdown(ctx); err != nil {
			log.Printf("[Server] Management server shutdown error: %v", err)
		}
		cancel()
	}

	s.wg.Wait()
	log.Println("[Server] Shutdown complete")
}

// acceptControlConnections accepts control connections
func (s *Server) acceptControlConnections() {
	defer s.wg.Done()

	for {
		conn, err := s.controlListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
				log.Printf("[Server] Control accept error: %v", err)
				continue
			}
		}
		setNoDelay(conn)
		go s.handleControlConnection(conn)
	}
}

// acceptDataConnections accepts data connections
func (s *Server) acceptDataConnections() {
	defer s.wg.Done()

	for {
		conn, err := s.dataListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
				log.Printf("[Server] Data accept error: %v", err)
				continue
			}
		}
		setNoDelay(conn)
		go s.handleDataConnection(conn)
	}
}

// acceptHTTPConnections accepts HTTP connections
func (s *Server) acceptHTTPConnections() {
	defer s.wg.Done()

	for {
		conn, err := s.httpListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
				log.Printf("[Server] HTTP accept error: %v", err)
				continue
			}
		}
		setNoDelay(conn)
		go s.handleHTTPConnection(conn, false)
	}
}

// acceptHTTPSConnections accepts HTTPS connections
func (s *Server) acceptHTTPSConnections() {
	defer s.wg.Done()

	for {
		conn, err := s.httpsListener.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
				log.Printf("[Server] HTTPS accept error: %v", err)
				continue
			}
		}
		setNoDelay(conn)
		go s.handleHTTPConnection(conn, true)
	}
}

// handleControlConnection handles a control connection
func (s *Server) handleControlConnection(conn net.Conn) {
	transport := protocol.NewTransport(conn)
	log.Printf("[Server] New control connection from %s", conn.RemoteAddr())

	// Set deadline for auth — prevents goroutine leak from idle connections
	conn.SetDeadline(time.Now().Add(30 * time.Second))

	// Wait for auth message
	msg, err := transport.Receive()
	if err != nil {
		log.Printf("[Server] Failed to receive auth: %v", err)
		conn.Close()
		return
	}

	// Clear the deadline after successful auth read
	conn.SetDeadline(time.Time{})

	if msg.Type != protocol.MsgTypeAuth {
		log.Printf("[Server] Expected AUTH, got %s", msg.Type)
		transport.SendMessage(protocol.MsgTypeError, protocol.ErrorResponse{Error: "expected AUTH message"})
		conn.Close()
		return
	}

	var authReq protocol.AuthRequest
	if err := msg.ParsePayload(&authReq); err != nil {
		log.Printf("[Server] Failed to parse auth: %v", err)
		transport.SendMessage(protocol.MsgTypeAuthError, protocol.AuthErrorResponse{Error: "invalid auth payload"})
		conn.Close()
		return
	}

	// Validate token — check cache first, then ask dashboard on miss (no polling)
	clientID, ok := s.config.ValidateToken(authReq.Token)
	if !ok && s.config.DashboardURL != "" {
		// On-demand single-token validation — zero background load
		if cid, valid := s.validateTokenWithDashboard(authReq.Token); valid {
			s.config.CacheToken(authReq.Token, cid)
			clientID, ok = cid, true
		}
	}
	if !ok {
		tokenPreview := authReq.Token
		if len(tokenPreview) > 16 {
			tokenPreview = tokenPreview[:16]
		}
		log.Printf("[Server] Invalid token from %s (token: %s...)", conn.RemoteAddr(), tokenPreview)
		log.Printf("[Server] Known tokens (static): %d", s.config.StaticTokenCount())
		transport.SendMessage(protocol.MsgTypeAuthError, protocol.AuthErrorResponse{Error: "invalid token"})
		conn.Close()
		return
	}

	// Create session
	sessionID := GenerateID("sess")
	session := NewClientSession(sessionID, authReq.Token, transport)
	s.registry.AddClient(session)

	log.Printf("[Server] Client authenticated: %s (session: %s)", clientID, sessionID)

	// Send auth OK — ClientID carries the user identity (email) from the dashboard,
	// SessionID is the unique per-connection identity used for the pre-warm pool.
	transport.SendMessage(protocol.MsgTypeAuthOK, protocol.AuthOKResponse{
		ClientID:  clientID,
		SessionID: sessionID,
		Message:   "authenticated successfully",
	})

	// Handle control messages
	s.handleControlMessages(session)
}

func (s *Server) cleanupClientSession(session *ClientSession) {
	// Report tunnel end stats for all tunnels and return TCP ports to the allocator.
	session.mu.RLock()
	for tunnelID, tunnel := range session.Tunnels {
		s.stats.ReportTunnelEnd(tunnelID)
		if tunnel.PublicPort > 0 {
			s.portAllocator.Release(tunnel.PublicPort)
		}
		log.Printf("[Server] Auto-closed tunnel: %s", tunnelID)
	}
	session.mu.RUnlock()

	s.drainReadyConns(session.ID)

	// RemoveClient handles registry cleanup: host mappings, port mappings,
	// listener close, and tunnelToClient removal.
	s.registry.RemoveClient(session.ID)
	if session.Transport != nil {
		session.Transport.Close()
	}
	log.Printf("[Server] Client disconnected: %s", session.ID)
}

// handleControlMessages handles messages on a control connection
func (s *Server) handleControlMessages(session *ClientSession) {
	defer func() {
		s.cleanupClientSession(session)
	}()

	for {
		msg, err := session.Transport.Receive()
		if err != nil {
			if err != io.EOF {
				log.Printf("[Server] Control receive error: %v", err)
			}
			return
		}

		switch msg.Type {
		case protocol.MsgTypeHeartbeat:
			session.UpdateHeartbeat()
			session.Transport.SendMessage(protocol.MsgTypePong, protocol.PongResponse{
				Timestamp: time.Now().UnixMilli(),
			})

		case protocol.MsgTypeCreateTunnel:
			s.handleCreateTunnel(session, msg)

		case protocol.MsgTypeCloseTunnel:
			s.handleCloseTunnel(session, msg)

		default:
			log.Printf("[Server] Unknown message type: %s", msg.Type)
		}
	}
}

// handleCreateTunnel handles tunnel creation requests
func (s *Server) handleCreateTunnel(session *ClientSession, msg *protocol.Message) {
	var req protocol.CreateTunnelRequest
	if err := msg.ParsePayload(&req); err != nil {
		session.Transport.SendMessage(protocol.MsgTypeTunnelError, protocol.TunnelErrorResponse{
			Error: "invalid tunnel request",
		})
		return
	}

	log.Printf("[Server] Create tunnel request: type=%s, local=%s:%d", req.Type, req.LocalHost, req.LocalPort)

	// Check rate limit
	if !s.rateLimiter.Allow(session.ID) {
		session.Transport.SendMessage(protocol.MsgTypeTunnelError, protocol.TunnelErrorResponse{
			Error:     "rate limit exceeded",
			Type:      req.Type,
			LocalPort: req.LocalPort,
		})
		return
	}

	// Check tunnel limit
	session.mu.RLock()
	tunnelCount := len(session.Tunnels)
	session.mu.RUnlock()
	if tunnelCount >= s.config.MaxTunnelsPerClient {
		session.Transport.SendMessage(protocol.MsgTypeTunnelError, protocol.TunnelErrorResponse{
			Error:     "tunnel limit exceeded",
			Type:      req.Type,
			LocalPort: req.LocalPort,
		})
		return
	}

	var tunnel *Tunnel
	var err error

	switch req.Type {
	case protocol.TunnelTypeTCP:
		tunnel, err = s.createTCPTunnel(session, &req)
	case protocol.TunnelTypeHTTP:
		tunnel, err = s.createHTTPTunnel(session, &req, false)
	case protocol.TunnelTypeHTTPS:
		tunnel, err = s.createHTTPTunnel(session, &req, true)
	default:
		err = fmt.Errorf("unknown tunnel type: %s", req.Type)
	}

	if err != nil {
		session.Transport.SendMessage(protocol.MsgTypeTunnelError, protocol.TunnelErrorResponse{
			Error:     err.Error(),
			Type:      req.Type,
			LocalPort: req.LocalPort,
		})
		return
	}

	// Add tunnel to session
	session.AddTunnel(tunnel)

	// Report tunnel start to stats
	subdomain := ""
	if tunnel.PublicURL != "" {
		parts := strings.Split(tunnel.PublicURL, "://")
		if len(parts) > 1 {
			hostParts := strings.Split(parts[1], ".")
			if len(hostParts) > 0 {
				subdomain = hostParts[0]
			}
		}
	}
	tunnel.Stats = s.stats.ReportTunnelStart(tunnel.ID, session.Token, string(tunnel.Type), subdomain, tunnel.PublicURL, tunnel.LocalPort)

	// Start TCP accept goroutine AFTER Stats is assigned to prevent race condition
	if tunnel.Type == protocol.TunnelTypeTCP && tunnel.Listener != nil {
		go s.acceptTCPTunnelConnections(tunnel, session)
	}

	// Send success response (include local host/port so client can track)
	resp := protocol.TunnelOKResponse{
		TunnelID:   tunnel.ID,
		PublicURL:  tunnel.PublicURL,
		PublicPort: tunnel.PublicPort,
		Type:       tunnel.Type,
		LocalHost:  tunnel.LocalHost,
		LocalPort:  tunnel.LocalPort,
	}
	session.Transport.SendMessage(protocol.MsgTypeTunnelOK, resp)

	log.Printf("[Server] Tunnel created: %s (type: %s, url: %s, port: %d)",
		tunnel.ID, tunnel.Type, tunnel.PublicURL, tunnel.PublicPort)
}

// createTCPTunnel creates a TCP tunnel
func (s *Server) createTCPTunnel(session *ClientSession, req *protocol.CreateTunnelRequest) (*Tunnel, error) {
	// Allocate port
	var port int
	var err error

	if req.RequestedPort > 0 {
		port, err = s.portAllocator.AllocateSpecific(req.RequestedPort)
	} else {
		port, err = s.portAllocator.Allocate()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to allocate port: %w", err)
	}

	// Start listener for this tunnel
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		s.portAllocator.Release(port)
		return nil, fmt.Errorf("failed to start listener: %w", err)
	}

	tunnelID := GenerateID("tun")
	tunnel := &Tunnel{
		ID:         tunnelID,
		Type:       protocol.TunnelTypeTCP,
		LocalHost:  req.LocalHost,
		LocalPort:  req.LocalPort,
		PublicPort: port,
		ClientID:   session.ID,
		CreatedAt:  time.Now(),
		Listener:   listener,
	}

	// Register tunnel
	s.registry.RegisterTCPTunnel(port, tunnelID, session.ID)

	// NOTE: TCP accept goroutine is started in handleCreateTunnel after Stats is assigned

	return tunnel, nil
}

// acceptTCPTunnelConnections accepts connections for a TCP tunnel
func (s *Server) acceptTCPTunnelConnections(tunnel *Tunnel, session *ClientSession) {
	for {
		conn, err := tunnel.Listener.Accept()
		if err != nil {
			// Check if this is a temporary/transient error — retry instead of dying
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				log.Printf("[Server] TCP tunnel temporary accept error (retrying): %v", err)
				time.Sleep(50 * time.Millisecond)
				continue
			}
			// Permanent error (listener closed) — exit
			log.Printf("[Server] TCP tunnel accept error (stopping): %v", err)
			return
		}

		go s.handleTCPTunnelConnection(tunnel, session, conn)
	}
}

// handleTCPTunnelConnection handles an incoming TCP tunnel connection
func (s *Server) handleTCPTunnelConnection(tunnel *Tunnel, session *ClientSession, inbound net.Conn) {
	// Enforce MaxConnectionsPerTunnel
	current := atomic.AddInt64(&tunnel.ActiveConns, 1)
	defer atomic.AddInt64(&tunnel.ActiveConns, -1)
	if int(current) > s.config.MaxConnectionsPerTunnel {
		log.Printf("[Server] Connection limit reached for tunnel %s (%d/%d)", tunnel.ID, current, s.config.MaxConnectionsPerTunnel)
		inbound.Close()
		return
	}

	connID := GenerateID("conn")
	log.Printf("[Server] New TCP connection %s on port %d from %s",
		connID, tunnel.PublicPort, inbound.RemoteAddr())

	// Track request in stats
	if tunnel.Stats != nil {
		tunnel.Stats.AddRequest()
	}

	// --- Fast path: pre-warmed connection ---
	if rc := s.popReadyConn(session.ID); rc != nil {
		err := rc.transport.SendMessage(protocol.MsgTypeAssignConn, protocol.AssignConnRequest{
			ConnID:     connID,
			TunnelID:   tunnel.ID,
			Proto:      tunnel.Type,
			RemoteAddr: inbound.RemoteAddr().String(),
		})
		if err != nil {
			log.Printf("[Server] Failed to assign pre-warmed TCP conn: %v", err)
			rc.conn.Close()
			// fall through to on-demand
		} else {
			s.bridgeConnectionsWithStats(inbound, rc.conn, tunnel.Stats)
			return
		}
	}

	// --- On-demand path ---
	// Create channel for data connection
	dataChan := make(chan net.Conn, 1)
	shard := &s.pendingShards[shardFor(connID)]
	shard.mu.Lock()
	shard.conns[connID] = dataChan
	shard.mu.Unlock()

	defer func() {
		shard.mu.Lock()
		delete(shard.conns, connID)
		shard.mu.Unlock()
		inbound.Close()
	}()

	// Notify client of incoming connection
	err := session.Transport.SendMessage(protocol.MsgTypeIncoming, protocol.IncomingConnection{
		TunnelID:   tunnel.ID,
		ConnID:     connID,
		Proto:      tunnel.Type,
		RemoteAddr: inbound.RemoteAddr().String(),
	})
	if err != nil {
		log.Printf("[Server] Failed to send incoming notification: %v", err)
		return
	}

	// Wait for data connection
	select {
	case dataConn := <-dataChan:
		// Bridge the connections with stats
		s.bridgeConnectionsWithStats(inbound, dataConn, tunnel.Stats)
	case <-time.After(30 * time.Second):
		log.Printf("[Server] Timeout waiting for data connection: %s", connID)
	case <-s.ctx.Done():
		return
	}
}

// createHTTPTunnel creates an HTTP or HTTPS tunnel
func (s *Server) createHTTPTunnel(session *ClientSession, req *protocol.CreateTunnelRequest, isHTTPS bool) (*Tunnel, error) {
	if isHTTPS && s.httpsListener == nil {
		return nil, fmt.Errorf("https listener is not enabled")
	}

	// Generate or validate subdomain
	subdomain := req.RequestedSubdomain
	if subdomain == "" {
		subdomain = GenerateSubdomain()
	} else {
		// Validate subdomain: alphanumeric + hyphens, 1-63 chars, no leading/trailing hyphens
		if len(subdomain) > 63 {
			return nil, fmt.Errorf("subdomain too long (max 63 characters)")
		}
		for i, c := range subdomain {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return nil, fmt.Errorf("invalid subdomain: only alphanumeric characters and hyphens allowed")
			}
			if c == '-' && (i == 0 || i == len(subdomain)-1) {
				return nil, fmt.Errorf("invalid subdomain: cannot start or end with a hyphen")
			}
		}
	}

	hostname := fmt.Sprintf("%s.%s", subdomain, s.config.Domain)

	tunnelID := GenerateID("tun")
	tunnelType := protocol.TunnelTypeHTTP
	scheme := "http"
	if isHTTPS {
		tunnelType = protocol.TunnelTypeHTTPS
		scheme = "https"
	}

	// Build public URL — include port if non-standard (not 80/443)
	listenAddr := s.config.HTTPAddr
	if isHTTPS {
		listenAddr = s.config.HTTPSAddr
	}
	urlHost := hostname
	if port := extractPort(listenAddr); port != "" {
		defaultPort := "80"
		if isHTTPS {
			defaultPort = "443"
		}
		if port != defaultPort {
			urlHost = hostname + ":" + port
		}
	}

	tunnel := &Tunnel{
		ID:        tunnelID,
		Type:      tunnelType,
		LocalHost: req.LocalHost,
		LocalPort: req.LocalPort,
		PublicURL: fmt.Sprintf("%s://%s", scheme, urlHost),
		ClientID:  session.ID,
		CreatedAt: time.Now(),
	}

	// Atomically check & register to prevent TOCTOU race
	if !s.registry.RegisterHTTPTunnelIfAvailable(hostname, tunnelID, session.ID) {
		return nil, fmt.Errorf("hostname already in use: %s", hostname)
	}

	return tunnel, nil
}

// handleHTTPConnection handles an HTTP/HTTPS connection
func (s *Server) handleHTTPConnection(conn net.Conn, isHTTPS bool) {
	defer conn.Close()

	// Read deadline prevents indefinitely hanging on slow/stuck clients.
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	reader := bufio.NewReaderSize(conn, 16384)

	// Read HTTP headers line-by-line until the empty line (\r\n).
	// Previous Peek(Buffered+1) approach always tried to read one byte beyond
	// the available data, causing a 30-second block on every GET request that
	// has no body (the fill() call would block until the deadline fired).
	var headerBuf bytes.Buffer
	for {
		line, err := reader.ReadBytes('\n')
		headerBuf.Write(line)
		if err != nil {
			log.Printf("[Server] Failed to read HTTP headers: %v", err)
			return
		}
		// Empty line marks end of HTTP headers (\r\n or bare \n)
		if (len(line) == 2 && line[0] == '\r' && line[1] == '\n') ||
			(len(line) == 1 && line[0] == '\n') {
			break
		}
		if headerBuf.Len() > 16384 {
			log.Printf("[Server] HTTP headers too large (>16KB)")
			conn.Write([]byte("HTTP/1.1 431 Request Header Fields Too Large\r\n\r\n"))
			return
		}
	}
	headerData := headerBuf.Bytes()

	// Clear the deadline — the bridge will handle its own timeouts
	conn.SetDeadline(time.Time{})

	// Parse Host header
	host := s.extractHost(string(headerData))
	if host == "" {
		log.Printf("[Server] No Host header found")
		conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\nNo Host header"))
		return
	}

	// Strip port from host if present
	if idx := strings.LastIndex(host, ":"); idx != -1 {
		host = host[:idx]
	}

	log.Printf("[Server] HTTP request for host: %s", host)

	// Find tunnel by host
	tunnelID, ok := s.registry.GetTunnelByHost(host)
	if !ok {
		log.Printf("[Server] No tunnel found for host: %s", host)
		conn.Write([]byte("HTTP/1.1 404 Not Found\r\n\r\nTunnel not found"))
		return
	}

	// Get client session
	session := s.registry.GetClientByTunnel(tunnelID)
	if session == nil {
		log.Printf("[Server] No session found for tunnel: %s", tunnelID)
		conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\nTunnel not available"))
		return
	}

	tunnel := session.GetTunnel(tunnelID)
	if tunnel == nil {
		log.Printf("[Server] Tunnel not found in session: %s", tunnelID)
		conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\nTunnel not available"))
		return
	}

	// Enforce MaxConnectionsPerTunnel
	current := atomic.AddInt64(&tunnel.ActiveConns, 1)
	defer atomic.AddInt64(&tunnel.ActiveConns, -1)
	if int(current) > s.config.MaxConnectionsPerTunnel {
		log.Printf("[Server] Connection limit reached for tunnel %s (%d/%d)", tunnel.ID, current, s.config.MaxConnectionsPerTunnel)
		conn.Write([]byte("HTTP/1.1 503 Service Unavailable\r\n\r\nToo many connections"))
		return
	}

	connID := GenerateID("conn")
	log.Printf("[Server] New HTTP connection %s for tunnel %s", connID, tunnelID)

	// Track request in stats
	if tunnel.Stats != nil {
		tunnel.Stats.AddRequest()
	}

	// --- Fast path: use a pre-warmed connection if one is ready ---
	if rc := s.popReadyConn(session.ID); rc != nil {
		log.Printf("[Server] Using pre-warmed connection for %s (session: %s)", connID, session.ID)
		// Tell the client goroutine which tunnel/conn this is
		err := rc.transport.SendMessage(protocol.MsgTypeAssignConn, protocol.AssignConnRequest{
			ConnID:     connID,
			TunnelID:   tunnelID,
			Proto:      tunnel.Type,
			RemoteAddr: conn.RemoteAddr().String(),
		})
		if err != nil {
			log.Printf("[Server] Failed to assign pre-warmed conn: %v", err)
			rc.conn.Close()
			// fall through to on-demand path
		} else {
			// Deliver header bytes + remainder to the pre-warmed conn, then bridge
			rc.conn.Write(headerData)
			if tunnel.Stats != nil {
				tunnel.Stats.AddBytesIn(int64(len(headerData)))
			}
			if reader.Buffered() > 0 {
				remaining := make([]byte, reader.Buffered())
				io.ReadFull(reader, remaining)
				rc.conn.Write(remaining)
				if tunnel.Stats != nil {
					tunnel.Stats.AddBytesIn(int64(len(remaining)))
				}
			}
			s.bridgeConnectionsWithStats(conn, rc.conn, tunnel.Stats)
			return
		}
	}

	// --- On-demand path (fallback / pool empty) ---
	// Create channel for data connection
	dataChan := make(chan net.Conn, 1)
	shard := &s.pendingShards[shardFor(connID)]
	shard.mu.Lock()
	shard.conns[connID] = dataChan
	shard.mu.Unlock()

	defer func() {
		shard.mu.Lock()
		delete(shard.conns, connID)
		shard.mu.Unlock()
	}()

	// Notify client
	err := session.Transport.SendMessage(protocol.MsgTypeIncoming, protocol.IncomingConnection{
		TunnelID:   tunnelID,
		ConnID:     connID,
		Proto:      tunnel.Type,
		RemoteAddr: conn.RemoteAddr().String(),
	})
	if err != nil {
		log.Printf("[Server] Failed to send incoming notification: %v", err)
		return
	}

	// Wait for data connection
	select {
	case dataConn := <-dataChan:
		// Write the buffered header data + any remaining buffered content
		dataConn.Write(headerData)
		// Track initial bytes
		if tunnel.Stats != nil {
			tunnel.Stats.AddBytesIn(int64(len(headerData)))
		}
		// Flush anything else buffered in the reader, then bridge the raw conn
		if reader.Buffered() > 0 {
			remaining := make([]byte, reader.Buffered())
			io.ReadFull(reader, remaining)
			dataConn.Write(remaining)
			if tunnel.Stats != nil {
				tunnel.Stats.AddBytesIn(int64(len(remaining)))
			}
		}
		// Bridge the connections with stats
		s.bridgeConnectionsWithStats(conn, dataConn, tunnel.Stats)
	case <-time.After(30 * time.Second):
		log.Printf("[Server] Timeout waiting for data connection: %s", connID)
		conn.Write([]byte("HTTP/1.1 504 Gateway Timeout\r\n\r\nTimeout"))
	case <-s.ctx.Done():
		return
	}
}

// extractHost extracts the Host header from an HTTP request
func (s *Server) extractHost(request string) string {
	lines := strings.Split(request, "\r\n")
	for _, line := range lines {
		if strings.HasPrefix(strings.ToLower(line), "host:") {
			return strings.TrimSpace(line[5:])
		}
	}
	return ""
}

// handleDataConnection handles a data connection from client.
// Supports two sub-protocols:
//
//	DATA_DIAL  — existing on-demand flow (client dials after INCOMING notification)
//	DATA_READY — pre-warm flow (client pre-dials; server assigns conn on next request)
func (s *Server) handleDataConnection(conn net.Conn) {
	// Short deadline only for the initial handshake message
	conn.SetDeadline(time.Now().Add(30 * time.Second))

	transport := protocol.NewTransport(conn)

	msg, err := transport.Receive()
	if err != nil {
		log.Printf("[Server] Failed to receive data handshake: %v", err)
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{}) // clear after successful read

	switch msg.Type {
	case protocol.MsgTypeDataDial:
		var req protocol.DataDialRequest
		if err := msg.ParsePayload(&req); err != nil {
			log.Printf("[Server] Failed to parse DATA_DIAL: %v", err)
			conn.Close()
			return
		}
		log.Printf("[Server] DATA_DIAL conn_id=%s", req.ConnID)

		dataShard := &s.pendingShards[shardFor(req.ConnID)]
		dataShard.mu.Lock()
		dataChan, ok := dataShard.conns[req.ConnID]
		dataShard.mu.Unlock()

		if !ok {
			log.Printf("[Server] No pending connection for: %s", req.ConnID)
			conn.Close()
			return
		}
		select {
		case dataChan <- conn:
		default:
			log.Printf("[Server] Failed to hand off data connection: %s", req.ConnID)
			conn.Close()
		}

	case protocol.MsgTypeDataReady:
		// Pre-warm: client has a spare connection ready.
		// Park it in the per-client pool until an inbound request claims it.
		var req protocol.DataReadyRequest
		if err := msg.ParsePayload(&req); err != nil {
			log.Printf("[Server] Failed to parse DATA_READY: %v", err)
			conn.Close()
			return
		}
		pool := s.getOrCreateReadyPool(req.ClientID)
		rc := &readyConn{conn: conn, transport: transport}
		select {
		case pool <- rc:
			// Parked — will be claimed by the next inbound request
		case <-s.ctx.Done():
			conn.Close()
		}

	default:
		log.Printf("[Server] Unexpected data handshake type: %s", msg.Type)
		conn.Close()
	}
}

// getOrCreateReadyPool returns (or creates) the pre-warm pool channel for a client.
func (s *Server) getOrCreateReadyPool(clientID string) chan *readyConn {
	// 64-deep buffer — up to 64 idle connections per client before we start blocking
	ch := make(chan *readyConn, 64)
	if actual, loaded := s.readyConns.LoadOrStore(clientID, ch); loaded {
		return actual.(chan *readyConn)
	}
	return ch
}

// popReadyConn tries to grab a pre-warmed connection for the given client.
// Returns nil if the pool is empty (caller falls back to on-demand flow).
func (s *Server) popReadyConn(clientID string) *readyConn {
	v, ok := s.readyConns.Load(clientID)
	if !ok {
		return nil
	}
	pool := v.(chan *readyConn)
	select {
	case rc := <-pool:
		return rc
	default:
		return nil
	}
}

// drainReadyConns closes and removes any idle pre-warmed data connections for a session.
func (s *Server) drainReadyConns(clientID string) {
	v, ok := s.readyConns.LoadAndDelete(clientID)
	if !ok {
		return
	}
	pool := v.(chan *readyConn)
	for {
		select {
		case rc := <-pool:
			if rc != nil {
				rc.conn.Close()
			}
		default:
			return
		}
	}
}

// bridgeConnections bridges two connections, copying data both ways
func (s *Server) bridgeConnections(conn1, conn2 net.Conn) {
	s.bridgeConnectionsWithStats(conn1, conn2, nil)
}

// bridgeConnectionsWithStats bridges two connections with optional stats tracking
func (s *Server) bridgeConnectionsWithStats(conn1, conn2 net.Conn, stats *TunnelStats) {
	var wg sync.WaitGroup
	wg.Add(2)

	copyWithStats := func(dst, src net.Conn, countBytes func(int64)) {
		defer wg.Done()
		bufp := s.bufPool.Get().(*[]byte)
		buf := *bufp
		defer s.bufPool.Put(bufp)
		for {
			nr, readErr := src.Read(buf)
			if nr > 0 {
				nw, writeErr := dst.Write(buf[:nr])
				if nw > 0 && countBytes != nil {
					countBytes(int64(nw))
				}
				if writeErr != nil {
					break
				}
				if nr != nw {
					break
				}
			}
			if readErr != nil {
				break
			}
		}
		// Close write side to signal EOF
		if tcpConn, ok := dst.(*net.TCPConn); ok {
			tcpConn.CloseWrite()
		} else if tlsConn, ok := dst.(*tls.Conn); ok {
			tlsConn.CloseWrite()
		}
	}

	// conn1 -> conn2 is bytes out (to client)
	// conn2 -> conn1 is bytes in (from client)
	go copyWithStats(conn1, conn2, func(n int64) {
		if stats != nil {
			stats.AddBytesOut(n)
		}
	})
	go copyWithStats(conn2, conn1, func(n int64) {
		if stats != nil {
			stats.AddBytesIn(n)
		}
	})

	wg.Wait()
	conn1.Close()
	conn2.Close()
}

// handleCloseTunnel handles tunnel close requests
func (s *Server) handleCloseTunnel(session *ClientSession, msg *protocol.Message) {
	var req protocol.CloseTunnelRequest
	if err := msg.ParsePayload(&req); err != nil {
		return
	}

	tunnel := session.GetTunnel(req.TunnelID)
	if tunnel == nil {
		return
	}

	// Report tunnel end to stats
	s.stats.ReportTunnelEnd(req.TunnelID)

	// Close TCP listener if exists
	if tunnel.Listener != nil {
		tunnel.Listener.Close()
	}

	// Release port if TCP
	if tunnel.PublicPort > 0 {
		s.portAllocator.Release(tunnel.PublicPort)
	}

	// Remove hostname/port mapping from registry to prevent ghost mappings
	if tunnel.PublicURL != "" {
		idx := len("http://")
		if len(tunnel.PublicURL) > 8 && tunnel.PublicURL[4] == 's' {
			idx = len("https://")
		}
		if idx < len(tunnel.PublicURL) {
			hostname := tunnel.PublicURL[idx:]
			// Use internal method to remove host mapping
			hsh := &s.registry.hostShards[hashStr(hostname)]
			hsh.mu.Lock()
			delete(hsh.hosts, hostname)
			hsh.mu.Unlock()
		}
	}
	if tunnel.PublicPort > 0 {
		s.registry.portMu.Lock()
		delete(s.registry.tcpPortToTunnel, tunnel.PublicPort)
		s.registry.portMu.Unlock()
	}
	s.registry.tcMu.Lock()
	delete(s.registry.tunnelToClient, req.TunnelID)
	s.registry.tcMu.Unlock()

	session.RemoveTunnel(req.TunnelID)
	log.Printf("[Server] Tunnel closed: %s", req.TunnelID)
}

// heartbeatMonitor monitors client heartbeats
func (s *Server) heartbeatMonitor() {
	defer s.wg.Done()

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			// Collect stale client IDs first, then remove outside the callback
			var staleIDs []string
			s.registry.ForEachClient(func(session *ClientSession) {
				session.mu.RLock()
				lastHB := session.LastHeartbeat
				session.mu.RUnlock()

				if time.Since(lastHB) > s.config.HeartbeatTimeout {
					log.Printf("[Server] Client %s heartbeat timeout", session.ID)
					staleIDs = append(staleIDs, session.ID)
				}
			})
			for _, id := range staleIDs {
				// Close the transport to unblock handleControlMessages, which will
				// trigger the deferred cleanup (RemoveClient, stats reporting, etc.)
				if session := s.registry.GetClient(id); session != nil {
					session.Transport.Close()
				}
			}

		case <-s.ctx.Done():
			return
		}
	}
}

// extractPort returns just the port number from a ":port" or "host:port" address.
func extractPort(addr string) string {
	if addr == "" {
		return ""
	}
	idx := strings.LastIndex(addr, ":")
	if idx == -1 {
		return ""
	}
	return addr[idx+1:]
}

// validateTokenWithDashboard performs a single on-demand HTTP lookup against the dashboard.
// Returns (clientID, true) on success; ("", false) on any error or invalid token.
func (s *Server) validateTokenWithDashboard(token string) (string, bool) {
	if s.config.DashboardURL == "" {
		return "", false
	}
	validateURL := s.config.DashboardURL + "/api/validate-token?token=" + url.QueryEscape(token)
	req, err := http.NewRequest("GET", validateURL, nil)
	if err != nil {
		log.Printf("[Auth] Failed to build validate request: %v", err)
		return "", false
	}
	if s.config.DashboardAPIKey != "" {
		req.Header.Set("X-API-Key", s.config.DashboardAPIKey)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[Auth] Dashboard validate call failed: %v", err)
		return "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[Auth] Dashboard validate returned HTTP %d for token prefix %.12s...", resp.StatusCode, token)
		return "", false
	}

	var result struct {
		Valid bool   `json:"valid"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		log.Printf("[Auth] Failed to decode validate response: %v", err)
		return "", false
	}
	if !result.Valid {
		log.Printf("[Auth] Dashboard says token is invalid (prefix %.12s...)", token)
		return "", false
	}
	log.Printf("[Auth] Token validated via dashboard: %s (prefix %.12s...)", result.Email, token)
	return result.Email, true
}

// StartManagementServer starts the internal HTTP management server that receives
// push notifications from the dashboard (e.g., token revocation).
func (s *Server) StartManagementServer() {
	if s.config.ManagementAddr == "" {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/revoke-token", s.handleRevokeToken)
	s.mgmtServer = &http.Server{
		Addr:         s.config.ManagementAddr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("[Server] Management server listening on %s", s.config.ManagementAddr)
		if err := s.mgmtServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[Server] Management server error: %v", err)
		}
	}()
}

// handleRevokeToken receives a JSON body `{"token":"..."}` from the dashboard and
// immediately evicts the token from the local cache.
func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.config.DashboardAPIKey != "" {
		if r.Header.Get("X-API-Key") != s.config.DashboardAPIKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.config.EvictToken(body.Token)
	log.Printf("[Server] Token evicted via management API (prefix: %.12s...)", body.Token)
	w.WriteHeader(http.StatusNoContent)
}
