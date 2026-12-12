package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	"github.com/NeoRecasata/film-gallery/backend/internal/media"
	"github.com/NeoRecasata/film-gallery/backend/internal/models"
	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

const roll = "11111111-1111-1111-1111-111111111111"
const collection = "22222222-2222-2222-2222-222222222222"
const uploadURL = "/api/admin/rolls/" + roll + "/photos"

func mediaServers(t *testing.T) (*Server, *Server, string) {
	t.Helper()
	a, b := testServers(t)
	for _, m := range []string{"002_create_photos.up", "003_create_collections.up", "005_create_rolls.up", "006_add_featured_to_photos.up", "008_storage_cleanup.up", "009_pending_uploads.up"} {
		migrateTest(t, a.DB, m)
	}
	execSQL(t, a.DB, `INSERT INTO rolls(id,title,slug) VALUES ('`+roll+`','test','test');
		INSERT INTO collections(id,title,slug) VALUES ('`+collection+`','test','test')`)
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Server{a, b} {
		s.Config = &config.Config{StorageType: "local", UploadMaxRequestMB: 2, UploadMaxFileMB: 1, UploadMaxFiles: 5, ImageMaxConcurrent: 1,
			ImageMaxHeight: 8000, ImageMaxWidth: 8000, ImageMaxPixels: 24000000, ImageThumbWidth: 400, ImageMediumWidth: 1200, ImageFullWidth: 2400}
		s.Processor = media.NewProcessor(s.Config)
		s.Storage = store
	}
	seedAdmin(t, a.DB)
	access, _ := tokens(t, request(NewRouter(a), "login", login, "", "", ""))
	return a, b, access
}

