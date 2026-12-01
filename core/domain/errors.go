package domain

import "errors"

var (
	ErrDestinyUnavailable = errors.New("destiny 2 servers unavailable")
	ErrPrivateProfile     = errors.New("destiny profile component is private")
	ErrBungieThrottled    = errors.New("bungie api request throttled")
	ErrInvalidCredentials = errors.New("invalid or expired oauth credentials")
	ErrActivityNotFound   = errors.New("activity not found")
	ErrInvalidActivityID  = errors.New("invalid activity id")
	ErrUserNotFound       = errors.New("user not found")
	ErrAggregateNotFound  = errors.New("aggregate not found")
)
