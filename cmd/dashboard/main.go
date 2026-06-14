// Main entry point for gatewire dashboard
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"gatewire/dashboard"
)

func main() {
	addr := flag.String("addr", ":3000", "Dashboard listen address")
	dbPath := flag.String("db", "gatewire.db", "SQLite database path")
	apiKey := flag.String("api-key", "", "Shared secret for internal API endpoints (tunnel server <-> dashboard)")
	tunnelMgmtURL := flag.String("tunnel-mgmt-url", "", "Tunnel server management URL for push revocation (e.g. http://localhost:4445)")
	tunnelAPIKey := flag.String("tunnel-api-key", "", "API key sent to tunnel server management endpoint (defaults to --api-key value)")
	flag.Parse()

	// Initialize database
	db, err := dashboard.NewDatabase(*dbPath)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer db.Close()

	// Cleanup stale tunnels from previous sessions
	cleaned, err := db.CleanupStaleTunnels()
	if err != nil {
		log.Printf("Warning: Failed to cleanup stale tunnels: %v", err)
	} else if cleaned > 0 {
		log.Printf("Cleaned up %d stale tunnels from previous session", cleaned)
	}

	// Create dashboard handler
	var opts []func(*dashboard.Server)
	if *apiKey != "" {
		opts = append(opts, dashboard.WithAPIKey(*apiKey))
		log.Printf("Internal API endpoints protected with API key")
	} else {
		log.Println("Warning: No --api-key set. Internal API endpoints only accept loopback callers.")
	}
	if *tunnelMgmtURL != "" {
		tKey := *tunnelAPIKey
		if tKey == "" {
			tKey = *apiKey // reuse same key by default
		}
		opts = append(opts, dashboard.WithTunnelServer(*tunnelMgmtURL, tKey))
		log.Printf("Push token revocation enabled -> %s", *tunnelMgmtURL)
	}
	handler := dashboard.NewServer(db, opts...)

	// Configure HTTP server with production-grade timeouts
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	log.Printf("Dashboard starting on http://localhost%s", *addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}
