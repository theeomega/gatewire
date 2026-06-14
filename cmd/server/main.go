// Main entry point for gatewire server
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"gatewire/server"
)

func main() {
	// Parse flags
	controlAddr := flag.String("control", ":4443", "Control listener address")
	dataAddr := flag.String("data", ":4444", "Data listener address")
	httpAddr := flag.String("http", ":8080", "HTTP listener address")
	httpsAddr := flag.String("https", ":8443", "HTTPS listener address; set empty to disable")
	domain := flag.String("domain", "localhost", "Base domain for tunnels")
	tlsCert := flag.String("tls-cert", "", "TLS certificate file for production HTTPS")
	tlsKey := flag.String("tls-key", "", "TLS key file for production HTTPS")
	tokens := flag.String("tokens", "", "Comma-separated static tokens (optional fallback)")
	dashboardURL := flag.String("dashboard-url", "", "Dashboard URL for on-demand token validation (e.g., http://localhost:3000)")
	apiKey := flag.String("api-key", "", "Shared API key for dashboard <-> server communication")
	mgmtAddr := flag.String("management", "127.0.0.1:4445", "Internal management HTTP address for push revocation")
	tcpMin := flag.Int("tcp-min", 20000, "Minimum TCP tunnel port")
	tcpMax := flag.Int("tcp-max", 40000, "Maximum TCP tunnel port")

	flag.Parse()

	// Build config
	config := server.DefaultConfig()
	config.ControlAddr = *controlAddr
	config.DataAddr = *dataAddr
	config.HTTPAddr = *httpAddr
	config.HTTPSAddr = *httpsAddr
	config.Domain = *domain
	config.TLSCertFile = *tlsCert
	config.TLSKeyFile = *tlsKey
	config.TCPPortMin = *tcpMin
	config.TCPPortMax = *tcpMax
	config.DashboardURL = *dashboardURL
	config.DashboardAPIKey = *apiKey
	config.ManagementAddr = *mgmtAddr

	// Static tokens are an optional fallback loaded once at startup.
	if *tokens != "" {
		for i, t := range strings.Split(*tokens, ",") {
			t = strings.TrimSpace(t)
			if t != "" {
				config.AddToken(t, fmt.Sprintf("client_%d", i))
			}
		}
		log.Printf("Loaded %d static token(s)", config.StaticTokenCount())
	}

	if config.StaticTokenCount() == 0 && config.DashboardURL == "" {
		log.Println("Warning: No tokens and no dashboard URL configured. All connections will be rejected.")
	}

	// Create and start server
	s := server.NewServer(config)

	log.Println("Starting gatewire server")
	log.Printf("  Control:    %s", config.ControlAddr)
	log.Printf("  Data:       %s", config.DataAddr)
	log.Printf("  HTTP:       %s", config.HTTPAddr)
	log.Printf("  HTTPS:      %s", config.HTTPSAddr)
	log.Printf("  Domain:     %s", config.Domain)
	log.Printf("  TCP ports:  %d-%d", config.TCPPortMin, config.TCPPortMax)
	if config.DashboardURL != "" {
		log.Printf("  Dashboard:  %s (on-demand token validation)", config.DashboardURL)
		log.Printf("  Management: %s (push revocation)", config.ManagementAddr)
	}

	if err := s.Start(); err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}

	// Start management HTTP server for push revocation from dashboard
	s.StartManagementServer()

	log.Println("Server started successfully")

	// Wait for shutdown signal
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	log.Println("Received shutdown signal")
	s.Stop()
}
