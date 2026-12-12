package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"regexp"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	accessTokenTTL  = 15 * time.Minute
	RefreshTokenTTL = 7 * 24 * time.Hour
	issuer          = "film-gallery"
)

var userIDPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

type Claims struct {
	jwt.RegisteredClaims
	Purpose   string `json:"purpose"`
	SessionID string `json:"sid"`
	// A missing version must not be treated as version zero.
	TokenVersion *int `json:"token_version"`
}

type JWTService struct {
	accessKey, refreshKey []byte
}

func NewJWTService(secret []byte) *JWTService {
	derive := func(purpose string) []byte {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte("film-gallery/jwt/" + purpose))
		return mac.Sum(nil)
	}
	return &JWTService{accessKey: derive("access"), refreshKey: derive("refresh")}
}

type TokenPair struct {
	Access, Refresh string
	RefreshHash     [32]byte
	ExpiresAt       time.Time
}

func (s *JWTService) Issue(userID, sessionID string, version int) (TokenPair, error) {
	now := time.Now().Truncate(time.Second)
	sign := func(purpose, id string, key []byte, expires time.Time) (string, error) {
		claims := Claims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer: issuer, Subject: userID, ID: id,
				Audience: jwt.ClaimStrings{issuer + "/" + purpose},
				IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires),
			},
			Purpose: purpose, SessionID: sessionID, TokenVersion: &version,
		}
		return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	}
	access, err := sign("access", rand.Text(), s.accessKey, now.Add(accessTokenTTL))
	if err != nil {
		return TokenPair{}, err
	}
	refreshID := rand.Text()
	expires := now.Add(RefreshTokenTTL)
	refresh, err := sign("refresh", refreshID, s.refreshKey, expires)
	if err != nil {
		return TokenPair{}, err
	}
	return TokenPair{
		Access: access, Refresh: refresh,
		RefreshHash: sha256.Sum256([]byte(refreshID)), ExpiresAt: expires,
	}, nil
}

func (s *JWTService) ValidateAccessToken(raw string) (*Claims, error) {
	return validate(raw, "access", s.accessKey, accessTokenTTL)
}

func (s *JWTService) ValidateRefreshToken(raw string) (*Claims, error) {
	return validate(raw, "refresh", s.refreshKey, RefreshTokenTTL)
}

func validate(raw, purpose string, key []byte, ttl time.Duration) (*Claims, error) {
	c := &Claims{}
	token, err := jwt.ParseWithClaims(raw, c, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(issuer),
		jwt.WithAudience(issuer+"/"+purpose), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil {
		return nil, err
	}
	if !token.Valid || c.Purpose != purpose || len(c.Audience) != 1 || !userIDPattern.MatchString(c.Subject) ||
		c.SessionID == "" || c.ID == "" || c.TokenVersion == nil || *c.TokenVersion < 0 ||
		c.IssuedAt == nil || !c.ExpiresAt.After(c.IssuedAt.Time) || c.ExpiresAt.Sub(c.IssuedAt.Time) > ttl {
		return nil, errors.New("invalid token claims")
	}
	return c, nil
}
