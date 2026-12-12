package storage

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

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
