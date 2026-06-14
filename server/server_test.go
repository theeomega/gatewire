package server

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gatewire/protocol"
)

func TestCleanupClientSessionReleasesTCPPortsAndReadyConns(t *testing.T) {
	cfg := DefaultConfig()
	cfg.TCPPortMin = 20000
	cfg.TCPPortMax = 20000
	s := NewServer(cfg)

	if _, err := s.portAllocator.AllocateSpecific(20000); err != nil {
		t.Fatalf("allocate test port: %v", err)
	}

	session := NewClientSession("sess_test", "token", nil)
	tunnel := &Tunnel{
		ID:         "tun_test",
		Type:       "tcp",
		PublicPort: 20000,
		ClientID:   session.ID,
	}
	session.AddTunnel(tunnel)
	s.registry.AddClient(session)
	s.registry.RegisterTCPTunnel(20000, tunnel.ID, session.ID)

	serverSide, clientSide := net.Pipe()
	defer clientSide.Close()
	pool := s.getOrCreateReadyPool(session.ID)
	pool <- &readyConn{conn: serverSide}

	s.cleanupClientSession(session)

	if got := s.portAllocator.AllocatedCount(); got != 0 {
		t.Fatalf("allocated ports after cleanup = %d, want 0", got)
	}
	if _, err := s.portAllocator.AllocateSpecific(20000); err != nil {
		t.Fatalf("port was not reusable after cleanup: %v", err)
	}
	if _, ok := s.registry.GetTunnelByPort(20000); ok {
		t.Fatalf("tcp registry mapping still exists after cleanup")
	}
	if _, ok := s.readyConns.Load(session.ID); ok {
		t.Fatalf("ready connection pool still exists after cleanup")
	}

	done := make(chan struct{})
	go func() {
		_, _ = clientSide.Read(make([]byte, 1))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("ready connection was not closed")
	}
}

func TestStartCreatesHTTPSListenerWithGeneratedCertificate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ControlAddr = "127.0.0.1:0"
	cfg.DataAddr = "127.0.0.1:0"
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.HTTPSAddr = "127.0.0.1:0"
	cfg.Domain = "localhost"

	s := NewServer(cfg)
	if err := s.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer s.Stop()

	if s.httpsListener == nil {
		t.Fatalf("https listener was not started")
	}

	conn, err := tls.Dial("tcp", s.httpsListener.Addr().String(), &tls.Config{
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("dial generated https listener: %v", err)
	}
	conn.Close()
}

func TestCreateHTTPSTunnelRequiresHTTPSListener(t *testing.T) {
	cfg := DefaultConfig()
	cfg.HTTPSAddr = ""
	s := NewServer(cfg)
	session := NewClientSession("sess_test", "token", nil)

	_, err := s.createHTTPTunnel(session, &protocol.CreateTunnelRequest{
		Type:      protocol.TunnelTypeHTTPS,
		LocalHost: "localhost",
		LocalPort: 8080,
	}, true)
	if err == nil {
		t.Fatalf("expected error when https listener is disabled")
	}
}

func TestCreateHTTPSTunnelReturnsHTTPSURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Domain = "tunnel.example.com"
	cfg.HTTPSAddr = ":8443"
	s := NewServer(cfg)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("create test listener: %v", err)
	}
	defer listener.Close()
	s.httpsListener = listener

	session := NewClientSession("sess_test", "token", nil)
	tunnel, err := s.createHTTPTunnel(session, &protocol.CreateTunnelRequest{
		Type:               protocol.TunnelTypeHTTPS,
		LocalHost:          "localhost",
		LocalPort:          8080,
		RequestedSubdomain: "app",
	}, true)
	if err != nil {
		t.Fatalf("create https tunnel: %v", err)
	}
	if tunnel.PublicURL != "https://app.tunnel.example.com:8443" {
		t.Fatalf("public URL = %q", tunnel.PublicURL)
	}
	if tunnel.Type != protocol.TunnelTypeHTTPS {
		t.Fatalf("tunnel type = %q", tunnel.Type)
	}
}

func TestStatsReporterSendsAPIKey(t *testing.T) {
	gotKey := make(chan string, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tunnel/start" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		_, _ = io.ReadAll(r.Body)
		gotKey <- r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	reporter := NewStatsReporter(ts.URL, "secret")
	reporter.ReportTunnelStart("tun_test", "token", "tcp", "", "", 8080)

	select {
	case key := <-gotKey:
		if key != "secret" {
			t.Fatalf("X-API-Key = %q, want %q", key, "secret")
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for stats report")
	}
}
