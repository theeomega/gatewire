// Package client implements the tunnel client
package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"gatewire/protocol"
)

// preWarmPoolSize is the number of pre-established idle data connections
// the client maintains so the server can assign them instantly on inbound requests.
const preWarmPoolSize = 8

// setNoDelay disables Nagle's algorithm on a TCP connection.
// Without it, small writes (HTTP headers, framing) may be delayed up to 40 ms.
func setNoDelay(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetNoDelay(true)
	}
}

// TunnelInfo holds information about an active tunnel
type TunnelInfo struct {
	ID         string
	Type       string
	LocalHost  string
	LocalPort  int
	PublicURL  string
	PublicPort int
}

// RequestInfo holds information about an HTTP request
type RequestInfo struct {
	TunnelID   string
	Method     string
	Path       string
	StatusCode int
	Duration   time.Duration
	Timestamp  time.Time
}

// Client is the tunnel client
type Client struct {
	config    *Config
	transport *protocol.Transport
	clientID  string // user identity (email) — shown in UI
	sessionID string // unique per-connection — used for pre-warm pool keying

	tunnels map[string]*TunnelInfo
	mu      sync.RWMutex

	// Channel-based tunnel creation: pending requests wait on a channel
	pendingTunnels map[string]chan *TunnelInfo // key = "type:localPort"
	pendingMu      sync.Mutex

	connected bool
	connMu    sync.RWMutex

	// Reusable buffer pool for connection bridging
	bufPool sync.Pool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Callbacks
	OnConnect    func()
	OnDisconnect func(error)
	OnTunnel     func(*TunnelInfo)
	OnRequest    func(*RequestInfo)
}

// Config holds client configuration
type Config struct {
	ServerAddr    string        // Control server address
	DataAddr      string        // Data server address
	Token         string        // Authentication token
	UseTLS        bool          // Use TLS for control connection
	TLSSkipVerify bool          // Skip TLS certificate verification
	Reconnect     bool          // Auto-reconnect on disconnect
	ReconnectMin  time.Duration // Minimum reconnect delay
	ReconnectMax  time.Duration // Maximum reconnect delay
	Quiet         bool          // Suppress verbose logging
}

// DefaultConfig returns a default client configuration
func DefaultConfig() *Config {
	return &Config{
		ServerAddr:    "localhost:4443",
		DataAddr:      "localhost:4444",
		Token:         "",
		UseTLS:        false,
		TLSSkipVerify: true,
		Reconnect:     true,
		ReconnectMin:  1 * time.Second,
		ReconnectMax:  60 * time.Second,
		Quiet:         false,
	}
}

// logf logs a message if not in quiet mode
func (c *Client) logf(format string, args ...interface{}) {
	if !c.config.Quiet {
		log.Printf(format, args...)
	}
}

// NewClient creates a new tunnel client
func NewClient(config *Config) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{
		config:         config,
		tunnels:        make(map[string]*TunnelInfo),
		pendingTunnels: make(map[string]chan *TunnelInfo),
		bufPool: sync.Pool{
			New: func() interface{} {
				buf := make([]byte, 64*1024)
				return &buf
			},
		},
		ctx:    ctx,
		cancel: cancel,
	}
}

