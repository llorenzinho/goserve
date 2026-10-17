package spa

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"goserve/internal/config"
)

// GCSFetcher retrieves objects from a Google Cloud Storage bucket. Setting an
// Endpoint enables emulators (e.g. fake-gcs-server); otherwise standard
// GOOGLE_APPLICATION_CREDENTIALS discovery is used. A Prefix scopes every
// lookup under a bucket path (normalized to end with "/").
type GCSFetcher struct {
	bucket string
	prefix string
	client *storage.Client
}

func newGCSFetcher(cfg config.GCSConfig) (*GCSFetcher, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("gcs adapter requires spa.gcs.bucket")
	}

	prefix := normalizePrefix(cfg.Prefix)

	var opts []option.ClientOption
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil {
			return nil, fmt.Errorf("parse spa.gcs.endpoint: %w", err)
		}
		opts = append(opts,
			option.WithEndpoint(u.String()),
			option.WithoutAuthentication(),
		)
	}
	if cfg.CredentialsFile != "" {
		opts = append(opts, option.WithAuthCredentialsFile(option.ServiceAccount, cfg.CredentialsFile))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := storage.NewClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create gcs client: %w", err)
	}
	return &GCSFetcher{bucket: cfg.Bucket, prefix: prefix, client: client}, nil
}

// normalizePrefix trims a GCS object prefix and ensures it ends with "/" so
// object keys can be appended directly.
func normalizePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix
}

// Fetch implements Fetcher.
func (f *GCSFetcher) Fetch(ctx context.Context, key string) (Object, error) {
	reader, err := f.client.Bucket(f.bucket).Object(f.prefix + key).NewReader(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return Object{}, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		return Object{}, fmt.Errorf("gcs read %s: %w", key, err)
	}
	defer func() { _ = reader.Close() }()

	body, err := io.ReadAll(reader)
	if err != nil {
		return Object{}, fmt.Errorf("read gcs body %s: %w", key, err)
	}
	contentType := strings.TrimSpace(reader.Attrs.ContentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return Object{
		Body:         body,
		ContentType:  contentType,
		CacheControl: reader.Attrs.CacheControl,
	}, nil
}
