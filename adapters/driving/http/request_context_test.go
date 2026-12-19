package httpadapter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestContext(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	type ctxKey string
	const testKey ctxKey = "test-key"

	t.Run("unwraps pooled gin.Context to underlying request context", func(t *testing.T) {
		t.Parallel()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req = req.WithContext(context.WithValue(req.Context(), testKey, "value"))
		c.Request = req

		got := RequestContext(c)
		if _, isGin := got.(*gin.Context); isGin {
			t.Fatal("expected non-gin context")
		}
		if got.Value(testKey) != "value" {
			t.Fatalf("expected request context value preserved, got %v", got.Value(testKey))
		}
	})

	t.Run("returns non-gin context unchanged", func(t *testing.T) {
		t.Parallel()
		base := context.WithValue(t.Context(), testKey, "plain")
		if got := RequestContext(base); got != base {
			t.Fatalf("expected identical context, got %v", got)
		}
	})

	t.Run("handles nil gin.Context and nil Request safely", func(t *testing.T) {
		t.Parallel()
		var nilGin *gin.Context
		if got := RequestContext(nilGin); got != context.Context(nilGin) {
			t.Fatalf("expected nil gin context returned safely, got %v", got)
		}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = nil
		if got := RequestContext(c); got != c {
			t.Fatalf("expected gin context with nil Request returned unchanged, got %v", got)
		}
	})
}