// Connect connects to the tunnel server
func (c *Client) Connect() error {
	var conn net.Conn
	var err error

	if c.config.UseTLS {
		tlsConfig := &tls.Config{
			InsecureSkipVerify: c.config.TLSSkipVerify,
		}
		conn, err = tls.Dial("tcp", c.config.ServerAddr, tlsConfig)
	} else {
		conn, err = net.Dial("tcp", c.config.ServerAddr)
	}

	if err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}
	setNoDelay(conn)

	c.transport = protocol.NewTransport(conn)

	// Send auth request
	err = c.transport.SendMessage(protocol.MsgTypeAuth, protocol.AuthRequest{
		Token:         c.config.Token,
		ClientVersion: "1.0.0",
	})
	if err != nil {
		conn.Close()
		return fmt.Errorf("failed to send auth: %w", err)
	}

	// Wait for auth response
	msg, err := c.transport.Receive()
	if err != nil {
		conn.Close()
		return fmt.Errorf("failed to receive auth response: %w", err)
	}

	switch msg.Type {
	case protocol.MsgTypeAuthOK:
		var resp protocol.AuthOKResponse
		if err := msg.ParsePayload(&resp); err != nil {
			conn.Close()
			return fmt.Errorf("failed to parse auth response: %w", err)
		}
		c.clientID = resp.ClientID
		if resp.SessionID != "" {
			c.sessionID = resp.SessionID
		} else {
			c.sessionID = resp.ClientID // fallback for older servers
		}
		c.logf("[Client] Authenticated as %s (session: %s)", c.clientID, c.sessionID)

	case protocol.MsgTypeAuthError:
		var resp protocol.AuthErrorResponse
		msg.ParsePayload(&resp)
		conn.Close()
		return fmt.Errorf("authentication failed: %s", resp.Error)

	default:
		conn.Close()
		return fmt.Errorf("unexpected response type: %s", msg.Type)
	}

	c.connMu.Lock()
	c.connected = true
	c.connMu.Unlock()

	// Start message handler
	c.wg.Add(1)
	go c.handleMessages()

	// Start heartbeat
	c.wg.Add(1)
	go c.heartbeat()

	// Start pre-warm pool to keep idle data connections ready on the server
	c.wg.Add(1)
	go c.maintainPreWarmPool()

	if c.OnConnect != nil {
		c.OnConnect()
	}

	return nil
}

// ConnectWithRetry connects with automatic retry
func (c *Client) ConnectWithRetry() error {
	delay := c.config.ReconnectMin

	for {
		err := c.Connect()
		if err == nil {
			return nil
		}

		c.logf("[Client] Connection failed: %v, retrying in %v", err, delay)

		select {
		case <-time.After(delay):
			// Exponential backoff
			delay = delay * 2
			if delay > c.config.ReconnectMax {
				delay = c.config.ReconnectMax
			}
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
	}
}

// Disconnect disconnects from the server
func (c *Client) Disconnect() {
	c.cancel()
	if c.transport != nil {
		c.transport.Close()
	}
	c.wg.Wait()
}

// IsConnected returns true if connected
func (c *Client) IsConnected() bool {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.connected
}

// ClientID returns the authenticated client ID
func (c *Client) ClientID() string {
	return c.clientID
}

// CreateTCPTunnel creates a TCP tunnel
func (c *Client) CreateTCPTunnel(localPort int, remotePort int) (*TunnelInfo, error) {
	return c.createTunnel(protocol.TunnelTypeTCP, "localhost", localPort, "", remotePort)
}

// CreateHTTPTunnel creates an HTTP tunnel
func (c *Client) CreateHTTPTunnel(localPort int, subdomain string) (*TunnelInfo, error) {
	return c.createTunnel(protocol.TunnelTypeHTTP, "localhost", localPort, subdomain, 0)
}

// CreateHTTPSTunnel creates an HTTPS tunnel
func (c *Client) CreateHTTPSTunnel(localPort int, subdomain string) (*TunnelInfo, error) {
	return c.createTunnel(protocol.TunnelTypeHTTPS, "localhost", localPort, subdomain, 0)
}

// createTunnel creates a tunnel of the specified type
func (c *Client) createTunnel(tunnelType, localHost string, localPort int, subdomain string, remotePort int) (*TunnelInfo, error) {
	if !c.IsConnected() {
		return nil, fmt.Errorf("not connected")
	}

	req := protocol.CreateTunnelRequest{
		Type:               tunnelType,
		LocalHost:          localHost,
		LocalPort:          localPort,
		RequestedSubdomain: subdomain,
		RequestedPort:      remotePort,
	}

	// Register a pending channel BEFORE sending, so the message handler can deliver to it
	key := fmt.Sprintf("%s:%d", tunnelType, localPort)
	ch := make(chan *TunnelInfo, 1)
	c.pendingMu.Lock()
	c.pendingTunnels[key] = ch
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingTunnels, key)
		c.pendingMu.Unlock()
	}()

	err := c.transport.SendMessage(protocol.MsgTypeCreateTunnel, req)
	if err != nil {
		return nil, fmt.Errorf("failed to send tunnel request: %w", err)
	}

	// Wait for the message handler to deliver via channel
	select {
	case tunnel := <-ch:
		if tunnel == nil {
			return nil, fmt.Errorf("tunnel creation failed")
		}
		return tunnel, nil
	case <-time.After(30 * time.Second):
		return nil, fmt.Errorf("timeout waiting for tunnel creation")
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
}

