package gateway

import (
	"context"
	"fmt"
	"net/url"

	"golang.org/x/oauth2"
	"google.golang.org/api/idtoken"

	"goserve/internal/config"
)

// ServerlessAuthorizationHeader carries the gateway's own Google ID token to a
// Cloud Run upstream. Cloud Run checks it against roles/run.invoker and strips
// it before the request reaches the container, leaving the client's
// Authorization header for the service to verify.
const ServerlessAuthorizationHeader = "X-Serverless-Authorization"

// IDTokenSourceFunc builds the token source of Google ID tokens for an
// audience. The default uses Application Default Credentials (the metadata
// server on Cloud Run); tests inject a fake with WithIDTokenSource.
type IDTokenSourceFunc func(ctx context.Context, audience string) (oauth2.TokenSource, error)

// Option customizes Build.
type Option func(*options)

type options struct {
	idTokens IDTokenSourceFunc
}

// WithIDTokenSource overrides how Google ID token sources are built.
func WithIDTokenSource(fn IDTokenSourceFunc) Option {
	return func(o *options) { o.idTokens = fn }
}

func defaultIDTokenSource(ctx context.Context, audience string) (oauth2.TokenSource, error) {
	return idtoken.NewTokenSource(ctx, audience)
}

// upstreamTokenSource returns the token source of a route, or nil when the
// route sends no gateway credential. idtoken sources cache tokens and refresh
// them before they expire.
func upstreamTokenSource(rc config.RouteConfig, upstream *url.URL, newSource IDTokenSourceFunc) (oauth2.TokenSource, error) {
	if rc.UpstreamAuth.Mode != config.UpstreamAuthGoogleIDToken {
		return nil, nil
	}
	audience := rc.UpstreamAuth.Audience
	if audience == "" {
		audience = upstream.Scheme + "://" + upstream.Host
	}
	ts, err := newSource(context.Background(), audience)
	if err != nil {
		return nil, fmt.Errorf("upstream_auth google_id_token (audience %s): %w", audience, err)
	}
	return ts, nil
}
