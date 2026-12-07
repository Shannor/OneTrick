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
	validationErr := errors.New(message)
	_ = clog.Run(c.Request.Context(), "validate-request", func(context.Context) error {
		return validationErr
	})

	if status == http.StatusBadRequest {
		c.AbortWithStatusJSON(status, struct {
			api.OneTrickError
			Error string `json:"error"`
		}{
			OneTrickError: api.OneTrickError{Message: message, Status: api.ErrUnknownError},
			Error:         message,
		})
		return
	}
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

// ToAPIInternalError records the cause in the request log and returns a public error body.
func ToAPIInternalError(ctx context.Context, err error) api.OneTrickError {
	clog.WithGroupField(ctx, "response", "cause", err.Error())
	return api.OneTrickError{
		Message: "Internal server error",
		Status:  api.ErrInternalSystemDown,
	}
}