// GetTunnels returns all active tunnels
func (c *Client) GetTunnels() []*TunnelInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()

	tunnels := make([]*TunnelInfo, 0, len(c.tunnels))
	for _, t := range c.tunnels {
		tunnels = append(tunnels, t)
	}
	return tunnels
}

// handleMessages handles incoming messages from the server
func (c *Client) handleMessages() {
	defer c.wg.Done()
	defer func() {
		c.connMu.Lock()
		c.connected = false
		c.connMu.Unlock()
	}()

	for {
		msg, err := c.transport.Receive()
		if err != nil {
			if err != io.EOF {
				c.logf("[Client] Receive error: %v", err)
			}
			if c.OnDisconnect != nil {
				c.OnDisconnect(err)
			}

			// Auto-reconnect
			if c.config.Reconnect {
				go c.reconnect()
			}
			return
		}

		switch msg.Type {
		case protocol.MsgTypeTunnelOK:
			c.handleTunnelOK(msg)

		case protocol.MsgTypeTunnelError:
			c.handleTunnelError(msg)

		case protocol.MsgTypeIncoming:
			c.handleIncoming(msg)

		case protocol.MsgTypePong:
			// Heartbeat acknowledged

		case protocol.MsgTypeError:
			var resp protocol.ErrorResponse
			msg.ParsePayload(&resp)
			c.logf("[Client] Server error: %s", resp.Error)

		default:
			c.logf("[Client] Unknown message type: %s", msg.Type)
		}
	}
}

// handleTunnelOK handles tunnel creation success
func (c *Client) handleTunnelOK(msg *protocol.Message) {
	var resp protocol.TunnelOKResponse
	if err := msg.ParsePayload(&resp); err != nil {
		c.logf("[Client] Failed to parse tunnel OK: %v", err)
		return
	}

	tunnel := &TunnelInfo{
		ID:         resp.TunnelID,
		Type:       resp.Type,
		LocalHost:  resp.LocalHost,
		LocalPort:  resp.LocalPort,
		PublicURL:  resp.PublicURL,
		PublicPort: resp.PublicPort,
	}

	c.mu.Lock()
	c.tunnels[resp.TunnelID] = tunnel
	c.mu.Unlock()

	c.logf("[Client] Tunnel created: %s (type: %s)", resp.TunnelID, resp.Type)
	if resp.PublicURL != "" {
		c.logf("[Client] Public URL: %s", resp.PublicURL)
	}
	if resp.PublicPort > 0 {
		c.logf("[Client] Public port: %d", resp.PublicPort)
	}

	// Deliver to pending channel if waiting
	key := fmt.Sprintf("%s:%d", resp.Type, resp.LocalPort)
	c.pendingMu.Lock()
	if ch, ok := c.pendingTunnels[key]; ok {
		select {
		case ch <- tunnel:
		default:
		}
	}
	c.pendingMu.Unlock()

	if c.OnTunnel != nil {
		c.OnTunnel(tunnel)
	}
}

// handleTunnelError handles tunnel creation failure
func (c *Client) handleTunnelError(msg *protocol.Message) {
	var resp protocol.TunnelErrorResponse
	if err := msg.ParsePayload(&resp); err != nil {
		return
	}
	c.logf("[Client] Tunnel error: %s", resp.Error)

	// Deliver nil to the pending channel so createTunnel returns immediately
	if resp.Type != "" {
		key := fmt.Sprintf("%s:%d", resp.Type, resp.LocalPort)
		c.pendingMu.Lock()
		if ch, ok := c.pendingTunnels[key]; ok {
			select {
			case ch <- nil:
			default:
			}
		}
		c.pendingMu.Unlock()
	}
}

