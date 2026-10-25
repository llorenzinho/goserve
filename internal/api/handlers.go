// Package api implements the HTTP handlers the gateway answers itself (as
// opposed to forwarding upstream): the liveness probe.
package api

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Handlers bundles the dependencies of every API route.
type Handlers struct {
	logger *slog.Logger
}

// NewHandlers wires the API surface.
func NewHandlers(logger *slog.Logger) *Handlers {
	return &Handlers{logger: logger}
}

// Health reports process liveness.
func (h *Handlers) Health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
