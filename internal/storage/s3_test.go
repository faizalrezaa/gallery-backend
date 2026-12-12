package storage

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type fakeS3 func(*http.Request) (*http.Response, error)

func (f fakeS3) Do(r *http.Request) (*http.Response, error) { return f(r) }

// Build the SDK client directly with synthetic credentials and an in-memory
// transport. No credential chain, network or external bucket is involved.
func TestPrivateS3Operations(t *testing.T) {
	const key = "photos/test/thumb.webp"
	var methods []string
	client := s3.New(s3.Options{
		Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("example", "example", ""),
		HTTPClient: fakeS3(func(r *http.Request) (*http.Response, error) {
			methods = append(methods, r.Method)
			if r.URL.Path != "/"+key || r.Header.Get("Authorization") == "" || r.Header.Get("X-Amz-Acl") != "" || r.URL.Query().Has("X-Amz-Signature") {
				t.Fatalf("unexpected S3 request: %s %s", r.Method, r.URL.Path)
			}
			response := ""
			if r.Method == "PUT" {
				data, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Contains(data, []byte("thumbnail")) || r.Header.Get("Content-Type") != "image/webp" {
					t.Fatal("invalid upload")
				}
			}
			if r.Method == "GET" {
				response = "thumbnail"
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}, nil
		}),
	})
	store := S3Storage{client: client, bucket: "test-bucket"}
	if err := store.Put(t.Context(), key, strings.NewReader("thumbnail")); err != nil {
		t.Fatal(err)
	}
	body, err := store.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if data, err := io.ReadAll(body); err != nil || string(data) != "thumbnail" {
		t.Fatal("invalid download")
	}
	for range 2 {
		if err := store.Delete(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(methods, ",") != "PUT,GET,DELETE,DELETE" {
		t.Fatal(methods)
	}
}

// Start the SDK with only a synthetic environment, no inherited credentials,
// shared files or access to the instance metadata service.
func TestStorageCredentialSources(t *testing.T) {
	if os.Getenv("GALLERY_ISOLATED_SDK_TEST") != "1" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestStorageCredentialSources$")
		cmd.Env = []string{"GALLERY_ISOLATED_SDK_TEST=1", "HOME=" + t.TempDir(), "AWS_EC2_METADATA_DISABLED=true",
			"AWS_ACCESS_KEY_ID=synthetic-default", "AWS_SECRET_ACCESS_KEY=synthetic-test-secret"}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated SDK test failed: %v %s", err, output)
		}
		return
	}
	cfg := &config.Config{Production: true, StorageS3Region: "test-region", StorageS3Bucket: "test-bucket", StorageS3Endpoint: "https://objects.example.org"}
	for _, want := range []string{"synthetic-default", "synthetic-explicit"} {
		if want == "synthetic-explicit" {
			cfg.StorageS3AccessKey = want
			cfg.StorageS3SecretKey = "synthetic-injected-secret"
		}
		store, err := NewS3Storage(cfg)
		if err != nil {
			t.Fatal(err)
		}
		opts := store.client.Options()
		creds, err := opts.Credentials.Retrieve(t.Context())
		if err != nil || creds.AccessKeyID != want || opts.BaseEndpoint == nil || *opts.BaseEndpoint != cfg.StorageS3Endpoint {
			t.Fatal("wrong credential source or endpoint")
		}
	}
	cfg.StorageS3SecretKey = ""
	if _, err := NewS3Storage(cfg); err == nil {
		t.Fatal("partial credentials accepted")
	}
	cfg.StorageS3AccessKey = ""
	cfg.StorageS3Endpoint = ""
	t.Setenv("AWS_ENDPOINT_URL_S3", "http://objects.example.org")
	if _, err := NewS3Storage(cfg); err == nil {
		t.Fatal("insecure SDK endpoint accepted")
	}
}

// Reconstruct SigV4 independently using the received request size and type.
// This verifies what was signed, not enforcement by a particular provider.
func validPutSignature(u *url.URL, size int64, contentType string) bool {
	q := u.Query()
	signature := q.Get("X-Amz-Signature")
	q.Del("X-Amz-Signature")
	stamp := q.Get("X-Amz-Date")
	scope := stamp[:8] + "/us-east-1/s3/aws4_request"
	headers := fmt.Sprintf("content-length:%d\ncontent-type:%s\nhost:%s\n", size, contentType, u.Host)
	canonical := strings.Join([]string{"PUT", u.EscapedPath(), q.Encode(), headers, q.Get("X-Amz-SignedHeaders"), "UNSIGNED-PAYLOAD"}, "\n")
	toSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", stamp, scope, sha256.Sum256([]byte(canonical)))
	key := []byte("AWS4example")
	for _, part := range append(strings.Split(scope, "/"), toSign) {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	return signature == hex.EncodeToString(key)
}

func TestPresignUpload(t *testing.T) {
	for _, custom := range []bool{false, true} {
		opts := s3.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("example", "example", "temporary")}
		if custom {
			opts.BaseEndpoint = aws.String("https://objects.example.org")
			opts.UsePathStyle = true
		}
		store := S3Storage{client: s3.New(opts), bucket: "test-bucket"}
		const id = "11111111-1111-1111-1111-111111111111"
		raw, err := store.PresignUpload(t.Context(), id, "image/jpeg", 501, 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal("invalid URL")
		}
		want := "/uploads/" + id + "/original"
		if custom {
			want = "/test-bucket" + want
		}
		if u.Path != want || u.Scheme != "https" || u.Query().Get("X-Amz-Expires") != "300" ||
			!validPutSignature(u, 501, "image/jpeg") || validPutSignature(u, 500, "image/jpeg") ||
			validPutSignature(u, 502, "image/jpeg") || validPutSignature(u, 501, "image/png") {
			t.Fatal("invalid scope or signature")
		}
		if _, err := store.PresignUpload(t.Context(), id, "image/jpeg", 0, time.Minute); err == nil {
			t.Fatal("signed empty file")
		}
	}
}