// handleIncoming handles incoming connection notification
func (c *Client) handleIncoming(msg *protocol.Message) {
	var incoming protocol.IncomingConnection
	if err := msg.ParsePayload(&incoming); err != nil {
		c.logf("[Client] Failed to parse incoming: %v", err)
		return
	}

	c.logf("[Client] Incoming connection: tunnel=%s, conn=%s, from=%s",
		incoming.TunnelID, incoming.ConnID, incoming.RemoteAddr)

	// Get tunnel info
	c.mu.RLock()
	tunnel, ok := c.tunnels[incoming.TunnelID]
	c.mu.RUnlock()

	if !ok {
		c.logf("[Client] Unknown tunnel: %s", incoming.TunnelID)
		return
	}

	// Handle the connection in a goroutine
	go c.handleIncomingConnection(tunnel, incoming.ConnID)
}

// handleIncomingConnection handles an incoming connection
func (c *Client) handleIncomingConnection(tunnel *TunnelInfo, connID string) {
	startTime := time.Now()

	// Connect to server data port FIRST (so we can send error response if local fails)
	c.logf("[Client] Connecting to data port: %s", c.config.DataAddr)
	dataConn, err := net.DialTimeout("tcp", c.config.DataAddr, 10*time.Second)
	if err != nil {
		// Always log data-port failures — this is the #1 cause of tunnel timeouts
		log.Printf("[Client] CRITICAL: failed to connect to data port %s: %v", c.config.DataAddr, err)
		return
	}
	defer dataConn.Close()
	setNoDelay(dataConn)

	// Send DATA_DIAL to identify this connection
	transport := protocol.NewTransport(dataConn)
	err = transport.SendMessage(protocol.MsgTypeDataDial, protocol.DataDialRequest{
		ConnID: connID,
	})
	if err != nil {
		log.Printf("[Client] CRITICAL: failed to send DATA_DIAL: %v", err)
		return
	}

	// Connect to local service
	localAddr := fmt.Sprintf("%s:%d", tunnel.LocalHost, tunnel.LocalPort)
	localConn, err := net.DialTimeout("tcp", localAddr, 10*time.Second)
	if err != nil {
		c.logf("[Client] Failed to connect to local service %s: %v", localAddr, err)
		// Only send HTTP error for HTTP/HTTPS tunnels, not TCP
		if tunnel.Type == protocol.TunnelTypeHTTP || tunnel.Type == protocol.TunnelTypeHTTPS {
			dataConn.Write([]byte(fmt.Sprintf("HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\n\r\nFailed to connect to local service: %v", err)))
		}
		return
	}
	defer localConn.Close()
	setNoDelay(localConn)

	// For HTTP/HTTPS tunnels, wrap to capture request info
	if (tunnel.Type == protocol.TunnelTypeHTTP || tunnel.Type == protocol.TunnelTypeHTTPS) && c.OnRequest != nil {
		c.bridgeHTTPConnections(tunnel, localConn, dataConn, startTime)
	} else {
		// Bridge the connections directly for TCP
		c.bridgeConnections(localConn, dataConn)
	}
}

// bridgeConnections bridges two connections using pooled buffers
func (c *Client) bridgeConnections(local, remote net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)

	copyFn := func(dst, src net.Conn) {
		defer wg.Done()
		bufp := c.bufPool.Get().(*[]byte)
		buf := *bufp
		io.CopyBuffer(dst, src, buf)
		c.bufPool.Put(bufp)
		if tcpConn, ok := dst.(*net.TCPConn); ok {
			tcpConn.CloseWrite()
		}
	}

	go copyFn(local, remote)
	go copyFn(remote, local)

	wg.Wait()
}

