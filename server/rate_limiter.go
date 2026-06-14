// Package server implements rate limiting
package server

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const rateLimiterShards = 64

// limiterEntry wraps a rate.Limiter with last-access tracking for cleanup.
type limiterEntry struct {
	limiter    *rate.Limiter
	lastAccess int64 // unix seconds – updated atomically via shard lock
}

// rateShard is one bucket of the sharded limiter map.
type rateShard struct {
	mu       sync.Mutex
	limiters map[string]*limiterEntry
}

// RateLimiter provides per-client rate limiting with sharded locks.
type RateLimiter struct {
	shards [rateLimiterShards]rateShard
	rate   int // requests per minute
}

// NewRateLimiter creates a new rate limiter
func NewRateLimiter(requestsPerMinute int) *RateLimiter {
	rl := &RateLimiter{
		rate: requestsPerMinute,
	}
	for i := range rl.shards {
		rl.shards[i].limiters = make(map[string]*limiterEntry)
	}
	return rl
}

// shard returns the shard for a given client ID.
func (rl *RateLimiter) shard(clientID string) *rateShard {
	h := uint32(2166136261)
	for i := 0; i < len(clientID); i++ {
		h ^= uint32(clientID[i])
		h *= 16777619
	}
	return &rl.shards[h%rateLimiterShards]
}

// Allow checks if a request from the given client is allowed
func (rl *RateLimiter) Allow(clientID string) bool {
	sh := rl.shard(clientID)
	now := time.Now().Unix()

	sh.mu.Lock()
	entry, ok := sh.limiters[clientID]
	if !ok {
		entry = &limiterEntry{
			limiter: rate.NewLimiter(rate.Limit(float64(rl.rate)/60.0), rl.rate),
		}
		sh.limiters[clientID] = entry
	}
	entry.lastAccess = now
	sh.mu.Unlock()

	return entry.limiter.Allow()
}

// Cleanup removes limiters that have not been accessed for the given max age.
func (rl *RateLimiter) Cleanup() {
	cutoff := time.Now().Unix() - 300 // 5 minute idle threshold

	for i := range rl.shards {
		sh := &rl.shards[i]
		sh.mu.Lock()
		for id, entry := range sh.limiters {
			if entry.lastAccess < cutoff {
				delete(sh.limiters, id)
			}
		}
		sh.mu.Unlock()
	}
}

// StartCleanup starts a background cleanup routine that stops when ctx is cancelled
func (rl *RateLimiter) StartCleanup(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				rl.Cleanup()
			case <-ctx.Done():
				return
			}
		}
	}()
}
