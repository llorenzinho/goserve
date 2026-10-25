// Package exampleapi is a tiny internal service used to demonstrate and test
// the gateway: a public ping, a bearer-protected in-memory orders API and "me"
// endpoint, and an echo endpoint that reports what the service received
// (method, path, query and the forwarding-relevant headers).
//
// The gateway only checks that a bearer token is present and passes it
// through; validating it is this service's job, as it is for every upstream.
//
// It is deliberately small and dependency-free; it is not part of the gateway.
package exampleapi

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const maxBody = 64 << 10 // 64 KiB

// Order is one stored order.
type Order struct {
	ID       int    `json:"id"`
	Item     string `json:"item"`
	Quantity int    `json:"quantity"`
}

// Echo is the body of the echo endpoint.
type Echo struct {
	Method          string `json:"method"`
	Path            string `json:"path"`
	Query           string `json:"query"`
	Host            string `json:"host"`
	Authorization   string `json:"authorization"`
	Cookie          string `json:"cookie"`
	RequestID       string `json:"request_id"`
	XForwardedFor   string `json:"x_forwarded_for"`
	XForwardedHost  string `json:"x_forwarded_host"`
	XForwardedProto string `json:"x_forwarded_proto"`
	XRealIP         string `json:"x_real_ip"`
	ContentLength   int64  `json:"content_length"`
	BodySize        int64  `json:"body_size"`
}

type server struct {
	token string

	mu     sync.Mutex
	nextID int
	orders map[int]Order
}

// NewHandler returns the service's routes. The protected endpoints validate
// the bearer token: when token is empty any non-empty token is accepted,
// otherwise the bearer must equal token (a stand-in for real JWT validation).
func NewHandler(token string) http.Handler {
	s := &server{token: token, nextID: 1, orders: map[int]Order{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/public/ping", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"pong": true})
	})
	mux.HandleFunc("GET /v1/me", s.requireToken(s.me))
	mux.HandleFunc("GET /v1/orders", s.requireToken(s.listOrders))
	mux.HandleFunc("POST /v1/orders", s.requireToken(s.createOrder))
	mux.HandleFunc("GET /v1/orders/{id}", s.requireToken(s.getOrder))
	mux.HandleFunc("/v1/echo/", s.echo)
	return mux
}

// requireToken validates the caller's bearer token (passed through by the
// gateway) and rejects the request with 401 when it is missing or invalid.
func (s *server) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case !ok || tok == "":
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing bearer token"})
			return
		case s.token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1:
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid bearer token"})
			return
		}
		next(w, r)
	}
}

// me reports that the caller's token was accepted.
func (s *server) me(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (s *server) listOrders(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	out := make([]Order, 0, len(s.orders))
	for id := 1; id < s.nextID; id++ {
		if o, ok := s.orders[id]; ok {
			out = append(out, o)
		}
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"orders": out})
}

func (s *server) createOrder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Item     string `json:"item"`
		Quantity int    `json:"quantity"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&in); err != nil || in.Item == "" || in.Quantity < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "item and a positive quantity are required"})
		return
	}
	s.mu.Lock()
	o := Order{ID: s.nextID, Item: in.Item, Quantity: in.Quantity}
	s.orders[o.ID] = o
	s.nextID++
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, o)
}

func (s *server) getOrder(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid order id"})
		return
	}
	s.mu.Lock()
	o, ok := s.orders[id]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "order not found"})
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *server) echo(w http.ResponseWriter, r *http.Request) {
	n, _ := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody))
	writeJSON(w, http.StatusOK, Echo{
		Method:          r.Method,
		Path:            r.URL.Path,
		Query:           r.URL.RawQuery,
		Host:            r.Host,
		Authorization:   r.Header.Get("Authorization"),
		Cookie:          r.Header.Get("Cookie"),
		RequestID:       r.Header.Get("X-Request-ID"),
		XForwardedFor:   r.Header.Get("X-Forwarded-For"),
		XForwardedHost:  r.Header.Get("X-Forwarded-Host"),
		XForwardedProto: r.Header.Get("X-Forwarded-Proto"),
		XRealIP:         r.Header.Get("X-Real-IP"),
		ContentLength:   r.ContentLength,
		BodySize:        n,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Advertise an implementation detail on purpose: the gateway strips it.
	w.Header().Set("Server", "example-api/1.0")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