// bridgeHTTPConnections bridges connections for HTTP tunnels with request logging
func (c *Client) bridgeHTTPConnections(tunnel *TunnelInfo, local, remote net.Conn, startTime time.Time) {
	var wg sync.WaitGroup
	wg.Add(2)

	// Buffer to capture the request line
	var reqMethod, reqPath string
	var statusCode int

	// Copy from remote (incoming request) to local, capturing HTTP request line
	go func() {
		defer wg.Done()
		
		reader := bufio.NewReader(remote)
		
		// Read and parse request line
		reqLine, err := reader.ReadString('\n')
		if err == nil {
			// Parse: "GET /path HTTP/1.1"
			parts := bytes.Fields([]byte(reqLine))
			if len(parts) >= 2 {
				reqMethod = string(parts[0])
				reqPath = string(parts[1])
			}
		}
		
		// Write request line to local
		local.Write([]byte(reqLine))
		
		// Copy rest of request
		io.Copy(local, reader)
		if tcpConn, ok := local.(*net.TCPConn); ok {
			tcpConn.CloseWrite()
		}
	}()

	// Copy from local (response) to remote, capturing status code via streaming
	go func() {
		defer wg.Done()
		
		reader := bufio.NewReader(local)
		
		// Read and parse only the status line (e.g. "HTTP/1.1 200 OK\r\n")
		statusLine, err := reader.ReadString('\n')
		if err == nil {
			// Extract status code from "HTTP/1.1 200 OK"
			parts := bytes.Fields([]byte(statusLine))
			if len(parts) >= 2 {
				if code := 0; len(parts[1]) == 3 {
					for _, b := range parts[1] {
						code = code*10 + int(b-'0')
					}
					statusCode = code
				}
			}
			// Write status line to remote immediately
			remote.Write([]byte(statusLine))
		}

		// Stream the rest of the response (headers + body) directly — no buffering
		io.Copy(remote, reader)

		if tcpConn, ok := remote.(*net.TCPConn); ok {
			tcpConn.CloseWrite()
		}
		
		// Report the request
		if c.OnRequest != nil && reqMethod != "" {
			c.OnRequest(&RequestInfo{
				TunnelID:   tunnel.ID,
				Method:     reqMethod,
				Path:       reqPath,
				StatusCode: statusCode,
				Duration:   time.Since(startTime),
				Timestamp:  time.Now(),
			})
		}
	}()

	wg.Wait()
}

// heartbeat sends periodic heartbeats
func (c *Client) heartbeat() {
	defer c.wg.Done()

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if c.IsConnected() {
				c.transport.SendMessage(protocol.MsgTypeHeartbeat, protocol.HeartbeatRequest{
					Timestamp: time.Now().UnixMilli(),
				})
			}
		case <-c.ctx.Done():
			return
		}
	}
}

// maintainPreWarmPool keeps preWarmPoolSize idle data connections parked on the server.
// When the server assigns one to an inbound request, this replenishes it immediately.
func (c *Client) maintainPreWarmPool() {
	defer c.wg.Done()

	// Semaphore tracks how many pre-warm slots are currently occupied.
	// We fill all slots immediately; each slot is freed when preWarmConn() returns,
	// at which point a new one is launched.
	sem := make(chan struct{}, preWarmPoolSize)

	for {
		select {
		case <-c.ctx.Done():
			return
		case sem <- struct{}{}:
			// Grab a slot and launch a pre-warm goroutine.
			go func() {
				defer func() { <-sem }()
				c.preWarmConn()
			}()
		}
	}
}

