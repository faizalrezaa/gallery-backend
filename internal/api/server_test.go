package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

func TestHTTPDefaultsAndLiveness(t *testing.T) {
	s := &Server{Config: &config.Config{ListenHost: "127.0.0.1", Port: "8080"}}
	server := s.HTTPServer()
	if server.ReadHeaderTimeout != 5*time.Second || server.ReadTimeout != 30*time.Second || server.WriteTimeout != 30*time.Second ||
		server.IdleTimeout != 120*time.Second || server.MaxHeaderBytes != 32<<10 || server.Addr != "127.0.0.1:8080" {
		t.Fatal("unexpected server limits")
	}
	checkStatus(t, call(server.Handler, "GET", "/api/health", "", ""), 200)
	checkStatus(t, call(server.Handler, "GET", "/api/ready", "", ""), 503)
}

func TestReadiness(t *testing.T) {
	a, b := testServers(t)
	h := NewRouter(a)
	checkStatus(t, call(h, "GET", "/api/ready", "", ""), 200)
	a.BeginDrain()
	checkStatus(t, call(h, "GET", "/api/ready", "", ""), 503)
	checkStatus(t, call(h, "GET", "/api/health", "", ""), 200)
	if err := b.DB.Close(); err != nil {
		t.Fatal(err)
	}
	h = NewRouter(b)
	w := call(h, "GET", "/api/ready", "", "")
	checkStatus(t, w, 503)
	if strings.Contains(w.Body.String(), "sql") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unsafe readiness response")
	}
	checkStatus(t, call(h, "GET", "/api/health", "", ""), 200)
}

func TestCORS(t *testing.T) {
	const allowed = "https://gallery.example.org"
	for _, tc := range []struct {
		origins      []string
		origin, want string
	}{
		{nil, allowed, ""},
		{[]string{allowed}, allowed, allowed},
		{[]string{allowed}, "https://gallery.example.org.evil.invalid", ""},
		{[]string{allowed}, "http://localhost:5173", ""},
	} {
		h := NewRouter(&Server{Config: &config.Config{AllowedOrigins: tc.origins}})
		for _, method := range []string{"GET", "OPTIONS"} {
			r := httptest.NewRequest(method, "/api/health", nil)
			r.Header.Set("Origin", tc.origin)
			if method == "OPTIONS" {
				r.Header.Set("Access-Control-Request-Method", "GET")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.want {
				t.Errorf("%s %s: got %q want %q", method, tc.origin, got, tc.want)
			}
			if tc.want != "" && w.Header().Get("Access-Control-Allow-Credentials") != "true" {
				t.Fatal("missing credentials support")
			}
			if method == "GET" {
				checkStatus(t, w, 200)
			}
		}
	}
}

func TestJSONLimits(t *testing.T) {
	for _, limit := range []int64{jsonLimit, authJSONLimit} {
		valid := "{}" + strings.Repeat(" ", int(limit)-2)
		for _, tc := range []struct {
			body string
			want int
		}{{valid, 200}, {valid + " ", 413}, {"{}{}", 400}, {"", 400}} {
			for _, chunked := range []bool{false, true} {
				r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
				if chunked {
					r.ContentLength = -1
				}
				w := httptest.NewRecorder()
				var v map[string]any
				ok := readJSON(w, r, &v, limit)
				if ok != (tc.want == 200) || w.Code != tc.want {
					t.Fatalf("limit %d chunked %v: %d", limit, chunked, w.Code)
				}
			}
		}
	}
}

func TestRequestLogging(t *testing.T) {
	var out bytes.Buffer
	old := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(old)
	h := NewRouter(&Server{Config: &config.Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}}})
	for _, xff := range []string{"", "bad", "198.51.100.3, 192.0.2.1"} {
		out.Reset()
		r := httptest.NewRequest("GET", "/api/health?secret=hidden", nil)
		r.RemoteAddr = "10.0.0.4:1234"
		r.Header.Set("Authorization", "Bearer hidden")
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		want := "10.0.0.4"
		if strings.Contains(xff, ",") {
			want = "192.0.2.1"
		}
		if !strings.Contains(out.String(), "client="+want) || strings.Contains(out.String(), "hidden") {
			t.Fatal("unsafe log fields")
		}
	}
}

type deadlineResponse struct {
	*httptest.ResponseRecorder
	read, write []time.Time
}

func (w *deadlineResponse) SetReadDeadline(d time.Time) error { w.read = append(w.read, d); return nil }
func (w *deadlineResponse) SetWriteDeadline(d time.Time) error {
	w.write = append(w.write, d)
	return nil
}

func TestMediaDeadlinesAndBodyLimits(t *testing.T) {
	a, _, token := mediaServers(t)
	h := NewRouter(a)
	checkStatus(t, call(h, "PATCH", "/api/admin/settings", strings.Repeat(" ", jsonLimit+1), token), 413)
	checkStatus(t, request(h, "login", strings.Repeat(" ", authJSONLimit+1), "", "", ""), 413)
	w := &deadlineResponse{ResponseRecorder: httptest.NewRecorder()}
	malformed := uploadRequest(t, token, testPNG(t))
	malformed.Header.Set("Content-Type", "multipart/form-data")
	h.ServeHTTP(w, malformed)
	checkStatus(t, w.ResponseRecorder, 400)
	if len(w.read) == 0 || w.read[len(w.read)-1].IsZero() {
		t.Fatal("missing read deadline for rejected upload")
	}
	// A valid multipart upload may exceed the standard JSON limit.
	w = &deadlineResponse{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, uploadRequest(t, token, testPNG(t), make([]byte, jsonLimit)))
	checkStatus(t, w.ResponseRecorder, 201)
	if len(w.read) < 2 || time.Until(w.read[0]) < time.Minute || !w.read[1].IsZero() || len(w.write) < 2 || time.Until(w.write[0]) < 2*time.Minute {
		t.Fatal("upload deadlines not extended")
	}
	var id string
	if err := a.DB.QueryRow("SELECT id FROM photos").Scan(&id); err != nil {
		t.Fatal(err)
	}
	w = &deadlineResponse{ResponseRecorder: httptest.NewRecorder()}
	r := httptest.NewRequest("GET", adminMedia+id+"/thumb", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(w, r)
	checkStatus(t, w.ResponseRecorder, 200)
	if len(w.write) < 2 || time.Until(w.write[len(w.write)-1]) < 20*time.Second {
		t.Fatal("missing streaming deadlines")
	}
}

func TestProxyThrottle(t *testing.T) {
	a, _ := testServers(t)
	a.Config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")}
	h := NewRouter(a)
	for i := range 12 {
		r := httptest.NewRequest("POST", "/api/auth/login", http.NoBody)
		r.RemoteAddr = "10.0.1.2:1234"
		last := "192.0.2.1"
		if i == 11 {
			last = "192.0.2.2"
		}
		r.Header.Set("X-Forwarded-For", string(rune('a'+i))+", "+last)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if i == 10 {
			checkStatus(t, w, 429)
		} else {
			checkStatus(t, w, 400)
		}
	}
}
