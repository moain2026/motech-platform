// Package middleware holds small, dependency-free HTTP middlewares for the
// Motech backend. Keeping them in-house avoids extra modules and keeps the
// system portable (no behaviour tied to a third-party limiter).
package middleware

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// rateLimiter is a tiny fixed-window per-key limiter. It is intentionally simple
// (good enough to stop brute-force / scripted abuse) and self-cleaning so it
// can't grow unbounded.
type rateLimiter struct {
	mu       sync.Mutex
	hits     map[string][]time.Time
	limit    int
	window   time.Duration
	lastSweep time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		hits:      make(map[string][]time.Time),
		limit:     limit,
		window:    window,
		lastSweep: time.Now(),
	}
}

// allow reports whether key may proceed, and how long until it can retry if not.
func (rl *rateLimiter) allow(key string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-rl.window)

	// Opportunistic sweep of stale keys (cheap, bounds memory).
	if now.Sub(rl.lastSweep) > rl.window {
		for k, ts := range rl.hits {
			if len(ts) == 0 || ts[len(ts)-1].Before(cutoff) {
				delete(rl.hits, k)
			}
		}
		rl.lastSweep = now
	}

	// Drop timestamps older than the window for this key.
	kept := rl.hits[key][:0]
	for _, t := range rl.hits[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	rl.hits[key] = kept

	if len(kept) >= rl.limit {
		retry := kept[0].Add(rl.window).Sub(now)
		if retry < 0 {
			retry = 0
		}
		return false, retry
	}
	rl.hits[key] = append(rl.hits[key], now)
	return true, 0
}

// clientIP extracts the best-effort client IP, honouring a single X-Forwarded-For
// hop (we sit behind Caddy/Cloudflare, so the immediate proxy is trusted).
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		// take the FIRST address (original client) — Caddy/Cloudflare prepend it
		for i := 0; i < len(xff); i++ {
			if xff[i] == ',' {
				return trimSpace(xff[:i])
			}
		}
		return trimSpace(xff)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

// RateLimitByIP returns a middleware that limits requests per client IP to
// `limit` per `window`. On exceed it returns 429 with a Retry-After header.
// Used to protect the login endpoint from brute-force attempts.
func RateLimitByIP(limit int, window time.Duration) func(http.Handler) http.Handler {
	rl := newRateLimiter(limit, window)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ok, retry := rl.allow(clientIP(r))
			if !ok {
				w.Header().Set("Retry-After", itoa(int(retry.Seconds())+1))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"محاولات كثيرة جداً — حاول بعد قليل"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
