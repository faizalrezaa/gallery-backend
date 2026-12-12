package api

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/NeoRecasata/film-gallery/backend/internal/auth"
	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	_ "github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
)

func TestSetupRemoved(t *testing.T) {
	r := NewRouter(&Server{Config: &config.Config{}})
	checkStatus(t, request(r, "setup", "", "", "", ""), 404)
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")}
	for _, tc := range []struct{ peer, forwarded, want string }{
		{"10.0.2.3:80", "192.0.2.1", "10.0.2.3"},
		{"10.0.1.3:80", "192.0.2.1, 192.0.2.2:3000", "192.0.2.2"},
		{"10.0.1.3:80", "192.0.2.1, [2001:db8::2]:123", "2001:db8::2"},
		{"10.0.1.3:80", "192.0.2.1, bad", "10.0.1.3"},
		{"10.0.1.3:80", "::ffff:192.0.2.1", "192.0.2.1"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = tc.peer
		r.Header.Set("X-Real-IP", "192.0.2.42")
		r.Header.Add("X-Forwarded-For", "192.0.2.43")
		r.Header.Add("X-Forwarded-For", tc.forwarded)
		if got := clientIP(r, trusted); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
		if got := clientIP(r, nil); got != strings.Split(tc.peer, ":")[0] {
			t.Errorf("trusted headers by default: %s", got)
		}
	}
}

// The integration tests use an isolated schema and separate connection pools
// to exercise the same SQL concurrency boundaries as two EC2 instances.
func testServers(t *testing.T) (*Server, *Server) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected PostgreSQL URL")
	}
	open := func() *sql.DB {
		db, err := sql.Open("postgres", u.String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	admin := open()
	schema := "auth_test_" + strings.ToLower(rand.Text())
	execSQL(t, admin, "CREATE SCHEMA "+schema)
	t.Cleanup(func() { execSQL(t, admin, "DROP SCHEMA "+schema+" CASCADE") })
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	secret := []byte(rand.Text() + rand.Text())
	newServer := func() *Server {
		return &Server{DB: open(), JWT: auth.NewJWTService(secret), Config: &config.Config{}}
	}
	a, b := newServer(), newServer()
	for _, name := range []string{"001_create_users.up", "004_create_site_settings.up", "007_auth_state.up"} {
		migrateTest(t, a.DB, name)
	}
	return a, b
}

func migrateTest(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	query, err := os.ReadFile("../../migrations/" + name + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, string(query))
}

func execSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

const email = "test@example.com"
const login = `{"email":"test@example.com","password":"test passphrase here"}`

func seedAdmin(t *testing.T, db *sql.DB) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("test passphrase here"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.BootstrapAdmin(db, email, string(hash)); err != nil {
		t.Fatal(err)
	}
}

func request(h http.Handler, endpoint, body, access, refresh, ip string) *httptest.ResponseRecorder {
	method, path := "POST", "/api/auth/"+endpoint
	if endpoint == "settings" {
		method, path = "GET", "/api/admin/settings"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if ip != "" {
		r.RemoteAddr = ip + ":12345"
	}
	if access != "" {
		r.Header.Set("Authorization", "Bearer "+access)
	}
	if refresh != "" {
		r.AddCookie(&http.Cookie{Name: "refresh_token", Value: refresh})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func checkStatus(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("got %d, want %d", w.Code, want)
	}
	if want == 429 {
		if retry, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || retry < 1 {
			t.Fatal("missing retry time")
		}
	}
}

func tokens(t *testing.T, w *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	checkStatus(t, w, 200)
	var data map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || data["access_token"] == "" {
		t.Fatal("missing access token")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "refresh_token" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Value == "" {
		t.Fatal("missing secure refresh cookie")
	}
	return data["access_token"], cookies[0].Value
}

func TestConcurrentBootstrap(t *testing.T) {
	a, b := testServers(t)
	results := make(chan error, 2)
	for i, db := range []*sql.DB{a.DB, b.DB} {
		go func() { results <- auth.BootstrapAdmin(db, fmt.Sprintf("admin%d@example.com", i), "test") }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("expected one success, got %v / %v", first, second)
	}
	var count int
	if err := a.DB.QueryRow("SELECT count(*) FROM users").Scan(&count); err != nil || count != 1 {
		t.Fatalf("users: %d, %v", count, err)
	}
	migrateTest(t, a.DB, "007_auth_state.down")
	migrateTest(t, a.DB, "007_auth_state.up")
}

func TestConcurrentRefreshAndLogout(t *testing.T) {
	a, b := testServers(t)
	seedAdmin(t, a.DB)
	r1, r2 := NewRouter(a), NewRouter(b)
	access, refresh := tokens(t, request(r1, "login", login, "", "", ""))
	other, otherRefresh := tokens(t, request(r2, "login", login, "", "", ""))
	checkStatus(t, request(r2, "settings", "", access, "", ""), 200)
	checkStatus(t, request(r2, "settings", "", refresh, "", ""), 401)
	checkStatus(t, request(r2, "refresh", "", "", access, ""), 401)

	results := make(chan *httptest.ResponseRecorder, 2)
	for _, router := range []http.Handler{r1, r2} {
		go func() { results <- request(router, "refresh", "", "", refresh, "") }()
	}
	win, lose := <-results, <-results
	if win.Code != 200 {
		win, lose = lose, win
	}
	next, rotated := tokens(t, win)
	checkStatus(t, lose, 401)
	if rotated == refresh || next == access || lose.Header().Get("Set-Cookie") != "" {
		t.Fatal("unsafe rotation")
	}
	checkStatus(t, request(r1, "refresh", "", "", refresh, ""), 401)
	_, current := tokens(t, request(r2, "refresh", "", "", rotated, ""))
	logout := request(r1, "logout", "", "", current, "")
	checkStatus(t, logout, 200)
	if c := logout.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Fatal("cookie not cleared")
	}
	checkStatus(t, request(r2, "settings", "", next, "", ""), 401)
	checkStatus(t, request(r2, "refresh", "", "", current, ""), 401)
	checkStatus(t, request(r2, "settings", "", other, "", ""), 200)
	checkStatus(t, request(r1, "logout", "", other, "", ""), 200)
	checkStatus(t, request(r2, "refresh", "", "", otherRefresh, ""), 401)
}

func TestPasswordRevocation(t *testing.T) {
	a, b := testServers(t)
	seedAdmin(t, a.DB)
	r1, r2 := NewRouter(a), NewRouter(b)
	access, refresh := tokens(t, request(r1, "login", login, "", "", ""))
	other, otherRefresh := tokens(t, request(r2, "login", login, "", "", ""))
	change := `{"current_password":"test passphrase here","new_password":"replacement passphrase"}`
	checkStatus(t, request(r1, "change-password", strings.Replace(change, "replacement passphrase", "weak", 1), access, "", ""), 400)
	checkStatus(t, request(r1, "change-password", change, access, "", ""), 200)
	for _, token := range []string{access, other} {
		checkStatus(t, request(r2, "settings", "", token, "", ""), 401)
	}
	for _, token := range []string{refresh, otherRefresh} {
		checkStatus(t, request(r2, "refresh", "", "", token, ""), 401)
	}
	access, refresh = tokens(t, request(r2, "login", strings.Replace(login, "test passphrase here", "replacement passphrase", 1), "", "", ""))
	if err := auth.ResetPassword(a.DB, email, "new-hash"); err != nil {
		t.Fatal(err)
	}
	checkStatus(t, request(r2, "settings", "", access, "", ""), 401)
	checkStatus(t, request(r2, "refresh", "", "", refresh, ""), 401)
}

func TestSharedThrottle(t *testing.T) {
	a, b := testServers(t)
	seedAdmin(t, a.DB)
	routers := []http.Handler{NewRouter(a), NewRouter(b)}
	bad := strings.Replace(login, "test passphrase here", "incorrect", 1)
	for i := range 5 {
		checkStatus(t, request(routers[i%2], "login", bad, "", "", ""), 401)
	}
	checkStatus(t, request(routers[1], "login", bad, "", "", ""), 429)
	// Other sources get a smaller budget, never an account-wide lock.
	for i := range 2 {
		checkStatus(t, request(routers[i], "login", bad, "", "", "192.0.2.10"), 401)
	}
	checkStatus(t, request(routers[1], "login", bad, "", "", "192.0.2.10"), 429)
	access, _ := tokens(t, request(routers[0], "login", login, "", "", "192.0.2.11"))
	for i := range 5 {
		checkStatus(t, request(routers[i%2], "change-password", "{}", access, "", ""), 400)
	}
	checkStatus(t, request(routers[1], "change-password", "{}", access, "", ""), 429)
	for i := range 4 {
		checkStatus(t, request(routers[i%2], "login", fmt.Sprintf(`{"email":"%d@example.com"}`, i), "", "", ""), 401)
	}
	checkStatus(t, request(routers[1], "login", login, "", "", ""), 429)
	for i := range 30 {
		checkStatus(t, request(routers[i%2], "refresh", "", "", "", ""), 401)
	}
	checkStatus(t, request(routers[0], "refresh", "", "", "", ""), 429)
	execSQL(t, a.DB, "UPDATE auth_rate_limits SET expires_at = now() - interval '1 second'")
	checkStatus(t, request(routers[1], "login", login, "", "", ""), 200)
}

func TestExpiredSessionAndDatabaseFailure(t *testing.T) {
	a, b := testServers(t)
	seedAdmin(t, a.DB)
	router := NewRouter(b)
	access, refresh := tokens(t, request(router, "login", login, "", "", ""))
	execSQL(t, a.DB, "UPDATE auth_sessions SET expires_at = now() - interval '1 second'")
	checkStatus(t, request(router, "settings", "", access, "", ""), 401)
	checkStatus(t, request(router, "refresh", "", "", refresh, ""), 401)

	access, refresh = tokens(t, request(router, "login", login, "", "", ""))
	if err := b.DB.Close(); err != nil {
		t.Fatal(err)
	}
	checkStatus(t, request(router, "settings", "", access, "", ""), 503)
	checkStatus(t, request(router, "refresh", "", "", refresh, ""), 503)
	checkStatus(t, request(router, "login", login, "", "", ""), 503)
	checkStatus(t, request(router, "logout", "", access, refresh, ""), 503)
}

func TestConcurrentIPLimit(t *testing.T) {
	a, b := testServers(t)
	routers := []http.Handler{NewRouter(a), NewRouter(b)}
	const requests = 16
	results := make(chan *httptest.ResponseRecorder, requests)
	for i := range requests {
		// Malformed bodies still count toward the IP limit before decoding.
		go func() { results <- request(routers[i%2], "login", "{", "", "", "") }()
	}
	allowed := 0
	for range requests {
		response := <-results
		if response.Code == 400 {
			allowed++
		} else {
			checkStatus(t, response, 429)
		}
	}
	if allowed != 10 {
		t.Fatalf("got %d requests through the IP limit, want 10", allowed)
	}
}
