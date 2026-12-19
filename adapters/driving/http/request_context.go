package httpadapter

import (
	"context"

	"github.com/gin-gonic/gin"
)

// RequestContext unwraps a pooled *gin.Context to its underlying request context
// so downstream services and detached background work never retain Gin's mutable context.
func RequestContext(ctx context.Context) context.Context {
	if c, ok := ctx.(*gin.Context); ok && c != nil && c.Request != nil {
		return c.Request.Context()
	}
	return ctx
}
