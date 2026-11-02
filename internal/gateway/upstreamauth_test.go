package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"golang.org/x/oauth2"

	"goserve/internal/config"
)

// fakeIDTokens records the audiences it was asked for and hands out a token
// derived from the audience (or fails when err is set).
type fakeIDTokens struct {
	mu        sync.Mutex
	audiences []string
	err       error
}

func (f *fakeIDTokens) source(_ context.Context, audience string) (oauth2.TokenSource, error) {
	f.mu.Lock()
	f.audiences = append(f.audiences, audience)
	f.mu.Unlock()
	if f.err != nil {
		return failingSource{f.err}, nil
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "id-token-for-" + audience}), nil
}

type failingSource struct{ err error }

func (s failingSource) Token() (*oauth2.Token, error) { return nil, s.err }

func TestUpstreamAuthGoogleIDToken(t *testing.T) {
	up, upSrv := newUpstream(t)
	fake := &fakeIDTokens{}
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/iam", Upstream: upSrv.URL + "/v1", Methods: []string{http.MethodGet},
			UpstreamAuth: config.RouteUpstreamAuthConfig{Mode: config.UpstreamAuthGoogleIDToken}},
		{Prefix: "/aud", Upstream: upSrv.URL, Methods: []string{http.MethodGet},
			UpstreamAuth: config.RouteUpstreamAuthConfig{Mode: config.UpstreamAuthGoogleIDToken, Audience: "https://svc.run.app"}},
		{Prefix: "/plain", Upstream: upSrv.URL, Methods: []string{http.MethodGet}},
	}}, testUsage(), WithIDTokenSource(fake.source))

	// Audience defaults to the upstream scheme+host (path dropped).
	if len(fake.audiences) != 2 || fake.audiences[0] != upSrv.URL || fake.audiences[1] != "https://svc.run.app" {
		t.Fatalf("audiences = %v", fake.audiences)
	}

	hdr := map[string]string{
		"Authorization":               "Bearer user-token",
		ServerlessAuthorizationHeader: "Bearer forged-by-client",
	}

	send(t, srv, http.MethodGet, "/iam/x", nil, hdr)
	got := up.request()
	if v := got.Header.Get(ServerlessAuthorizationHeader); v != "Bearer id-token-for-"+upSrv.URL {
		t.Errorf("X-Serverless-Authorization = %q, want the gateway ID token", v)
	}
	if v := got.Header.Get("Authorization"); v != "Bearer user-token" {
		t.Errorf("Authorization = %q, want the client's token unchanged", v)
	}

	send(t, srv, http.MethodGet, "/aud/x", nil, hdr)
	if v := up.request().Header.Get(ServerlessAuthorizationHeader); v != "Bearer id-token-for-https://svc.run.app" {
		t.Errorf("explicit audience: X-Serverless-Authorization = %q", v)
	}

	// Without upstream_auth the client-supplied header is dropped, never forwarded.
	send(t, srv, http.MethodGet, "/plain/x", nil, hdr)
	if v := up.request().Header.Get(ServerlessAuthorizationHeader); v != "" {
		t.Errorf("client X-Serverless-Authorization forwarded: %q", v)
	}
}

func TestUpstreamAuthTokenFailure(t *testing.T) {
	up, upSrv := newUpstream(t)
	fake := &fakeIDTokens{err: errors.New("metadata server unreachable")}
	srv := newServer(t, config.GatewayConfig{Routes: []config.RouteConfig{
		{Prefix: "/iam", Upstream: upSrv.URL, Methods: []string{http.MethodGet},
			UpstreamAuth: config.RouteUpstreamAuthConfig{Mode: config.UpstreamAuthGoogleIDToken}},
	}}, testUsage(), WithIDTokenSource(fake.source))

	resp, body := send(t, srv, http.MethodGet, "/iam/x", nil, nil)
	if resp.StatusCode != http.StatusBadGateway || strings.Contains(body, "metadata") {
		t.Errorf("status=%d body=%q, want a generic 502", resp.StatusCode, body)
	}
	if up.request() != nil {
		t.Error("request reached the upstream without the gateway credential")
	}
}

func TestBuildFailsWhenIDTokenSourceUnavailable(t *testing.T) {
	_, err := Build(config.GatewayConfig{Routes: []config.RouteConfig{{
		Prefix: "/iam", Upstream: "https://svc.run.app", Methods: []string{http.MethodGet},
		UpstreamAuth: config.RouteUpstreamAuthConfig{Mode: config.UpstreamAuthGoogleIDToken},
	}}}, testUsage(), testLogger(), WithIDTokenSource(func(context.Context, string) (oauth2.TokenSource, error) {
		return nil, errors.New("no default credentials")
	}))
	if err == nil || !strings.Contains(err.Error(), "audience https://svc.run.app") {
		t.Fatalf("Build() error = %v, want a fail-fast credential error", err)
	}
}
