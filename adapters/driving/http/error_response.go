package httpadapter

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
	"github.com/gin-gonic/gin"
)

// GinValidationErrorHandler writes errors rejected by the OpenAPI request validator.
func GinValidationErrorHandler(c *gin.Context, message string, status int) {
	// gin-middleware v1 reports rejected security requirements as 400 with this prefix.
	if status == http.StatusBadRequest && strings.HasPrefix(message, "error in openapi3filter.SecurityRequirementsError:") && usesOwnerRouteUnauthorized(c) {
		writeRequestError(c, "validate-request", errors.New("Authentication required"), http.StatusUnauthorized, "error")
		return
	}
	writeRequestError(c, "validate-request", errors.New(message), status, "error")
}

func usesOwnerRouteUnauthorized(c *gin.Context) bool {
	switch c.FullPath() {
	case "/users/:userId/characters/:characterId/baseline",
		"/users/:userId/characters/:characterId/equipped-build",
		"/users/:userId/characters/:characterId/loadout-comparison",
		"/users/:userId/characters/:characterId/merged-loadouts",
		"/snapshots/:snapshotId/merged-sources":
		return c.Request.Method == http.MethodGet
	case "/users/:userId/characters/:characterId/goals":
		return c.Request.Method == http.MethodGet || c.Request.Method == http.MethodPost
	case "/users/:userId/characters/:characterId/goals/:goalId":
		return c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodDelete
	case "/snapshots/:snapshotId/focus":
		return c.Request.Method == http.MethodPut
	case "/snapshots/:snapshotId/restore",
		"/snapshots/:snapshotId/make-primary":
		return c.Request.Method == http.MethodPost
	default:
		return false
	}
}

// GinParamErrorHandler writes errors rejected by the generated parameter binder.
func GinParamErrorHandler(c *gin.Context, err error, status int) {
	writeRequestError(c, "bind-request-params", err, status, "msg")
}

func writeRequestError(c *gin.Context, event string, err error, status int, legacyField string) {
	_ = clog.Run(c.Request.Context(), event, func(context.Context) error { return err })
	if c.FullPath() == "/users/:userId/characters/:characterId/telemetry" {
		c.Header("Cache-Control", "no-store")
	}
	message := err.Error()
	body := gin.H{legacyField: message}
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		body["message"] = message
		body["status"] = api.ErrUnknownError
	}
	c.AbortWithStatusJSON(status, body)
}

// ToAPIInternalError records the cause in the request log and returns a public error body.
func ToAPIInternalError(ctx context.Context, err error) api.OneTrickError {
	clog.Group(ctx, "response").Set("cause", err.Error())
	return api.OneTrickError{
		Message: "Internal server error",
		Status:  api.ErrInternalSystemDown,
	}
}
