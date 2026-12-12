package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/models"
	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

const initiateURL = "/api/admin/rolls/" + roll + "/uploads"

type testSigner struct{ storage.Storage }

func (s testSigner) PresignUpload(_ context.Context, id, kind string, size int64, ttl time.Duration) (string, error) {
	if kind != "image/png" || size <= 0 || ttl != 5*time.Minute {
		return "", fmt.Errorf("wrong signing input")
	}
	return "https://store.example.org/" + storage.UploadKey(id), nil
}

func directServers(t *testing.T) (*Server, *Server, string) {
	t.Helper()
	a, b, token := mediaServers(t)
	for _, s := range []*Server{a, b} {
		s.Config.StorageS3DirectUploads = true
		s.Config.StorageType = "s3"
		s.Storage = testSigner{s.Storage}
	}
	return a, b, token
}

func startDirect(t *testing.T, h http.Handler, token string, size int) string {
	t.Helper()
	body := fmt.Sprintf(`{"filename":"frame.PNG","size":%d,"content_type":"image/png"}`, size)
	w := call(h, "POST", initiateURL, body, token)
	checkStatus(t, w, 201)
	var ticket struct {
		ID      string            `json:"upload_id"`
		URL     string            `json:"upload_url"`
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
	}
	if json.Unmarshal(w.Body.Bytes(), &ticket) != nil || !photoUUID.MatchString(ticket.ID) ||
		ticket.URL != "https://store.example.org/"+storage.UploadKey(ticket.ID) || ticket.Method != "PUT" ||
		ticket.Headers["Content-Type"] != "image/png" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("invalid ticket")
	}
	return ticket.ID
}

