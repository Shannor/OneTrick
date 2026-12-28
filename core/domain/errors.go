package domain

import (
	"errors"
	"fmt"
)

var (
	ErrDestinyUnavailable       = errors.New("destiny 2 servers unavailable")
	ErrPrivateProfile           = errors.New("destiny profile component is private")
	ErrBungieThrottled          = errors.New("bungie api request throttled")
	ErrInvalidCredentials       = errors.New("invalid or expired oauth credentials")
	ErrDestinyCharacterNotFound = errors.New("destiny character not found")
	ErrActivityNotFound         = errors.New("activity not found")
	ErrInvalidActivityID        = errors.New("invalid activity id")
	ErrUserNotFound             = errors.New("user not found")
	ErrAggregateNotFound        = errors.New("aggregate not found")
	ErrSnapshotNotFound         = errors.New("snapshot not found")
	ErrSnapshotUnauthorized     = errors.New("unauthorized")
	ErrInvalidSnapshotMerge     = errors.New("invalid merge")
	ErrInvalidSnapshotRestore   = errors.New("invalid restore")
	ErrInvalidSnapshotFocus     = errors.New("invalid focus")
	ErrSnapshotRevisionConflict = errors.New("snapshot modified concurrently")
	ErrSessionNotFound          = errors.New("session not found")
	ErrSessionUnauthorized      = errors.New("unauthorized")
	ErrSessionRevisionConflict  = errors.New("session modified concurrently")
)

type RetryAfterError struct {
	Err               error
	RetryAfterSeconds int
}

func (e RetryAfterError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("retry after %ds", e.RetryAfterSeconds)
	}
	if e.RetryAfterSeconds > 0 {
		return fmt.Sprintf("%s (retry after %ds)", e.Err.Error(), e.RetryAfterSeconds)
	}
	return e.Err.Error()
}

func (e RetryAfterError) Unwrap() error {
	return e.Err
}

func WithRetryAfter(err error, seconds int) error {
	if err == nil || seconds <= 0 {
		return err
	}
	return RetryAfterError{
		Err:               err,
		RetryAfterSeconds: seconds,
	}
}

func RetryAfterSeconds(err error) (int, bool) {
	ra, ok := errors.AsType[RetryAfterError](err)
	if !ok || ra.RetryAfterSeconds <= 0 {
		return 0, false
	}
	return ra.RetryAfterSeconds, true
}
