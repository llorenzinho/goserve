// Package server builds the *http.Server from configuration.
package server

import (
	"net"
	"net/http"
	"strconv"

	"goserve/internal/config"
)

// NewHTTPServer returns a configured http.Server with sane timeouts.
func NewHTTPServer(cfg config.ServerConfig, handler http.Handler) *http.Server {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       cfg.ReadTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
	}
}