func stageDirect(t *testing.T, s *Server, id string, data []byte) {
	t.Helper()
	if err := s.Storage.Put(t.Context(), storage.UploadKey(id), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func completeDirect(h http.Handler, token, id string, data []byte) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"sha256":"%x"}`, sha256.Sum256(data))
	return call(h, "POST", initiateURL+"/"+id+"/complete", body, token)
}

func TestDirectUpload(t *testing.T) {
	a, b, token := directServers(t)
	h, other := NewRouter(a), NewRouter(b)
	getRoll := func(router http.Handler, mode string) {
		w := call(router, "GET", "/api/admin/rolls/"+roll, "", token)
		checkStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), `"upload_mode":"`+mode+`"`) {
			t.Fatal("wrong upload mode")
		}
	}
	getRoll(h, "direct")
	a.Config.StorageS3DirectUploads = false
	disabled := NewRouter(a)
	getRoll(disabled, "multipart")
	checkStatus(t, call(disabled, "POST", initiateURL, "{}", token), 404)
	a.Config.StorageS3DirectUploads = true
	checkStatus(t, call(h, "POST", initiateURL, "{}", ""), 401)
	for req, status := range map[string]int{
		`{"filename":"test.jpg","size":20,"content_type":"image/png"}`:   400,
		`{"filename":"../x.png","size":20,"content_type":"image/png"}`:   400,
		`{"filename":"x.png","size":0,"content_type":"image/png"}`:       400,
		`{"filename":"x.png","size":1048577,"content_type":"image/png"}`: 413,
	} {
		checkStatus(t, call(h, "POST", initiateURL, req, token), status)
	}
	checkCount(t, a, "pending_uploads", 0)
	data := testPNG(t)
	id := startDirect(t, h, token, len(data))
	checkStatus(t, completeDirect(other, token, id, data), 502)
	stageDirect(t, a, id, data)
	checkCount(t, a, "photos", 0)
	checkStatus(t, call(h, "GET", adminMedia+id+"/original", "", token), 404)
	checkStatus(t, call(h, "GET", publicMedia+id+"/thumb", "", ""), 404)
	checkStatus(t, completeDirect(other, "", id, data), 401)
	otherToken, _ := tokens(t, request(h, "login", login, "", "", ""))
	checkStatus(t, completeDirect(other, otherToken, id, data), 404)
	execSQL(t, a.DB, "INSERT INTO rolls(id,title,slug) VALUES ('"+collection+"','other','other')")
	checkStatus(t, call(h, "POST", strings.Replace(initiateURL, roll, collection, 1)+"/"+id+"/complete", fmt.Sprintf(`{"sha256":"%x"}`, sha256.Sum256(data)), token), 404)
	w := completeDirect(other, token, id, data)
	checkStatus(t, w, 201)
	var result struct{ Uploaded []models.Photo }
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Uploaded) != 1 {
		t.Fatal(w.Body)
	}
	p := result.Uploaded[0]
	if p.FileSize != int64(len(data)) || p.BlurHash == nil || len(p.URLs) != 3 || p.SortOrder != 0 || p.Slug != "test-1" {
		t.Fatal("incorrect photo")
	}
	checkStatus(t, call(h, "GET", publicMedia+p.ID+"/thumb", "", ""), 404)
	execSQL(t, a.DB, "UPDATE rolls SET published=true")
	checkStatus(t, call(h, "GET", publicMedia+p.ID+"/thumb", "", ""), 200)
	checkStatus(t, call(h, "GET", publicMedia+p.ID+"/original", "", ""), 404)
	execSQL(t, a.DB, "UPDATE photos SET hidden=true")
	checkStatus(t, call(h, "GET", publicMedia+p.ID+"/thumb", "", ""), 404)
	stageDirect(t, a, id, []byte("replayed"))
	if got := call(h, "GET", adminMedia+p.ID+"/original", "", token); !bytes.Equal(got.Body.Bytes(), data) {
		t.Fatal("original changed")
	}
	w = completeDirect(h, token, id, data)
	checkStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), p.ID) {
		t.Fatal("different photo on retry")
	}
	checkCount(t, b, "photos", 1)
	checkStatus(t, call(h, "DELETE", "/api/admin/photos/"+p.ID, "", token), 200)
	checkStatus(t, completeDirect(h, token, id, data), 404)
	checkCount(t, a, "photos", 0)
	execSQL(t, a.DB, "UPDATE pending_uploads SET expires_at=now(),cleanup_at=now()")
	b.cleanupStorage()
	checkCount(t, a, "pending_uploads", 0)
	if body, err := a.Storage.Get(t.Context(), storage.UploadKey(id)); err == nil {
		body.Close()
		t.Fatal("replayed upload survived cleanup")
	}
}

func TestDirectValidation(t *testing.T) {
	a, _, token := directServers(t)
	h := NewRouter(a)
	data := testPNG(t)
	for _, tc := range []struct {
		actual, expected []byte
		status           int
	}{
		{data, data[1:], 413}, {data[1:], data, 413}, {[]byte("bad"), []byte("bad"), 201}, {data, bytes.Repeat([]byte{1}, len(data)), 201},
	} {
		id := startDirect(t, h, token, len(tc.expected))
		stageDirect(t, a, id, tc.actual)
		w := completeDirect(h, token, id, tc.expected)
		checkStatus(t, w, tc.status)
		if tc.status == 201 && !strings.Contains(w.Body.String(), `"uploaded":[]`) {
			t.Fatal(w.Body)
		}
		checkStatus(t, completeDirect(h, token, id, data), 410)
		checkCount(t, a, "photos", 0)
	}
	a.Config.UploadMaxFiles = 1
	id := startDirect(t, h, token, len(data))
	checkStatus(t, call(h, "POST", initiateURL, `{"filename":"x.png","size":20,"content_type":"image/png"}`, token), 429)
	stageDirect(t, a, id, data)
	execSQL(t, a.DB, "UPDATE pending_uploads SET expires_at=now()")
	checkStatus(t, completeDirect(h, token, id, data), 410)
	id = startDirect(t, h, token, len(data))
	stageDirect(t, a, id, data)
	checkStatus(t, call(h, "DELETE", "/api/admin/rolls/"+roll, "", token), 200)
	checkStatus(t, completeDirect(h, token, id, data), 404)
	execSQL(t, a.DB, "UPDATE pending_uploads SET expires_at=now(),cleanup_at=now()")
	a.cleanupStorage()
	checkCount(t, a, "pending_uploads", 0)
}

func TestDirectConcurrencyAndRevocation(t *testing.T) {
	a, b, token := directServers(t)
	a.DB.SetMaxOpenConns(1)
	h, other := NewRouter(a), NewRouter(b)
	data := testPNG(t)
	id := startDirect(t, h, token, len(data))
	stageDirect(t, a, id, data)
	start, release := make(chan struct{}), make(chan struct{})
	a.Storage = &failingStore{Storage: a.Storage, beforePut: func() { close(start); <-release }}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- completeDirect(h, token, id, data) }()
	select {
	case w := <-done:
		t.Fatalf("failed before writes: %d %s", w.Code, w.Body)
	case <-start:
	case <-time.After(5 * time.Second):
		t.Fatal("stalled upload")
	}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if a.DB.Stats().InUse != 0 {
		t.Fatal("connection held during storage I/O")
	}
	checkStatus(t, completeDirect(other, token, id, data), 409)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, uploadRequest(t, token, data))
	checkStatus(t, w, 429)
	checkStatus(t, request(other, "logout", "", token, "", ""), 200)
	close(release)
	checkStatus(t, <-done, 401)
	checkStatus(t, completeDirect(other, token, id, data), 401)
	checkCount(t, b, "photos", 0)
	checkCount(t, b, "storage_cleanup", 0)
}

type failedTemporaryDelete struct{ storage.Storage }

func (s failedTemporaryDelete) Delete(ctx context.Context, key string) error {
	if strings.HasPrefix(key, "uploads/") {
		return fmt.Errorf("temporary storage unavailable")
	}
	return s.Storage.Delete(ctx, key)
}

func TestDirectRecovery(t *testing.T) {
	a, b, token := directServers(t)
	h, other := NewRouter(a), NewRouter(b)
	data := testPNG(t)
	id := startDirect(t, h, token, len(data))
	stageDirect(t, a, id, data)
	// A permanent write failure must compensate the partial photo, while
	// retaining the private upload for another instance to finish.
	a.Storage = &failingStore{Storage: a.Storage, failAt: 2}
	checkStatus(t, completeDirect(h, token, id, data), 500)
	checkCount(t, b, "photos", 0)
	checkCount(t, b, "storage_cleanup", 0)
	b.Storage = failedTemporaryDelete{b.Storage}
	checkStatus(t, completeDirect(other, token, id, data), 201)
	checkCount(t, b, "photos", 1)
	execSQL(t, b.DB, "UPDATE pending_uploads SET expires_at=now(),cleanup_at=now()")
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err == nil {
		t.Fatal("failed delete not reported")
	}
	checkCount(t, a, "pending_uploads", 1)
	execSQL(t, a.DB, "UPDATE pending_uploads SET cleanup_at=now()")
	a.cleanupStorage()
	checkCount(t, b, "pending_uploads", 0)
	checkCount(t, b, "photos", 1)
	migrateTest(t, a.DB, "009_pending_uploads.down")
	migrateTest(t, a.DB, "009_pending_uploads.up")
	checkCount(t, b, "photos", 1)
}
