package bungie

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"oneTrick/core/domain"
	"oneTrick/ptr"
	"strconv"
	"strings"
	"time"

	clog "github.com/Shannor/canonical-logger"
)

const (
	bungieErrorCodeSuccess                                     int32 = 1
	bungieErrorCodeSystemDisabled                              int32 = 5
	bungieErrorCodeThrottleLimitExceeded                       int32 = 31
	bungieErrorCodeThrottleLimitExceededMinutes                int32 = 35
	bungieErrorCodeThrottleLimitExceededMomentarily            int32 = 36
	bungieErrorCodeThrottleLimitExceededSeconds                int32 = 37
	bungieErrorCodePerEndpointRequestThrottleExceeded          int32 = 51
	bungieErrorCodePerApplicationThrottleExceeded              int32 = 54
	bungieErrorCodePerApplicationAnonymousThrottleExceeded     int32 = 55
	bungieErrorCodePerApplicationAuthenticatedThrottleExceeded int32 = 56
	bungieErrorCodePerUserThrottleExceeded                     int32 = 57
	bungieErrorCodeWebAuthRequired                             int32 = 99
	bungieErrorCodeDestinyCharacterNotFound                    int32 = 1620
	bungieErrorCodePGCRNotFound                                int32 = 1653
	bungieErrorCodePrivacyRestriction                          int32 = 1665
	bungieErrorCodeDestinyThrottledByGameServer                int32 = 1672
	bungieErrorCodeAPIInvalidOrExpiredKey                      int32 = 2101
	bungieErrorCodeAPIKeyMissing                               int32 = 2102
	bungieErrorCodeApplicationDisabled                         int32 = 2103
	bungieErrorCodeOriginHeaderMismatch                        int32 = 2107
	bungieErrorCodeAccessNotPermittedByScope                   int32 = 2108
)

type bungieEnvelope struct {
	ErrorCode       *int32  `json:"ErrorCode"`
	ThrottleSeconds *int32  `json:"ThrottleSeconds"`
	ErrorStatus     *string `json:"ErrorStatus"`
	Message         *string `json:"Message"`
}

func isAPIKeyErrorCode(code int32) bool {
	switch code {
	case bungieErrorCodeAPIInvalidOrExpiredKey,
		bungieErrorCodeAPIKeyMissing,
		bungieErrorCodeApplicationDisabled,
		bungieErrorCodeOriginHeaderMismatch,
		bungieErrorCodeAccessNotPermittedByScope:
		return true
	default:
		return false
	}
}

func isThrottleErrorCode(code int32) bool {
	switch code {
	case bungieErrorCodeThrottleLimitExceeded,
		bungieErrorCodeThrottleLimitExceededMinutes,
		bungieErrorCodeThrottleLimitExceededMomentarily,
		bungieErrorCodeThrottleLimitExceededSeconds,
		bungieErrorCodePerEndpointRequestThrottleExceeded,
		bungieErrorCodePerApplicationThrottleExceeded,
		bungieErrorCodePerApplicationAnonymousThrottleExceeded,
		bungieErrorCodePerApplicationAuthenticatedThrottleExceeded,
		bungieErrorCodePerUserThrottleExceeded,
		bungieErrorCodeDestinyThrottledByGameServer:
		return true
	default:
		return false
	}
}

func isThrottleEnvelope(env bungieEnvelope) bool {
	if env.ErrorCode != nil && isThrottleErrorCode(*env.ErrorCode) {
		return true
	}
	return env.ThrottleSeconds != nil && *env.ThrottleSeconds > 0
}

// checkBungieResponse inspects both Bungie's JSON envelope (which may carry specific
// ErrorCode values on HTTP 200 or non-200 responses) and the HTTP status code,
// translating Bungie wire errors into domain sentinel errors.
func checkBungieResponse(
	ctx context.Context,
	logGroup string,
	statusCode int,
	body []byte,
	env bungieEnvelope,
) error {
	return checkBungieResponseWithHeaders(ctx, logGroup, statusCode, nil, body, env)
}

func checkBungieResponseWithHeaders(
	ctx context.Context,
	logGroup string,
	statusCode int,
	headers http.Header,
	body []byte,
	env bungieEnvelope,
) error {
	if env.ErrorCode == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &env)
	}

	retryAfterSeconds := extractRetryAfterSeconds(headers, env)

	if env.ErrorCode != nil && *env.ErrorCode != 0 && *env.ErrorCode != bungieErrorCodeSuccess {
		clog.WithGroupField(ctx, logGroup, "bungieErrorCode", *env.ErrorCode)
		switch *env.ErrorCode {
		case bungieErrorCodeSystemDisabled:
			return domain.WithRetryAfter(domain.ErrDestinyUnavailable, retryAfterSeconds)
		case bungieErrorCodePrivacyRestriction:
			return domain.ErrPrivateProfile
		case bungieErrorCodeDestinyCharacterNotFound:
			return domain.ErrDestinyCharacterNotFound
		case bungieErrorCodePGCRNotFound:
			return domain.ErrActivityNotFound
		}
		if isThrottleErrorCode(*env.ErrorCode) {
			return domain.WithRetryAfter(domain.ErrBungieThrottled, retryAfterSeconds)
		}
	}
	if env.ThrottleSeconds != nil && *env.ThrottleSeconds > 0 {
		return domain.WithRetryAfter(domain.ErrBungieThrottled, retryAfterSeconds)
	}

	if statusCode != 0 && statusCode != http.StatusOK {
		clog.WithGroupField(ctx, logGroup, "statusCode", statusCode)
		switch statusCode {
		case http.StatusServiceUnavailable:
			return domain.WithRetryAfter(domain.ErrDestinyUnavailable, retryAfterSeconds)
		case http.StatusTooManyRequests:
			return domain.WithRetryAfter(domain.ErrBungieThrottled, retryAfterSeconds)
		}
		if env.ErrorCode != nil && *env.ErrorCode != 0 && *env.ErrorCode != bungieErrorCodeSuccess {
			return fmt.Errorf("bungie api error %d (%s): %s", *env.ErrorCode, ptr.Deref(env.ErrorStatus), ptr.Deref(env.Message))
		}
		return fmt.Errorf("bungie api request failed with status %d", statusCode)
	}

	if env.ErrorCode != nil && *env.ErrorCode != 0 && *env.ErrorCode != bungieErrorCodeSuccess {
		return fmt.Errorf("bungie api error %d (%s): %s", *env.ErrorCode, ptr.Deref(env.ErrorStatus), ptr.Deref(env.Message))
	}

	return nil
}

func extractRetryAfterSeconds(headers http.Header, env bungieEnvelope) int {
	seconds := 0
	if env.ThrottleSeconds != nil && *env.ThrottleSeconds > 0 {
		seconds = int(*env.ThrottleSeconds)
	}
	if headers != nil {
		if raw := strings.TrimSpace(headers.Get("Retry-After")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				seconds = max(seconds, parsed)
			} else if t, err := http.ParseTime(raw); err == nil {
				if wait := int(math.Ceil(time.Until(t).Seconds())); wait > 0 {
					seconds = max(seconds, wait)
				}
			}
		}
	}
	return seconds
}

func httpResponseHeaders(resp *http.Response) http.Header {
	if resp == nil {
		return nil
	}
	return resp.Header
}