// preWarmConn dials the data port, registers as pre-warmed (DATA_READY),
// waits for the server to assign it to an inbound request (ASSIGN_CONN),
// then bridges the request to the local service.
func (c *Client) preWarmConn() {
	if !c.IsConnected() {
		time.Sleep(500 * time.Millisecond)
		return
	}

	dataConn, err := net.DialTimeout("tcp", c.config.DataAddr, 10*time.Second)
	if err != nil {
		// Backoff on dial failure to avoid tight loop
		time.Sleep(1 * time.Second)
		return
	}
	setNoDelay(dataConn)

	transport := protocol.NewTransport(dataConn)
	err = transport.SendMessage(protocol.MsgTypeDataReady, protocol.DataReadyRequest{
		ClientID: c.sessionID, // session-scoped key — matches session.ID on server
	})
	if err != nil {
		dataConn.Close()
		time.Sleep(1 * time.Second)
		return
	}

	// Park until the server assigns us to a real request (or context cancelled).
	// No read deadline — we want these to sit idle until needed.
	type result struct {
		msg *protocol.Message
		err error
	}
	resultCh := make(chan result, 1)
	go func() {
		msg, err := transport.Receive()
		resultCh <- result{msg, err}
	}()

	select {
	case <-c.ctx.Done():
		dataConn.Close()
		return
	case res := <-resultCh:
		if res.err != nil {
			dataConn.Close()
			return
		}
		if res.msg.Type != protocol.MsgTypeAssignConn {
			c.logf("[Client] Pre-warm: unexpected message %s", res.msg.Type)
			dataConn.Close()
			return
		}
		var assign protocol.AssignConnRequest
		if err := res.msg.ParsePayload(&assign); err != nil {
			c.logf("[Client] Pre-warm: parse ASSIGN_CONN: %v", err)
			dataConn.Close()
			return
		}
		c.handleAssignedConn(dataConn, transport, &assign)
	}
}

// handleAssignedConn connects to the local service and bridges it with the assigned data conn.
func (c *Client) handleAssignedConn(dataConn net.Conn, transport *protocol.Transport, assign *protocol.AssignConnRequest) {
	defer dataConn.Close()

	c.mu.RLock()
	tunnel, ok := c.tunnels[assign.TunnelID]
	c.mu.RUnlock()
	if !ok {
		c.logf("[Client] Pre-warm: unknown tunnel %s", assign.TunnelID)
		return
	}

	localAddr := fmt.Sprintf("%s:%d", tunnel.LocalHost, tunnel.LocalPort)
	localConn, err := net.DialTimeout("tcp", localAddr, 10*time.Second)
	if err != nil {
		c.logf("[Client] Pre-warm: local connect %s: %v", localAddr, err)
		if assign.Proto == protocol.TunnelTypeHTTP || assign.Proto == protocol.TunnelTypeHTTPS {
			dataConn.Write([]byte(fmt.Sprintf("HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\n\r\nLocal service unavailable: %v", err)))
		}
		return
	}
	setNoDelay(localConn)
	defer localConn.Close()

	startTime := time.Now()

	// For HTTP/HTTPS tunnels use the HTTP-aware bridge so requests are logged.
	// We must read from transport.Reader() to drain any bytes already buffered
	// by the protocol framing layer after ASSIGN_CONN was received.
	if (assign.Proto == protocol.TunnelTypeHTTP || assign.Proto == protocol.TunnelTypeHTTPS) && c.OnRequest != nil {
		c.bridgeHTTPWithReader(tunnel, localConn, dataConn, transport.Reader(), startTime)
	} else {
		c.bridgeWithReader(localConn, dataConn, transport.Reader())
	}
}

// bridgeWithReader bridges local <-> remote where remote reads come from a
// possibly-pre-buffered bufio.Reader (used after protocol framing is done).
func (c *Client) bridgeWithReader(local net.Conn, remote net.Conn, remoteReader io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)

	// remote -> local (drain bufio buffer + raw conn)
	go func() {
		defer wg.Done()
		bufp := c.bufPool.Get().(*[]byte)
		buf := *bufp
		io.CopyBuffer(local, remoteReader, buf)
		c.bufPool.Put(bufp)
		if tc, ok := local.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}()

	// local -> remote
	go func() {
		defer wg.Done()
		bufp := c.bufPool.Get().(*[]byte)
		buf := *bufp
		io.CopyBuffer(remote, local, buf)
		c.bufPool.Put(bufp)
		if tc, ok := remote.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}()

	wg.Wait()
}

