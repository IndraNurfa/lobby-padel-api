package api

import (
	"github.com/gin-gonic/gin"

	"github.com/IndraNurfa/lobby-padel-api/internal/platform/httpx"
)

// Ops implements the operations endpoints of the generated ServerInterface.
// Module handlers (identity, venue, booking, ...) are added as the contract
// grows; the generated interface forces each new operation to be implemented.
type Ops struct {
	// Ready is the readiness handler (httpx.Readyz with the process's checks).
	Ready gin.HandlerFunc
}

var _ ServerInterface = Ops{}

// GetHealthz implements GET /healthz.
func (Ops) GetHealthz(c *gin.Context) { httpx.Healthz()(c) }

// GetReadyz implements GET /readyz.
func (o Ops) GetReadyz(c *gin.Context) { o.Ready(c) }
