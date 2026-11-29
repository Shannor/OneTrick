package httpadapter

import (
	"compress/gzip"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

const DefaultGzipMinSize = 1024

var gzipWriterPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

// GzipMiddleware compresses eligible HTTP responses of at least minSize bytes when the
// client advertises gzip support via Accept-Encoding.
func GzipMiddleware(minSize int) gin.HandlerFunc {
	if minSize <= 0 {
		minSize = DefaultGzipMinSize
	}
	return func(c *gin.Context) {
		appendVaryHeader(c.Writer.Header(), "Accept-Encoding")

		if c.Request.Method == http.MethodHead ||
			c.Request.Method == http.MethodOptions ||
			c.Request.Header.Get("Upgrade") != "" ||
			!acceptsGzip(c.Request.Header.Get("Accept-Encoding")) {
			c.Next()
			return
		}

		origWriter := c.Writer
		gw := &gzipResponseWriter{
			ResponseWriter: origWriter,
			minSize:        minSize,
		}
		c.Writer = gw
		defer func() {
			gw.finish()
			c.Writer = origWriter
		}()

		c.Next()
	}
}

type gzipResponseWriter struct {
	gin.ResponseWriter
	minSize     int
	status      int
	wroteHeader bool
	decided     bool
	compress    bool
	buf         []byte
	gz          *gzip.Writer
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.decided {
		return
	}
	g.status = code
	g.wroteHeader = true
	if !statusAllowsBody(code) {
		g.decided = true
		g.compress = false
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) WriteHeaderNow() {
	if !g.decided {
		g.flushUncompressed()
	}
	g.ResponseWriter.WriteHeaderNow()
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if g.decided {
		if g.compress {
			return g.gz.Write(p)
		}
		return g.ResponseWriter.Write(p)
	}

	if len(g.buf)+len(p) < g.minSize {
		g.buf = append(g.buf, p...)
		return len(p), nil
	}

	if g.shouldCompress(p) {
		if err := g.startGzip(); err != nil {
			return 0, err
		}
		if len(g.buf) > 0 {
			if _, err := g.gz.Write(g.buf); err != nil {
				return 0, err
			}
			g.buf = nil
		}
		return g.gz.Write(p)
	}

	if err := g.flushUncompressed(); err != nil {
		return 0, err
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) WriteString(s string) (int, error) {
	return g.Write([]byte(s))
}

func (g *gzipResponseWriter) Status() int {
	if g.wroteHeader {
		return g.status
	}
	return g.ResponseWriter.Status()
}

func (g *gzipResponseWriter) Written() bool {
	return g.wroteHeader || g.ResponseWriter.Written()
}

func (g *gzipResponseWriter) Flush() {
	if !g.decided {
		_ = g.flushUncompressed()
	}
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	g.ResponseWriter.Flush()
}

func (g *gzipResponseWriter) shouldCompress(next []byte) bool {
	h := g.Header()
	if h.Get("Content-Encoding") != "" {
		return false
	}
	contentType := h.Get("Content-Type")
	if contentType == "" {
		sample := g.buf
		if len(sample) == 0 {
			sample = next
		}
		contentType = http.DetectContentType(sample)
	}
	return isCompressibleContentType(contentType)
}

func (g *gzipResponseWriter) startGzip() error {
	g.decided = true
	g.compress = true

	h := g.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	appendVaryHeader(h, "Accept-Encoding")

	code := g.status
	if code == 0 {
		code = http.StatusOK
	}
	g.ResponseWriter.WriteHeader(code)

	gz := gzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(g.ResponseWriter)
	g.gz = gz
	return nil
}

func (g *gzipResponseWriter) flushUncompressed() error {
	g.decided = true
	g.compress = false

	if g.wroteHeader {
		g.ResponseWriter.WriteHeader(g.status)
	}
	if len(g.buf) > 0 {
		buf := g.buf
		g.buf = nil
		_, err := g.ResponseWriter.Write(buf)
		return err
	}
	return nil
}

func (g *gzipResponseWriter) finish() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		gzipWriterPool.Put(g.gz)
		g.gz = nil
		return
	}
	if !g.decided && (g.wroteHeader || len(g.buf) > 0) {
		_ = g.flushUncompressed()
	}
}

func statusAllowsBody(code int) bool {
	return code >= http.StatusOK && code != http.StatusNoContent && code != http.StatusNotModified
}

func isCompressibleContentType(raw string) bool {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		mediaType = strings.TrimSpace(strings.ToLower(raw))
	}
	if mediaType == "" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	if strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
		return true
	}
	switch mediaType {
	case "application/json",
		"application/javascript",
		"application/xml",
		"application/yaml",
		"application/x-yaml":
		return true
	default:
		return false
	}
}

// acceptsGzip parses an RFC 9110 Accept-Encoding header and reports whether gzip is acceptable.
func acceptsGzip(header string) bool {
	if header == "" {
		return false
	}
	gzipExplicit := false
	gzipAllowed := false
	wildcardAllowed := false

	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(segments[0]))
		q := 1.0
		for _, param := range segments[1:] {
			k, v, ok := strings.Cut(param, "=")
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}

		switch coding {
		case "gzip", "x-gzip":
			gzipExplicit = true
			gzipAllowed = q > 0
		case "*":
			wildcardAllowed = q > 0
		}
	}

	if gzipExplicit {
		return gzipAllowed
	}
	return wildcardAllowed
}

func appendVaryHeader(h http.Header, token string) {
	for _, existing := range h.Values("Vary") {
		for part := range strings.SplitSeq(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}
