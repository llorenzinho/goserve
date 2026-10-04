package spa

import (
	"context"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// LocalFetcher reads objects from a directory on disk. It is useful for
// development without any object storage.
type LocalFetcher struct {
	root string
}

func newLocalFetcher(dir string) (*LocalFetcher, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve spa local dir: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("spa.local.dir %q: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("spa.local.dir %q is not a directory", abs)
	}
	return &LocalFetcher{root: abs}, nil
}

// Fetch implements Fetcher. The key is resolved inside the root directory,
// guarding against path traversal.
func (f *LocalFetcher) Fetch(ctx context.Context, key string) (Object, error) {
	if err := ctx.Err(); err != nil {
		return Object{}, err
	}
	clean := filepath.Clean(filepath.FromSlash("/" + key))
	full := filepath.Join(f.root, clean)
	if !strings.HasPrefix(full, f.root+string(filepath.Separator)) {
		return Object{}, fmt.Errorf("%w: path escapes spa root (%q)", ErrNotFound, key)
	}

	data, err := os.ReadFile(full) //nolint:gosec // path is guarded against traversal above
	if err != nil {
		if os.IsNotExist(err) {
			return Object{}, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		return Object{}, fmt.Errorf("read %s: %w", full, err)
	}
	contentType := mime.TypeByExtension(filepath.Ext(full))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return Object{Body: data, ContentType: contentType}, nil
}
