//go:build s3integration

package storage

import (
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

// Run explicitly against an existing private test bucket. Never include
// signed URLs, HTTP response bodies or transport errors in the test log.
func TestProviderUploadConstraints(t *testing.T) {
	bucket := os.Getenv("TEST_S3_UPLOAD_BUCKET")
	if bucket == "" {
		t.Fatal("set TEST_S3_UPLOAD_BUCKET to a disposable private test bucket")
	}
	store, err := NewS3Storage(&config.Config{
		Production:         true,
		StorageS3Bucket:    bucket,
		StorageS3Region:    os.Getenv("STORAGE_S3_REGION"),
		StorageS3Endpoint:  os.Getenv("STORAGE_S3_ENDPOINT"),
		StorageS3AccessKey: os.Getenv("STORAGE_S3_ACCESS_KEY"),
		StorageS3SecretKey: os.Getenv("STORAGE_S3_SECRET_KEY"),
	})
	if err != nil {
		t.Fatal("cannot initialize provider")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	id := "probe-" + rand.Text()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if store.Delete(ctx, UploadKey(id)) != nil {
			t.Errorf("remove test object %s", UploadKey(id))
		}
	})
	raw, err := store.PresignUpload(ctx, id, "image/png", 3, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, tc := range []struct {
		name, data, kind string
	}{
		{"short", "ab", "image/png"},
		{"long", "abcd", "image/png"},
		{"unknown length", "abcd", "image/png"},
		{"wrong type", "xyz", "image/jpeg"},
		{"exact", "abc", "image/png"},
	} {
		req, err := http.NewRequestWithContext(ctx, "PUT", raw, strings.NewReader(tc.data))
		if err != nil {
			t.Fatal("invalid signed request")
		}
		req.Header.Set("Content-Type", tc.kind)
		if tc.name == "unknown length" {
			req.ContentLength = -1
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s PUT transport failure", tc.name)
		}
		res.Body.Close()
		if tc.name == "exact" {
			if res.StatusCode != 200 {
				t.Fatalf("exact PUT returned %d", res.StatusCode)
			}
		} else if res.StatusCode != 403 && res.StatusCode != 400 && res.StatusCode != 411 {
			t.Fatalf("%s PUT returned %d, expected rejection", tc.name, res.StatusCode)
		}
	}
	body, err := store.Get(ctx, UploadKey(id))
	if err != nil {
		t.Fatal("cannot read test object")
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 4))
	if err != nil || string(data) != "abc" {
		t.Fatal("provider did not preserve the exact object")
	}
}
