// Package spa serves a single-page application from a configurable backend:
// a local directory, an S3-compatible bucket, a GCS bucket, or a reverse
// proxy to another FQDN.
//
// The Handler resolves paths against a Fetcher and falls back to the index
// document for extension-less routes so client-side routing works.
package spa

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goserve/internal/config"
)

// ErrNotFound reports that the requested object does not exist in the backend.
var ErrNotFound = errors.New("spa: object not found")

// Object is a single fetched SPA asset.
type Object struct {
	// Body is the object's full content.
	Body []byte
	// ContentType to serve (defaults to application/octet-stream when empty).
	ContentType string
	// CacheControl to serve (optional).
	CacheControl string
}

// Fetcher retrieves objects from the SPA backend. Implementations must return
// ErrNotFound (wrapped) when the object does not exist.
type Fetcher interface {
	Fetch(ctx context.Context, key string) (Object, error)
}

// Build returns the http.Handler for the configured SPA mode.
func Build(cfg config.SPAConfig, logger *slog.Logger) (http.Handler, error) {
	index := cfg.IndexDocument
	if index == "" {
		index = "index.html"
	}

	switch cfg.Mode {
	case config.SPAModeLocal:
		f, err := newLocalFetcher(cfg.Local.Dir)
		if err != nil {
			return nil, err
		}
		return NewHandler(f, index, cfg.CacheTTL, logger), nil
	case config.SPAModeS3:
		f, err := newS3Fetcher(cfg.S3)
		if err != nil {
			return nil, err
		}
		return NewHandler(f, index, cfg.CacheTTL, logger), nil
	case config.SPAModeGCS:
		f, err := newGCSFetcher(cfg.GCS)
		if err != nil {
			return nil, err
		}
		return NewHandler(f, index, cfg.CacheTTL, logger), nil
	case config.SPAModeProxy:
		return newProxy(cfg.Proxy, logger)
	default:
		return nil, fmt.Errorf("unknown spa mode %q", cfg.Mode)
	}
}

// Handler serves objects from a Fetcher with an index-document fallback and an
// optional in-memory cache.
type Handler struct {
	fetcher       Fetcher
	indexDocument string
	cacheTTL      time.Duration
	logger        *slog.Logger

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	obj     Object
	expires time.Time
}

// NewHandler builds a SPA Handler. A cacheTTL of zero disables caching.
func NewHandler(f Fetcher, indexDocument string, cacheTTL time.Duration, logger *slog.Logger) *Handler {
	return &Handler{
		fetcher:       f,
		indexDocument: indexDocument,
		cacheTTL:      cacheTTL,
		logger:        logger,
		cache:         make(map[string]cacheEntry),
	}
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/")
	if key == "" {
		key = h.indexDocument
	}

	obj, err := h.get(r.Context(), key)
	switch {
	case err == nil:
		h.writeObject(w, obj)
		return
	case !errors.Is(err, ErrNotFound):
		h.logger.Error("spa fetch failed", "key", key, "error", err)
		http.Error(w, "spa backend unreachable", http.StatusBadGateway)
		return
	}

	// Object not found: if the path looks like an asset (has an extension) it is
	// a genuine 404; otherwise route it to the SPA index for client-side routing.
	if filepath.Ext(key) != "" {
		http.NotFound(w, r)
		return
	}

	index, err := h.get(r.Context(), h.indexDocument)
	if err != nil {
		h.logger.Error("spa index fetch failed", "key", h.indexDocument, "error", err)
		http.Error(w, "index document unavailable", http.StatusBadGateway)
		return
	}
	h.writeObject(w, index)
}

func (h *Handler) get(ctx context.Context, key string) (Object, error) {
	if h.cacheTTL > 0 {
		h.mu.Lock()
		entry, ok := h.cache[key]
		if ok && time.Now().Before(entry.expires) {
			h.mu.Unlock()
			return entry.obj, nil
		}
		h.mu.Unlock()
	}

	obj, err := h.fetcher.Fetch(ctx, key)
	if err != nil {
		return Object{}, err
	}

	if h.cacheTTL > 0 {
		h.mu.Lock()
		h.cache[key] = cacheEntry{obj: obj, expires: time.Now().Add(h.cacheTTL)}
		h.mu.Unlock()
	}
	return obj, nil
}

func (h *Handler) writeObject(w http.ResponseWriter, obj Object) {
	if obj.CacheControl == "" && h.cacheTTL > 0 {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(h.cacheTTL.Seconds())))
	} else if obj.CacheControl != "" {
		w.Header().Set("Cache-Control", obj.CacheControl)
	}
	contentType := obj.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(obj.Body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(obj.Body)
}
