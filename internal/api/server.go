package api

import (
	"context"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

const responseTimeout = 30 * time.Second

func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Addr:              net.JoinHostPort(s.Config.ListenHost, s.Config.Port),
		Handler:           NewRouter(s),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      responseTimeout,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
}

// Log the route template, never the raw URI, headers or request body.
func (s *Server) logRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		response := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(response, r)
		log.Printf("method=%q route=%q status=%d client=%s elapsed=%s", r.Method,
			chi.RouteContext(r.Context()).RoutePattern(), response.Status(),
			clientIP(r, s.Config.TrustedProxies), time.Since(start))
	})
}

func (s *Server) BeginDrain() { s.draining.Store(true) }

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.draining.Load() || s.DB == nil || s.DB.PingContext(ctx) != nil || s.draining.Load() {
		Error(w, http.StatusServiceUnavailable, "not ready")
		return
	}
	JSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
