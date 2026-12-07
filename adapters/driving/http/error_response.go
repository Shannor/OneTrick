package httpadapter

import (
	"context"

	"oneTrick/api"

	clog "github.com/Shannor/canonical-logger"
)

// ToAPIInternalError records the cause in the request log and returns a public error body.
func ToAPIInternalError(ctx context.Context, err error) api.OneTrickError {
	clog.WithGroupField(ctx, "response", "cause", err.Error())
	return api.OneTrickError{
		Message: "Internal server error",
		Status:  api.ErrInternalSystemDown,
	}
}
