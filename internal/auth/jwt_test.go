package auth

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testUser = "22fc7bc7-54da-42ea-8bb4-a34807a62cda"

func newTestJWTService() *JWTService {
	return NewJWTService([]byte(rand.Text() + rand.Text()))
}

func TestTokenSeparation(t *testing.T) {
	svc := newTestJWTService()
	pair, err := svc.Issue(testUser, "session", 0)
	if err != nil {
		t.Fatal(err)
	}
	a, err := svc.ValidateAccessToken(pair.Access)
	if err != nil || a.Subject != testUser || a.SessionID != "session" || *a.TokenVersion != 0 {
		t.Fatalf("access claims: %+v, %v", a, err)
	}
	r, err := svc.ValidateRefreshToken(pair.Refresh)
	if err != nil || r.ID == a.ID || r.SessionID != a.SessionID || r.Subject != testUser {
		t.Fatalf("refresh claims: %+v, %v", r, err)
	}
	if _, err := svc.ValidateAccessToken(pair.Refresh); err == nil {
		t.Fatal("refresh accepted as access")
	}
	if _, err := svc.ValidateRefreshToken(pair.Access); err == nil {
		t.Fatal("access accepted as refresh")
	}
	if _, err := newTestJWTService().ValidateAccessToken(pair.Access); err == nil {
		t.Fatal("accepted foreign key")
	}
}

func TestStrictJWTValidation(t *testing.T) {
	svc := newTestJWTService()
	pair, err := svc.Issue(testUser, "session", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token   string
		key, otherKey []byte
		validate      func(string) (*Claims, error)
	}{
		{"access", pair.Access, svc.accessKey, svc.refreshKey, svc.ValidateAccessToken},
		{"refresh", pair.Refresh, svc.refreshKey, svc.accessKey, svc.ValidateRefreshToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid, err := tc.validate(tc.token)
			if err != nil {
				t.Fatal(err)
			}
			reject := func(name string, method jwt.SigningMethod, key []byte, claims Claims) {
				t.Helper()
				raw, err := jwt.NewWithClaims(method, claims).SignedString(key)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := tc.validate(raw); err == nil {
					t.Errorf("accepted %s", name)
				}
			}
			reject("HS512", jwt.SigningMethodHS512, tc.key, *valid)
			reject("opposite key", jwt.SigningMethodHS256, tc.otherKey, *valid)
			negative := -1
			for name, change := range map[string]func(*Claims){
				"wrong purpose":    func(c *Claims) { c.Purpose = "other" },
				"no purpose":       func(c *Claims) { c.Purpose = "" },
				"no issuer":        func(c *Claims) { c.Issuer = "" },
				"wrong audience":   func(c *Claims) { c.Audience = jwt.ClaimStrings{"other"} },
				"no subject":       func(c *Claims) { c.Subject = "" },
				"bad subject":      func(c *Claims) { c.Subject = "bad" },
				"no session":       func(c *Claims) { c.SessionID = "" },
				"no token ID":      func(c *Claims) { c.ID = "" },
				"no version":       func(c *Claims) { c.TokenVersion = nil },
				"negative version": func(c *Claims) { c.TokenVersion = &negative },
				"no expiry":        func(c *Claims) { c.ExpiresAt = nil },
				"expired": func(c *Claims) {
					c.IssuedAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
					c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Second))
				},
				"excess lifetime":  func(c *Claims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(8 * 24 * time.Hour)) },
				"no issued at":     func(c *Claims) { c.IssuedAt = nil },
				"future issued at": func(c *Claims) { c.IssuedAt = jwt.NewNumericDate(time.Now().Add(time.Minute)) },
			} {
				c := *valid
				change(&c)
				reject(name, jwt.SigningMethodHS256, tc.key, c)
			}
		})
	}
}

func TestPasswordPolicy(t *testing.T) {
	for _, password := range []string{"", "short", strings.Repeat(" ", 20), strings.Repeat("é", 14), strings.Repeat("é", 37)} {
		if ValidatePassword(password) == nil {
			t.Errorf("accepted invalid password of %d bytes", len(password))
		}
	}
	for _, password := range []string{"fifteen letters", strings.Repeat("é", 36)} {
		if err := ValidatePassword(password); err != nil {
			t.Fatal(err)
		}
	}
}
