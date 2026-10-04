package spa

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"goserve/internal/config"
)

// S3Fetcher retrieves objects from an S3-compatible bucket. Setting an endpoint
// enables LocalStack, MinIO and similar backends; UsePathStyle is then
// typically required.
type S3Fetcher struct {
	bucket string
	client *s3.Client
}

func newS3Fetcher(cfg config.S3Config) (*S3Fetcher, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("s3 adapter requires spa.s3.bucket")
	}

	opts := []func(*awsconfig.LoadOptions) error{}
	if cfg.Region != "" {
		opts = append(opts, awsconfig.WithRegion(cfg.Region))
	}
	switch {
	case cfg.AccessKey != "" || cfg.SecretKey != "":
		if cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, errors.New("both spa.s3.access_key and spa.s3.secret_key are required for static credentials")
		}
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		))
	case cfg.Endpoint != "":
		// Custom endpoints (LocalStack, MinIO) disable their own signature
		// validation; skip credential lookup entirely so no IMDS/metadata probe
		// happens. Set access_key/secret_key when the endpoint requires signing.
		opts = append(opts, awsconfig.WithCredentialsProvider(
			aws.AnonymousCredentials{},
		))
	default:
		// Production AWS: use the default credential chain (env, shared file, IMDS).
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
			o.UsePathStyle = cfg.UsePathStyle
		}
	})
	return &S3Fetcher{bucket: cfg.Bucket, client: client}, nil
}

// Fetch implements Fetcher.
func (f *S3Fetcher) Fetch(ctx context.Context, key string) (Object, error) {
	out, err := f.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(f.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if isS3NotFound(err) {
			return Object{}, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		return Object{}, fmt.Errorf("s3 get %s: %w", key, err)
	}
	defer func() { _ = out.Body.Close() }()

	body, err := io.ReadAll(out.Body)
	if err != nil {
		return Object{}, fmt.Errorf("read s3 body %s: %w", key, err)
	}
	contentType := deref(out.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return Object{
		Body:         body,
		ContentType:  contentType,
		CacheControl: deref(out.CacheControl),
	}, nil
}

func isS3NotFound(err error) bool {
	var noSuchKey *types.NoSuchKey
	if errors.As(err, &noSuchKey) {
		return true
	}
	var respErr *smithyhttp.ResponseError
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	return false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
