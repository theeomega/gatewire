// Package server implements stats reporting
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// TunnelStats tracks stats for a single tunnel
type TunnelStats struct {
	TunnelID  string
	Token     string
	Type      string
	Subdomain string
	PublicURL string
	LocalPort int
	BytesIn   int64
	BytesOut  int64
	Requests  int64
	StartedAt time.Time
}

// AddBytesIn adds to the bytes in counter
func (ts *TunnelStats) AddBytesIn(n int64) {
	atomic.AddInt64(&ts.BytesIn, n)
}

// AddBytesOut adds to the bytes out counter
func (ts *TunnelStats) AddBytesOut(n int64) {
	atomic.AddInt64(&ts.BytesOut, n)
}

// AddRequest increments the request counter
func (ts *TunnelStats) AddRequest() {
	atomic.AddInt64(&ts.Requests, 1)
}

// StatsReporter reports stats to the dashboard
type StatsReporter struct {
	dashboardURL string
	apiKey       string
	client       *http.Client
	tunnels      map[string]*TunnelStats
	mu           sync.RWMutex
	enabled      bool
	sem          chan struct{} // bounds concurrent async HTTP goroutines
}

// NewStatsReporter creates a new stats reporter
func NewStatsReporter(dashboardURL, apiKey string) *StatsReporter {
	if dashboardURL == "" {
		return &StatsReporter{
			enabled: false,
			tunnels: make(map[string]*TunnelStats),
		}
	}
	return &StatsReporter{
		dashboardURL: dashboardURL,
		apiKey:       apiKey,
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 50,
				IdleConnTimeout:     90 * time.Second,
				DisableKeepAlives:   false,
				DialContext: (&net.Dialer{
					Timeout:   5 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
			},
		},
		tunnels: make(map[string]*TunnelStats),
		enabled: true,
		sem:     make(chan struct{}, 64), // max 64 concurrent async reports
	}
}

func (sr *StatsReporter) postJSON(path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, sr.dashboardURL+path, bytes.NewBuffer(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if sr.apiKey != "" {
		req.Header.Set("X-API-Key", sr.apiKey)
	}
	return sr.client.Do(req)
}

// ReportTunnelStart reports a tunnel start event
func (sr *StatsReporter) ReportTunnelStart(tunnelID, token, tunnelType, subdomain, publicURL string, localPort int) *TunnelStats {
	stats := &TunnelStats{
		TunnelID:  tunnelID,
		Token:     token,
		Type:      tunnelType,
		Subdomain: subdomain,
		PublicURL: publicURL,
		LocalPort: localPort,
		StartedAt: time.Now(),
	}

	sr.mu.Lock()
	sr.tunnels[tunnelID] = stats
	sr.mu.Unlock()

	if !sr.enabled {
		return stats
	}

	// Report to dashboard asynchronously (bounded)
	select {
	case sr.sem <- struct{}{}:
		go func() {
			defer func() { <-sr.sem }()
			data := map[string]interface{}{
				"token":       token,
				"tunnel_type": tunnelType,
				"tunnel_id":   tunnelID,
				"subdomain":   subdomain,
				"local_port":  localPort,
				"public_url":  publicURL,
			}
			body, _ := json.Marshal(data)

			resp, err := sr.postJSON("/api/tunnel/start", body)
			if err != nil {
				log.Printf("[Stats] Failed to report tunnel start: %v", err)
				return
			}
			resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				log.Printf("[Stats] Dashboard returned status %d for tunnel start", resp.StatusCode)
			}
		}()
	default:
		log.Printf("[Stats] Stats reporter busy, dropping tunnel start report for %s", tunnelID)
	}

	return stats
}

// ReportTunnelEnd reports a tunnel end event
func (sr *StatsReporter) ReportTunnelEnd(tunnelID string) {
	sr.mu.Lock()
	stats, ok := sr.tunnels[tunnelID]
	if ok {
		delete(sr.tunnels, tunnelID)
	}
	sr.mu.Unlock()

	if !ok || !sr.enabled {
		return
	}

	// Report to dashboard asynchronously (bounded)
	select {
	case sr.sem <- struct{}{}:
		go func() {
			defer func() { <-sr.sem }()
			data := map[string]interface{}{
				"tunnel_id": tunnelID,
				"bytes_in":  atomic.LoadInt64(&stats.BytesIn),
				"bytes_out": atomic.LoadInt64(&stats.BytesOut),
				"requests":  atomic.LoadInt64(&stats.Requests),
			}
			body, _ := json.Marshal(data)

			resp, err := sr.postJSON("/api/tunnel/end", body)
			if err != nil {
				log.Printf("[Stats] Failed to report tunnel end: %v", err)
				return
			}
			resp.Body.Close()
		}()
	default:
		log.Printf("[Stats] Stats reporter busy, dropping tunnel end report for %s", tunnelID)
	}
}

// GetStats returns stats for a tunnel
func (sr *StatsReporter) GetStats(tunnelID string) *TunnelStats {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return sr.tunnels[tunnelID]
}

// StartPeriodicReporting starts a goroutine that periodically reports stats.
// The goroutine stops when the provided context is cancelled.
func (sr *StatsReporter) StartPeriodicReporting(ctx context.Context, interval time.Duration) {
	if !sr.enabled {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				sr.reportAllStats()
			case <-ctx.Done():
				return
			}
		}
	}()
}

// batchStatsEntry represents one tunnel's stats in a batch report
type batchStatsEntry struct {
	TunnelID string `json:"tunnel_id"`
	BytesIn  int64  `json:"bytes_in"`
	BytesOut int64  `json:"bytes_out"`
	Requests int64  `json:"requests"`
}

// reportAllStats reports current stats for all active tunnels in a single batch
func (sr *StatsReporter) reportAllStats() {
	sr.mu.RLock()
	batch := make([]batchStatsEntry, 0, len(sr.tunnels))
	for _, stats := range sr.tunnels {
		batch = append(batch, batchStatsEntry{
			TunnelID: stats.TunnelID,
			BytesIn:  atomic.LoadInt64(&stats.BytesIn),
			BytesOut: atomic.LoadInt64(&stats.BytesOut),
			Requests: atomic.LoadInt64(&stats.Requests),
		})
	}
	sr.mu.RUnlock()

	if len(batch) == 0 {
		return
	}

	// Send stats in batches of 500 to avoid huge payloads
	const batchSize = 500
	for i := 0; i < len(batch); i += batchSize {
		end := i + batchSize
		if end > len(batch) {
			end = len(batch)
		}
		chunk := batch[i:end]

		body, err := json.Marshal(chunk)
		if err != nil {
			continue
		}

		resp, err := sr.postJSON("/api/tunnel/stats-batch", body)
		if err != nil {
			log.Printf("[Stats] Batch report failed: %v", err)
			// Fall back to individual reports for this chunk
			for _, entry := range chunk {
				singleBody, _ := json.Marshal(map[string]interface{}{
					"tunnel_id": entry.TunnelID,
					"bytes_in":  entry.BytesIn,
					"bytes_out": entry.BytesOut,
					"requests":  entry.Requests,
				})
				r, e := sr.postJSON("/api/tunnel/stats", singleBody)
				if e == nil {
					r.Body.Close()
				}
			}
			continue
		}
		resp.Body.Close()
	}
}
