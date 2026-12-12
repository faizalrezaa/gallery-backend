package api

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// With ALB append mode, only the final address was supplied by our direct
// proxy. Never consult earlier entries, X-Real-IP, or arbitrary peer headers.
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	ip := peer.Addr().Unmap()
	for _, network := range trusted {
		if !network.Contains(ip) {
			continue
		}
		values := r.Header.Values("X-Forwarded-For")
		if len(values) == 0 {
			break
		}
		last := values[len(values)-1]
		last = strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:])
		if addr, err := netip.ParseAddr(last); err == nil {
			return addr.Unmap().String()
		}
		if addr, err := netip.ParseAddrPort(last); err == nil {
			return addr.Addr().Unmap().String()
		}
		break
	}
	return ip.String()
}

// Reserve an attempt before expensive password verification. PostgreSQL
// serializes concurrent updates and supplies the clock for every instance.
func (s *Server) reserveAttempt(r *http.Request, key string, window time.Duration) (int, int, error) {
	var attempts, retry int
	err := s.DB.QueryRowContext(r.Context(), `
		INSERT INTO auth_rate_limits AS l (bucket, attempts, expires_at)
		VALUES ($1, 1, now() + $2 * interval '1 second')
		ON CONFLICT (bucket) DO UPDATE SET
			attempts = CASE WHEN l.expires_at <= now() THEN 1 ELSE l.attempts + 1 END,
			expires_at = CASE WHEN l.expires_at <= now() THEN excluded.expires_at ELSE l.expires_at END
		RETURNING attempts, greatest(1, ceil(extract(epoch FROM expires_at - now())))::int`,
		key, window.Seconds()).Scan(&attempts, &retry)
	return attempts, retry, err
}

func (s *Server) allowAttempt(w http.ResponseWriter, r *http.Request, key string, max int, window time.Duration) bool {
	attempts, retry, err := s.reserveAttempt(r, key, window)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "authentication unavailable")
		return false
	}
	if attempts > max {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		Error(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return false
	}
	return true
}

func loginBucket(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return "login:" + hex.EncodeToString(sum[:])
}

// Bound cleanup work on the request path. SKIP LOCKED lets instances share
// the work without a timer, a leader, or waiting on active sessions.
func (s *Server) cleanupAuth(r *http.Request) {
	if rand.IntN(32) != 0 {
		return
	}
	_, err := s.DB.ExecContext(r.Context(), `
		DELETE FROM auth_rate_limits WHERE bucket IN (
			SELECT bucket FROM auth_rate_limits WHERE expires_at <= now()
			ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED
		);
		DELETE FROM auth_sessions WHERE id IN (
			SELECT id FROM auth_sessions WHERE expires_at <= now()
			ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED
		)`)
	if err != nil {
		log.Print("failed to clean up expired authentication state")
	}
}
