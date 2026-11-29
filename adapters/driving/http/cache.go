package httpadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	// SessionCompletedCacheControl allows short-lived caching with conditional revalidation
	// for settled completed sessions.
	SessionCompletedCacheControl = "public, max-age=60, stale-while-revalidate=300"
	// SessionUncacheableCacheControl prevents caching during pending sessions,
	// post-completion grace windows, or unfinalized comp tracking.
	SessionUncacheableCacheControl = "no-store"
)

// ComputeWeakETag returns a deterministic RFC 9110 weak entity tag derived from payload bytes.
// Weak ETags remain valid across content codings such as gzip.
func ComputeWeakETag(payload []byte) string {
	sum := sha256.Sum256(payload)
	return `W/"` + hex.EncodeToString(sum[:16]) + `"`
}

// MatchesIfNoneMatch evaluates an RFC 9110 If-None-Match header against etag using weak comparison.
func MatchesIfNoneMatch(headerVal string, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	targetOpaque, ok := extractETagOpaque(etag)
	if !ok {
		return false
	}

	rest := strings.TrimSpace(headerVal)
	if rest == "*" {
		return true
	}

	for rest != "" {
		rest = strings.TrimLeft(rest, " \t,")
		if rest == "" {
			break
		}
		if rest[0] == '*' {
			next := strings.TrimSpace(rest[1:])
			if next == "" || next[0] == ',' {
				return true
			}
		}

		token, tail := consumeETagToken(rest)
		if opaque, valid := extractETagOpaque(token); valid && opaque == targetOpaque {
			return true
		}
		rest = tail
	}
	return false
}

func consumeETagToken(s string) (token string, rest string) {
	start := 0
	if strings.HasPrefix(s, "W/") {
		start = 2
	}
	if start < len(s) && s[start] == '"' {
		if end := strings.IndexByte(s[start+1:], '"'); end >= 0 {
			closeIdx := start + 1 + end + 1
			return s[:closeIdx], s[closeIdx:]
		}
	}
	if comma := strings.IndexByte(s, ','); comma >= 0 {
		return strings.TrimSpace(s[:comma]), s[comma+1:]
	}
	return strings.TrimSpace(s), ""
}

func extractETagOpaque(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "W/")
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", false
	}
	return s[1 : len(s)-1], true
}
