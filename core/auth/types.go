package auth

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"time"
)

var (
	ErrInvalidCredentials  = domain.ErrInvalidCredentials
	ErrNoDestinyMembership = errors.New("user has no destiny memberships linked")
	ErrDestinyUnavailable  = domain.ErrDestinyUnavailable
	ErrBungieThrottled     = domain.ErrBungieThrottled
	ErrUserNotFound        = domain.ErrUserNotFound
)

type Result struct {
	Token               domain.OAuthToken
	UserID              string
	PrimaryMembershipID string
	IsNewUser           bool
	IssuedAt            time.Time
}

type OAuthGateway interface {
	ExchangeCode(ctx context.Context, code string) (domain.OAuthToken, error)
	RefreshAccessToken(ctx context.Context, refreshToken string) (domain.OAuthToken, error)
	GetCurrentAccount(ctx context.Context, accessToken string) (domain.BungieAccount, error)
}

type CharacterGateway interface {
	GetCharacters(ctx context.Context, primaryMembershipID int64, membershipType int64) ([]domain.Character, error)
}

type UserAccountStore interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
	CreateUser(ctx context.Context, u domain.User) (domain.User, error)
	UpdateSearchFields(ctx context.Context, userID string, displayName string, uniqueName string) error
}
