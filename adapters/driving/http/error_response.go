package httpadapter

import (
	"context"
	"errors"
	"net/http"

	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
	"github.com/gin-gonic/gin"
)

// GinValidationErrorHandler writes errors rejected by the OpenAPI request validator.
func GinValidationErrorHandler(c *gin.Context, message string, status int) {
	writeRequestError(c, "validate-request", errors.New(message), status, "error")
}

// GinParamErrorHandler writes errors rejected by the generated parameter binder.
func GinParamErrorHandler(c *gin.Context, err error, status int) {
	writeRequestError(c, "bind-request-params", err, status, "msg")
}

func writeRequestError(c *gin.Context, event string, err error, status int, legacyField string) {
	_ = clog.Run(c.Request.Context(), event, func(context.Context) error { return err })
	message := err.Error()
	body := gin.H{legacyField: message}
	if status == http.StatusBadRequest {
		body["message"] = message
		body["status"] = api.ErrUnknownError
	}
	c.AbortWithStatusJSON(status, body)
}

// ToAPIInternalError records the cause in the request log and returns a public error body.
func ToAPIInternalError(ctx context.Context, err error) api.OneTrickError {
	clog.WithGroupField(ctx, "response", "cause", err.Error())
	return api.OneTrickError{
		Message: "Internal server error",
		Status:  api.ErrInternalSystemDown,
	}
}
