package domain

import "errors"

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
	ErrInvalidSnapshotFocus     = errors.New("invalid focus")
	ErrSessionNotFound          = errors.New("session not found")
	ErrSessionUnauthorized      = errors.New("unauthorized")
)
