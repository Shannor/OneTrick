package httpadapter

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestGzipMiddleware(t *testing.T) {
	newRouter := func(minSize int) *gin.Engine {
		r := gin.New()
		r.Use(GzipMiddleware(minSize))
		r.GET("/large-json", func(c *gin.Context) {
			payload := strings.Repeat(`{"match":"control","location":"Javelin-4","kills":18,"deaths":9}`, 40)
			c.Data(http.StatusOK, "application/json", []byte(payload))
		})
		r.GET("/chunked-json", func(c *gin.Context) {
			c.Header("Content-Type", "application/json")
			c.Status(http.StatusOK)
			for range 20 {
				_, _ = c.Writer.Write([]byte(`{"entry":"chunk-data-spanning-threshold-1234567890-abcdefghij"}`))
			}
		})
		r.GET("/small-json", func(c *gin.Context) {
			c.Data(http.StatusOK, "application/json", []byte(`{"ok":true}`))
		})
		r.GET("/not-modified", func(c *gin.Context) {
			c.Header("ETag", `W/"1234"`)
			c.Status(http.StatusNotModified)
		})
		r.GET("/no-content", func(c *gin.Context) {
			c.Status(http.StatusNoContent)
		})
		r.GET("/binary", func(c *gin.Context) {
			c.Data(http.StatusOK, "image/png", []byte(strings.Repeat("PNGDATA", 300)))
		})
		r.GET("/pre-encoded", func(c *gin.Context) {
			c.Header("Content-Encoding", "br")
			c.Data(http.StatusOK, "application/json", []byte(strings.Repeat("x", 2048)))
		})
		r.HEAD("/large-json", func(c *gin.Context) {
			c.Header("Content-Type", "application/json")
			c.Status(http.StatusOK)
		})
		return r
	}

	t.Run("compresses large JSON when Accept-Encoding includes gzip", func(t *testing.T) {
		r := newRouter(DefaultGzipMinSize)
		req := httptest.NewRequest(http.MethodGet, "/large-json", nil)
		req.Header.Set("Accept-Encoding", "br, gzip, deflate")
		rec := httptest.NewRecorder()

		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("expected Content-Encoding=gzip, got %q", got)
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("expected Vary to include Accept-Encoding, got %q", got)
		}

		gr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatalf("failed to open gzip reader: %v", err)
		}
		defer gr.Close()
		decompressed, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("failed to decompress gzip body: %v", err)
		}
		want := strings.Repeat(`{"match":"control","location":"Javelin-4","kills":18,"deaths":9}`, 40)
		if string(decompressed) != want {
			t.Fatalf("decompressed body mismatch: got %d bytes, want %d bytes", len(decompressed), len(want))
		}
	})

	t.Run("compresses multi-write JSON once buffered size crosses threshold", func(t *testing.T) {
		r := newRouter(DefaultGzipMinSize)
		req := httptest.NewRequest(http.MethodGet, "/chunked-json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()

		r.ServeHTTP(rec, req)

		if rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("expected gzip for chunked response > 1KB, got %q", rec.Header().Get("Content-Encoding"))
		}
		gr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatalf("gzip reader failed: %v", err)
		}
		defer gr.Close()
		decompressed, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("gzip read failed: %v", err)
		}
		want := strings.Repeat(`{"entry":"chunk-data-spanning-threshold-1234567890-abcdefghij"}`, 20)
		if string(decompressed) != want {
			t.Fatalf("chunked decompressed body mismatch")
		}
	})

	t.Run("leaves small responses below minSize uncompressed", func(t *testing.T) {
		r := newRouter(DefaultGzipMinSize)
		req := httptest.NewRequest(http.MethodGet, "/small-json", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()

		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("expected uncompressed small response, got Content-Encoding=%q", got)
		}
		if rec.Body.String() != `{"ok":true}` {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("expected Vary: Accept-Encoding even when uncompressed, got %q", got)
		}
	})

	t.Run("respects missing Accept-Encoding and gzip;q=0", func(t *testing.T) {
		r := newRouter(DefaultGzipMinSize)
		for _, hdr := range []string{"", "gzip;q=0", "br, gzip;q=0"} {
			req := httptest.NewRequest(http.MethodGet, "/large-json", nil)
			if hdr != "" {
				req.Header.Set("Accept-Encoding", hdr)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("Accept-Encoding=%q: expected no compression, got %q", hdr, got)
			}
			if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
				t.Fatalf("Accept-Encoding=%q: expected Vary: Accept-Encoding", hdr)
			}
		}
	})

	t.Run("skips 304, 204, HEAD, binary image, and pre-encoded responses", func(t *testing.T) {
		r := newRouter(DefaultGzipMinSize)
		cases := []struct {
			method   string
			path     string
			wantCode int
			wantEnc  string
		}{
			{method: http.MethodGet, path: "/not-modified", wantCode: http.StatusNotModified, wantEnc: ""},
			{method: http.MethodGet, path: "/no-content", wantCode: http.StatusNoContent, wantEnc: ""},
			{method: http.MethodHead, path: "/large-json", wantCode: http.StatusOK, wantEnc: ""},
			{method: http.MethodGet, path: "/binary", wantCode: http.StatusOK, wantEnc: ""},
			{method: http.MethodGet, path: "/pre-encoded", wantCode: http.StatusOK, wantEnc: "br"},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("%s %s: status=%d, want %d", tc.method, tc.path, rec.Code, tc.wantCode)
			}
			if got := rec.Header().Get("Content-Encoding"); got != tc.wantEnc {
				t.Fatalf("%s %s: Content-Encoding=%q, want %q", tc.method, tc.path, got, tc.wantEnc)
			}
		}
	})
}
