package storage

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

type S3Storage struct {
	client *s3.Client
	bucket string
}

func NewS3Storage(cfg *config.Config) (*S3Storage, error) {
	if cfg.StorageS3Bucket == "" || cfg.StorageS3Region == "" {
		return nil, fmt.Errorf("S3 bucket and region are required")
	}
	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(cfg.StorageS3Region)}
	if cfg.StorageS3AccessKey != "" || cfg.StorageS3SecretKey != "" {
		if cfg.StorageS3AccessKey == "" || cfg.StorageS3SecretKey == "" {
			return nil, fmt.Errorf("both S3 credential fields must be set or both omitted")
		}
		opts = append(opts, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.StorageS3AccessKey, cfg.StorageS3SecretKey, "")))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to load S3 configuration")
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.StorageS3Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.StorageS3Endpoint)
			o.UsePathStyle = true
		}
	})

	if err := cfg.ValidateStorageEndpoint(aws.ToString(client.Options().BaseEndpoint)); err != nil {
		return nil, err
	}
	return &S3Storage{
		client: client,
		bucket: cfg.StorageS3Bucket,
	}, nil
}

func (s *S3Storage) Put(ctx context.Context, key string, reader io.Reader) error {
	contentType := "application/octet-stream"
	if strings.HasSuffix(key, ".webp") {
		contentType = "image/webp"
	}
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        reader,
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("uploading to S3: %w", err)
	}
	return nil
}

func (s *S3Storage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("getting from S3: %w", err)
	}
	return output.Body, nil
}

func (s *S3Storage) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("deleting from S3: %w", err)
	}
	return nil
}

// PresignUpload authorizes only a temporary object. The browser sets its own
// Content-Length from the File. Fail closed if the SDK omits either constraint.
func (s *S3Storage) PresignUpload(ctx context.Context, id, contentType string, size int64, ttl time.Duration) (string, error) {
	if size <= 0 || ttl <= 0 {
		return "", fmt.Errorf("invalid upload constraints")
	}
	req, err := s3.NewPresignClient(s.client).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(UploadKey(id)),
		ContentType: aws.String(contentType), ContentLength: aws.Int64(size),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("unable to sign upload")
	}
	u, err := url.Parse(req.URL)
	if err != nil || req.Method != "PUT" ||
		u.Query().Get("X-Amz-SignedHeaders") != "content-length;content-type;host" ||
		req.SignedHeader.Get("Content-Length") != strconv.FormatInt(size, 10) ||
		req.SignedHeader.Get("Content-Type") != contentType {
		return "", fmt.Errorf("missing signed upload constraints")
	}
	return req.URL, nil
}
