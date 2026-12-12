package api

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/auth"
	"golang.org/x/crypto/bcrypt"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.Config.TrustedProxies)
	if !s.allowAttempt(w, r, "login-ip:"+ip, 10, 15*time.Minute) {
		return
	}
	s.cleanupAuth(r)
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// After five account-wide failures, tighten each source's budget.
	// A fresh address still has two chances to authenticate successfully.
	account := loginBucket(req.Email)
	attempts, _, err := s.reserveAttempt(r, account, 15*time.Minute)
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	limit := 5
	if attempts > 5 {
		limit = 2
	}
	bucket := account + ":" + ip
	if !s.allowAttempt(w, r, bucket, limit, 15*time.Minute) {
		return
	}

	var userID, passwordHash string
	var version int
	err = s.DB.QueryRowContext(r.Context(),
		"SELECT id, password_hash, token_version FROM users WHERE email = $1",
		req.Email,
	).Scan(&userID, &passwordHash, &version)
	if err != nil && err != sql.ErrNoRows {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	if err == sql.ErrNoRows {
		// Do comparable bcrypt work for unknown accounts.
		_, _ = bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		Error(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if len(req.Password) > 72 || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)) != nil {
		Error(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	sessionID := rand.Text()
	pair, err := s.JWT.Issue(userID, sessionID, version)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	// Do not start a session if the password changed during verification.
	err = s.DB.QueryRowContext(r.Context(), `
		INSERT INTO auth_sessions (id, user_id, refresh_hash, expires_at)
		SELECT $1, id, $2, $3 FROM users WHERE id = $4 AND token_version = $5
		RETURNING id`, sessionID, pair.RefreshHash[:], pair.ExpiresAt, userID, version).Scan(&sessionID)
	if err == sql.ErrNoRows {
		Error(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), "DELETE FROM auth_rate_limits WHERE bucket IN ($1, $2)", account, bucket); err != nil {
		log.Print("failed to reset login counters")
	}
	sendTokens(w, pair)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.Config.TrustedProxies)
	if !s.allowAttempt(w, r, "refresh:"+ip, 30, time.Minute) {
		return
	}
	s.cleanupAuth(r)
	cookie, err := r.Cookie("refresh_token")
	if err != nil {
		Error(w, http.StatusUnauthorized, "missing refresh token")
		return
	}
	claims, err := s.JWT.ValidateRefreshToken(cookie.Value)
	if err != nil {
		Error(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}

	pair, err := s.JWT.Issue(claims.Subject, claims.SessionID, *claims.TokenVersion)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to generate token")
		return
	}
	// One atomic compare-and-swap. A duplicate must never clear or overwrite
	// the winning request's cookie, even when responses arrive out of order.
	oldHash := sha256.Sum256([]byte(claims.ID))
	var id string
	err = s.DB.QueryRowContext(r.Context(), `
		UPDATE auth_sessions AS s SET refresh_hash = $1, expires_at = $2
		FROM users u WHERE s.id = $3 AND s.user_id = u.id AND u.id = $4
			AND u.token_version = $5 AND s.refresh_hash = $6 AND s.expires_at > now()
		RETURNING s.id`, pair.RefreshHash[:], pair.ExpiresAt, claims.SessionID, claims.Subject,
		*claims.TokenVersion, oldHash[:]).Scan(&id)
	if err == sql.ErrNoRows {
		Error(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	if err != nil {
		Error(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	sendTokens(w, pair)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var refreshSession, accessSession string
	if cookie, err := r.Cookie("refresh_token"); err == nil {
		if c, err := s.JWT.ValidateRefreshToken(cookie.Value); err == nil {
			refreshSession = c.SessionID
		}
	}
	if scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		if c, err := s.JWT.ValidateAccessToken(token); err == nil {
			accessSession = c.SessionID
		}
	}
	if refreshSession != "" || accessSession != "" {
		if _, err := s.DB.ExecContext(r.Context(), "DELETE FROM auth_sessions WHERE id IN ($1, $2)", refreshSession, accessSession); err != nil {
			Error(w, http.StatusServiceUnavailable, "logout failed")
			return
		}
	}
	setRefreshCookie(w, "", -1)
	JSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r)
	if !s.allowAttempt(w, r, "password:"+user.UserID, 5, 15*time.Minute) {
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	var passwordHash string
	err := s.DB.QueryRowContext(r.Context(), "SELECT password_hash FROM users WHERE id = $1", user.UserID).Scan(&passwordHash)
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	if len(req.CurrentPassword) > 72 || bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.CurrentPassword)) != nil {
		Error(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	var version int
	err = s.DB.QueryRowContext(r.Context(), `
		UPDATE users SET password_hash = $1, token_version = token_version + 1
		WHERE id = $2 AND token_version = $3 RETURNING token_version`,
		string(newHash), user.UserID, user.TokenVersion).Scan(&version)
	if err == sql.ErrNoRows {
		Error(w, http.StatusUnauthorized, "session expired")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to update password")
		return
	}
	setRefreshCookie(w, "", -1)
	JSON(w, http.StatusOK, map[string]string{"status": "password changed"})
}

func sendTokens(w http.ResponseWriter, pair auth.TokenPair) {
	w.Header().Set("Cache-Control", "no-store")
	setRefreshCookie(w, pair.Refresh, int(auth.RefreshTokenTTL.Seconds()))
	JSON(w, http.StatusOK, map[string]string{"access_token": pair.Access})
}

func setRefreshCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     "refresh_token",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	})
}