func call(h http.Handler, method, path, body, access string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if access != "" {
		r.Header.Set("Authorization", "Bearer "+access)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func uploadRequest(t *testing.T, access string, files ...[]byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for i, data := range files {
		part, err := writer.CreateFormFile("files", fmt.Sprintf("scan%d.png", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", uploadURL, &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+access)
	return r
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 32, 20))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func uploadScan(t *testing.T, h http.Handler, access string) models.Photo {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, uploadRequest(t, access, testPNG(t), []byte("invalid")))
	checkStatus(t, w, 201)
	var got struct {
		Uploaded []models.Photo
		Failed   []struct{ Error string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Uploaded) != 1 || len(got.Failed) != 1 {
		t.Fatalf("mixed upload: %s", w.Body)
	}
	return got.Uploaded[0]
}

func TestMediaAuthorization(t *testing.T) {
	a, b, token := mediaServers(t)
	h := NewRouter(b)
	p := uploadScan(t, NewRouter(a), token)
	public := publicMedia + p.ID + "/thumb"
	private := p.URLs["thumb"]
	if private != adminMedia+p.ID+"/thumb" {
		t.Fatal(private)
	}
	for _, url := range []string{"/media/", "/media/photos/" + p.ID + "/original.png", public, publicMedia + p.ID + "/original", publicMedia + p.ID + "/..%2Foriginal", publicMedia + "invalid/thumb"} {
		checkStatus(t, call(h, "GET", url, "", ""), 404)
	}
	for _, url := range []string{private, adminMedia + p.ID + "/original"} {
		checkStatus(t, call(h, "GET", url, "", ""), 401)
		w := call(h, "GET", url, "", token)
		checkStatus(t, w, 200)
		if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal(w.Header())
		}
		if strings.HasSuffix(url, "original") && (!bytes.Equal(w.Body.Bytes(), testPNG(t)) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment")) {
			t.Fatal("incorrect download")
		}
	}
	execSQL(t, a.DB, "UPDATE rolls SET published=true")
	w := call(h, "GET", public, "", "")
	checkStatus(t, w, 200)
	if w.Header().Get("Content-Type") != "image/webp" || !bytes.HasPrefix(w.Body.Bytes(), []byte("RIFF")) {
		t.Fatal("missing webp")
	}
	checkStatus(t, call(h, "GET", publicMedia+p.ID+"/original", "", ""), 404)
	for _, url := range []string{"/api/photos", "/api/photos/" + p.Slug, "/api/rolls/test"} {
		w := call(h, "GET", url, "", "")
		checkStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), public) || strings.Contains(w.Body.String(), "original") {
			t.Fatal(w.Body)
		}
	}
	execSQL(t, a.DB, "UPDATE photos SET hidden=true")
	checkStatus(t, call(h, "GET", public, "", ""), 404)
	checkStatus(t, call(h, "GET", private, "", token), 200)
	execSQL(t, a.DB, `UPDATE photos SET hidden=false,variants=jsonb_build_object('thumb',original_key)`)
	checkStatus(t, call(h, "GET", public, "", ""), 404)
	legacy := "photos/" + p.ID + "/original.tiff"
	if err := a.Storage.Put(t.Context(), legacy, strings.NewReader("legacy")); err != nil {
		t.Fatal(err)
	}
	execSQL(t, a.DB, "UPDATE photos SET original_key='"+legacy+"'")
	checkStatus(t, call(h, "GET", adminMedia+p.ID+"/original", "", token), 200)
	checkStatus(t, request(h, "logout", "", token, "", ""), 200)
	checkStatus(t, call(h, "GET", private, "", token), 401)
}

func TestCoverVisibility(t *testing.T) {
	a, _, token := mediaServers(t)
	h := NewRouter(a)
	p := uploadScan(t, h, token)
	setCover := func(kind, id, field string, status int) {
		t.Helper()
		checkStatus(t, call(h, "PATCH", "/api/admin/"+kind+"/"+id, fmt.Sprintf(`{"%s":"%s"}`, field, p.ID), token), status)
	}
	setCover("rolls", roll, "cover_photo_id", 200)
	setCover("collections", collection, "cover_photo", 400)
	execSQL(t, a.DB, `INSERT INTO collection_photos SELECT '`+collection+`',id,0 FROM photos`)
	setCover("collections", collection, "cover_photo", 400)
	execSQL(t, a.DB, "UPDATE rolls SET published=true")
	setCover("collections", collection, "cover_photo", 200)
	for _, kind := range []string{"rolls", "collections"} {
		w := call(h, "GET", "/api/"+kind, "", "")
		checkStatus(t, w, 200)
		if !strings.Contains(w.Body.String(), publicMedia+p.ID+"/thumb") {
			t.Fatal(w.Body)
		}
	}
	execSQL(t, a.DB, "UPDATE photos SET hidden=true")
	setCover("rolls", roll, "cover_photo_id", 400)
	setCover("collections", collection, "cover_photo", 400)
	for _, path := range []string{"rolls", "rolls/test", "collections", "collections/test"} {
		w := call(h, "GET", "/api/"+path, "", "")
		checkStatus(t, w, 200)
		if strings.Contains(w.Body.String(), p.ID) {
			t.Fatalf("hidden ID or URL in %s", path)
		}
	}
	const other = "33333333-3333-3333-3333-333333333333"
	execSQL(t, a.DB, `UPDATE photos SET hidden=false; UPDATE rolls SET published=false;
		INSERT INTO rolls(id,title,slug,published,cover_photo_id) VALUES ('`+other+`','other','other',true,'`+p.ID+`')`)
	setCover("rolls", other, "cover_photo_id", 400)
	for _, path := range []string{"rolls", "rolls/other", "collections", "collections/test"} {
		w := call(h, "GET", "/api/"+path, "", "")
		checkStatus(t, w, 200)
		if strings.Contains(w.Body.String(), p.ID) {
			t.Fatalf("unpublished photo in %s", path)
		}
	}
}

func TestUploadLimits(t *testing.T) {
	a, _, token := mediaServers(t)
	h := NewRouter(a)
	p := testPNG(t)
	mb := make([]byte, 1<<20)
	for _, files := range [][][]byte{{p, p, p, p, p, p}, {p, make([]byte, (1<<20)+1)}, {mb, mb}} {
		r := uploadRequest(t, token, files...)
		r.ContentLength = -1
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		checkStatus(t, w, 413)
	}
	checkCount(t, a, "photos", 0)
	checkCount(t, a, "storage_cleanup", 0)
}

func checkCount(t *testing.T, s *Server, table string, want int) {
	t.Helper()
	var got int
	if err := s.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d, want %d: %v", table, got, want, err)
	}
}

type failingStore struct {
	storage.Storage
	puts        int
	failAt      int
	blockDelete bool
	beforePut   func()
}

func (f *failingStore) Put(ctx context.Context, key string, r io.Reader) error {
	f.puts++
	if f.beforePut != nil && f.puts == 1 {
		f.beforePut()
	}
	if err := f.Storage.Put(ctx, key, r); err != nil {
		return err
	}
	if f.puts == f.failAt {
		return errors.New("simulated write failure after put")
	}
	return nil
}
func (f *failingStore) Delete(ctx context.Context, key string) error {
	if f.blockDelete && strings.HasSuffix(key, "thumb.webp") {
		return errors.New("simulated delete failure")
	}
	return f.Storage.Delete(ctx, key)
}

