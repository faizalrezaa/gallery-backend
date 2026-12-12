package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
)

type contextKey string

const contextUserKey contextKey = "user"

// ContextUser holds the authenticated user's claims extracted from the JWT.
type ContextUser struct {
	SessionID    string
	UserID       string
	TokenVersion int
}

func jsonError(w http.ResponseWriter, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// RequireAuth is an HTTP middleware that validates a Bearer JWT in the
// Authorization header and stores the claims in the request context.
func RequireAuth(svc *JWTService, db *sql.DB) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				jsonError(w, "missing authorization header", http.StatusUnauthorized)
				return
			}

			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				jsonError(w, "invalid authorization header format", http.StatusUnauthorized)
				return
			}

			claims, err := svc.ValidateAccessToken(parts[1])
			if err != nil {
				jsonError(w, "invalid or expired token", http.StatusUnauthorized)
				return
			}

			var active bool
			err = db.QueryRowContext(r.Context(), `SELECT EXISTS (
				SELECT 1 FROM auth_sessions s JOIN users u ON u.id = s.user_id
				WHERE s.id = $1 AND u.id = $2 AND u.token_version = $3 AND s.expires_at > now()
			)`, claims.SessionID, claims.Subject, *claims.TokenVersion).Scan(&active)
			if err != nil {
				jsonError(w, "session check failed", http.StatusServiceUnavailable)
				return
			}
			if !active {
				jsonError(w, "session expired", http.StatusUnauthorized)
				return
			}

			user := &ContextUser{SessionID: claims.SessionID, UserID: claims.Subject, TokenVersion: *claims.TokenVersion}
			ctx := context.WithValue(r.Context(), contextUserKey, user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// GetUser retrieves the authenticated user from the request context.
// Returns nil if no user is stored (unauthenticated request).
func GetUser(r *http.Request) *ContextUser {
	user, _ := r.Context().Value(contextUserKey).(*ContextUser)
	return user
}