// bridgeHTTPWithReader is the HTTP-aware bridge for the pre-warm pool path.
// remoteReader is transport.Reader() which may already have pre-buffered bytes.
func (c *Client) bridgeHTTPWithReader(tunnel *TunnelInfo, local, remote net.Conn, remoteReader io.Reader, startTime time.Time) {
	var wg sync.WaitGroup
	wg.Add(2)

	var reqMethod, reqPath string
	var statusCode int

	// remote -> local: capture request line then stream the rest
	go func() {
		defer wg.Done()
		// Wrap the possibly-pre-buffered reader so we can ReadString
		br := bufio.NewReader(remoteReader)
		reqLine, err := br.ReadString('\n')
		if err == nil {
			parts := bytes.Fields([]byte(reqLine))
			if len(parts) >= 2 {
				reqMethod = string(parts[0])
				reqPath = string(parts[1])
			}
		}
		local.Write([]byte(reqLine))
		io.Copy(local, br)
		if tc, ok := local.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
	}()

	// local -> remote: capture status code then stream the rest, then fire OnRequest
	go func() {
		defer wg.Done()
		br := bufio.NewReader(local)
		statusLine, err := br.ReadString('\n')
		if err == nil {
			parts := bytes.Fields([]byte(statusLine))
			if len(parts) >= 2 && len(parts[1]) == 3 {
				code := 0
				for _, b := range parts[1] {
					code = code*10 + int(b-'0')
				}
				statusCode = code
			}
			remote.Write([]byte(statusLine))
		}
		io.Copy(remote, br)
		if tc, ok := remote.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		if c.OnRequest != nil && reqMethod != "" {
			c.OnRequest(&RequestInfo{
				TunnelID:   tunnel.ID,
				Method:     reqMethod,
				Path:       reqPath,
				StatusCode: statusCode,
				Duration:   time.Since(startTime),
				Timestamp:  time.Now(),
			})
		}
	}()

	wg.Wait()
}

// reconnect attempts to reconnect to the server
func (c *Client) reconnect() {
	delay := c.config.ReconnectMin

	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		c.logf("[Client] Attempting to reconnect in %v", delay)

		// Use select to make sleep interruptible by context cancellation
		select {
		case <-time.After(delay):
		case <-c.ctx.Done():
			return
		}

		// Cancel old context to stop leaked goroutines (old heartbeat, etc.)
		// and create a new one for the new connection
		c.cancel()
		c.ctx, c.cancel = context.WithCancel(context.Background())

		err := c.Connect()
		if err == nil {
			log.Println("[Client] Reconnected successfully")

			// Re-establish tunnels
			c.mu.RLock()
			tunnels := make([]*TunnelInfo, 0, len(c.tunnels))
			for _, t := range c.tunnels {
				tunnels = append(tunnels, t)
			}
			c.mu.RUnlock()

			// Clear old tunnels
			c.mu.Lock()
			c.tunnels = make(map[string]*TunnelInfo)
			c.mu.Unlock()

			// Re-create tunnels with error handling and retry
			for _, t := range tunnels {
				var rerr error
				switch t.Type {
				case protocol.TunnelTypeTCP:
					_, rerr = c.CreateTCPTunnel(t.LocalPort, t.PublicPort)
				case protocol.TunnelTypeHTTP:
					_, rerr = c.CreateHTTPTunnel(t.LocalPort, "")
				case protocol.TunnelTypeHTTPS:
					_, rerr = c.CreateHTTPSTunnel(t.LocalPort, "")
				}
				if rerr != nil {
					log.Printf("[Client] Failed to re-create tunnel %s (type=%s, port=%d): %v",
						t.ID, t.Type, t.LocalPort, rerr)
				}
			}
			return
		}

		c.logf("[Client] Reconnect failed: %v", err)
		delay = delay * 2
		if delay > c.config.ReconnectMax {
			delay = c.config.ReconnectMax
		}
	}
}

// Wait waits for the client to disconnect
func (c *Client) Wait() {
	c.wg.Wait()
}
