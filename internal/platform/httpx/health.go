package httpx

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Check probes one dependency. It must honour ctx cancellation.
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

// ReadyTimeout bounds every readiness probe (LLD 01 section 8).
const ReadyTimeout = time.Second

// Healthz reports that the process is alive. It touches no dependency.
func Healthz() gin.HandlerFunc {
	return func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) }
}

// Readyz runs all checks in parallel, each within ReadyTimeout. It answers 200
// only when every check passes; otherwise 503 listing the names (never the
// error text) of failing dependencies.
func Readyz(checks ...Check) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), ReadyTimeout)
		defer cancel()

		var (
			mu     sync.Mutex
			failed = []string{}
			wg     sync.WaitGroup
		)
		for _, ch := range checks {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := ch.Fn(ctx); err != nil {
					mu.Lock()
					failed = append(failed, ch.Name)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()

		if len(failed) > 0 {
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "failed": failed})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	}
}
