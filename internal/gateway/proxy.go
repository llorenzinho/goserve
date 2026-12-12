package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"

	"goserve/internal/config"
	"goserve/internal/limiter"
	"goserve/internal/middleware"
)

// strippedRequestHeaders never reach an upstream: they are client-spoofable
// claims about the connection that only the gateway may make.
var strippedRequestHeaders = []string{"X-Real-Ip", "True-Client-Ip", "Cf-Connecting-Ip"}

// strippedResponseHeaders leak implementation details of the upstream.
var strippedResponseHeaders = []string{"Server", "X-Powered-By", "X-Aspnet-Version", "X-Aspnetmvc-Version"}

// newProxy builds the reverse proxy of one route. It rewrites the outbound
// request (path, forwarding headers, cookies), bounds the wait for upstream
// response headers and maps transport failures to JSON errors that reveal
// nothing about the upstream.
func newProxy(rc config.RouteConfig, upstream *url.URL, usage config.UsageConfig, ips *limiter.Limiter, logger *slog.Logger) http.Handler {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = rc.Timeout

	trustProto := usage.ClientIPSource == config.ClientIPSourceXFF || len(usage.TrustedProxies) > 0

	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			// Rewrite runs after the inbound Forwarded / X-Forwarded-* headers
			// were removed from pr.Out, so the client cannot spoof them.
			path := pr.In.URL.Path
			if rc.StripPrefix {
				path = strings.TrimPrefix(path, rc.Prefix)
			}
			setUpstreamURL(pr, upstream, path)
			pr.SetXForwarded()
			// X-Forwarded-For carries the client address as the gateway
			// resolved it (the real caller behind Cloud Run / trusted proxies).
			if ip, err := netip.ParseAddr(ips.ClientIP(pr.In)); err == nil {
				pr.Out.Header.Set("X-Forwarded-For", ip.String())
			}
			if proto := pr.In.Header.Get("X-Forwarded-Proto"); trustProto && (proto == "https" || proto == "http") {
				pr.Out.Header.Set("X-Forwarded-Proto", proto)
			}
			for _, h := range strippedRequestHeaders {
				pr.Out.Header.Del(h)
			}
			// The client's Authorization header goes through untouched: the
			// upstream validates the caller's own token.
			filterCookies(pr.Out, rc.ForwardCookies, usage.CookieName)
		},
		ModifyResponse: func(res *http.Response) error {
			for _, h := range strippedResponseHeaders {
				res.Header.Del(h)
			}
			// The gateway owns the CORS policy: upstream Access-Control-*
			// headers would duplicate or widen it. Passthrough routes hand
			// CORS to the upstream instead.
			if rc.CORS.Mode == config.CORSModePassthrough {
				return nil
			}
			for h := range res.Header {
				if strings.HasPrefix(h, "Access-Control-") {
					res.Header.Del(h)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			status, msg := classifyProxyError(err)
			attrs := []any{
				"prefix", rc.Prefix,
				"upstream", upstream.Redacted(),
				"path", r.URL.Path,
				"status", status,
				"error", err,
			}
			if id := r.Header.Get(middleware.RequestIDHeader); id != "" {
				attrs = append(attrs, "request_id", id)
			}
			if errors.Is(err, context.Canceled) {
				logger.Debug("gateway request canceled by client", attrs...)
			} else {
				logger.Error("gateway upstream error", attrs...)
			}
			writeJSONError(w, status, msg)
		},
	}
}

// setUpstreamURL points the outbound request at upstream + path. Unlike
// ProxyRequest.SetURL it adds no trailing slash when path is empty, so a
// stripped bare prefix ("/api/orders" -> "") maps to the upstream URL itself
// ("/v1/orders", not "/v1/orders/"). Query strings are merged as SetURL does.
func setUpstreamURL(pr *httputil.ProxyRequest, upstream *url.URL, path string) {
	out := pr.Out.URL
	out.Scheme = upstream.Scheme
	out.Host = upstream.Host
	out.Path = joinPath(upstream.Path, path)
	out.RawPath = ""
	switch {
	case upstream.RawQuery == "":
	case out.RawQuery == "":
		out.RawQuery = upstream.RawQuery
	default:
		out.RawQuery = upstream.RawQuery + "&" + out.RawQuery
	}
	// An empty Host makes the transport send the upstream host.
	pr.Out.Host = ""
}

func joinPath(base, path string) string {
	base = strings.TrimSuffix(base, "/")
	switch {
	case path == "" && base == "":
		return "/"
	case path == "":
		return base
	case strings.HasPrefix(path, "/"):
		return base + path
	default:
		return base + "/" + path
	}
}

// filterCookies drops the Cookie header, or, when cookies are forwarded,
// only the gateway's own identity cookie.
func filterCookies(out *http.Request, forward bool, gatewayCookie string) {
	if !forward {
		out.Header.Del("Cookie")
		return
	}
	cookies := out.Cookies()
	out.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != gatewayCookie {
			out.AddCookie(c)
		}
	}
}

// classifyProxyError maps a proxy failure to the status and message returned
// to the client.
func classifyProxyError(err error) (int, string) {
	var maxBytes *http.MaxBytesError
	var netErr net.Error
	switch {
	case errors.As(err, &maxBytes):
		return http.StatusRequestEntityTooLarge, "request body too large"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return http.StatusGatewayTimeout, "upstream timeout"
	default:
		return http.StatusBadGateway, "upstream unavailable"
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg})
}