func TestUploadRollbackAndCleanup(t *testing.T) {
	a, b, token := mediaServers(t)
	f := &failingStore{Storage: a.Storage, failAt: 3, blockDelete: true}
	a.Storage = f
	h := NewRouter(a)
	fail := func() {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, uploadRequest(t, token, testPNG(t)))
		checkStatus(t, w, 201)
		if !strings.Contains(w.Body.String(), `"uploaded":[]`) {
			t.Fatal(w.Body)
		}
		checkCount(t, a, "photos", 0)
	}
	fail()
	checkCount(t, b, "storage_cleanup", 1)
	var attempts, count int
	if err := b.DB.QueryRow("SELECT attempts,cardinality(object_keys) FROM storage_cleanup WHERE retry_at>now()").Scan(&attempts, &count); err != nil || attempts != 1 || count != 1 {
		t.Fatalf("missing backoff or remaining key: %v", err)
	}
	execSQL(t, b.DB, "UPDATE storage_cleanup SET retry_at=now()")
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err != nil {
		t.Fatal(err)
	}
	checkCount(t, b, "storage_cleanup", 0)
	// A database failure after all four writes must compensate too.
	f.blockDelete = false
	execSQL(t, a.DB, "ALTER TABLE photos ADD CONSTRAINT fail_insert CHECK (width=0)")
	fail()
	checkCount(t, b, "storage_cleanup", 0)
	execSQL(t, a.DB, "ALTER TABLE photos DROP CONSTRAINT fail_insert")
	p := uploadScan(t, h, token)
	f.blockDelete = true
	checkStatus(t, call(h, "DELETE", "/api/admin/photos/"+p.ID, "", token), 200)
	checkCount(t, a, "storage_cleanup", 1)
	execSQL(t, b.DB, "UPDATE storage_cleanup SET retry_at=now()")
	f.blockDelete = false
	p = uploadScan(t, h, token)
	checkStatus(t, call(h, "DELETE", "/api/admin/rolls/"+roll, "", token), 200)
	checkCount(t, b, "storage_cleanup", 0)
	if body, err := a.Storage.Get(t.Context(), "photos/"+p.ID+"/thumb.webp"); err == nil {
		body.Close()
		t.Fatal("orphaned thumbnail")
	}
	migrateTest(t, a.DB, "008_storage_cleanup.down")
	migrateTest(t, a.DB, "008_storage_cleanup.up")
}

func TestActiveAndInterruptedUploads(t *testing.T) {
	a, b, token := mediaServers(t)
	started, release := make(chan struct{}), make(chan struct{})
	a.Storage = &failingStore{Storage: a.Storage, beforePut: func() { close(started); <-release }}
	h := NewRouter(a)
	w := httptest.NewRecorder()
	r := uploadRequest(t, token, testPNG(t))
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(w, r) }()
	select {
	case <-started:
	case <-done:
		t.Fatalf("did not reach put: %s", w.Body)
	}
	other := httptest.NewRecorder()
	h.ServeHTTP(other, uploadRequest(t, token, testPNG(t)))
	checkStatus(t, other, 429)
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	checkCount(t, a, "photos", 1)
	checkCount(t, a, "storage_cleanup", 0)
	// A stale job for committed content must not touch storage.
	execSQL(t, b.DB, "INSERT INTO storage_cleanup(photo_id,object_keys) SELECT id,ARRAY[original_key] FROM photos")
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := a.DB.QueryRow("SELECT original_key FROM photos").Scan(&key); err != nil {
		t.Fatal(err)
	}
	body, err := a.Storage.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	body.Close()
	// Simulate a crashed uploader by dropping its transaction before commit.
	key = "photos/" + collection + "/original.png"
	if err := a.Storage.Put(t.Context(), key, strings.NewReader("partial")); err != nil {
		t.Fatal(err)
	}
	execSQL(t, a.DB, "INSERT INTO storage_cleanup(photo_id,object_keys) VALUES ('"+collection+"',ARRAY['"+key+"'])")
	tx, err := a.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM storage_cleanup"); err != nil {
		t.Fatal(err)
	}
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err != nil {
		t.Fatal(err)
	}
	checkCount(t, b, "storage_cleanup", 1)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := storage.Cleanup(t.Context(), b.DB, b.Storage, 1); err != nil {
		t.Fatal(err)
	}
	checkCount(t, b, "storage_cleanup", 0)
	if body, err := a.Storage.Get(t.Context(), key); err == nil {
		body.Close()
		t.Fatal("orphan not recovered")
	}
}
