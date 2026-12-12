package storage

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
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
