package user

import (
	"context"
	"oneTrick/core/domain"
	"time"
)

const CharacterRefreshTTL = 6 * time.Hour

var ErrNotFound = domain.ErrUserNotFound

type SearchResult struct {
	IsRecorded            bool
	UserID                string
	BungieNetMembershipID string
	PrimaryMembershipID   string
	PrimaryMembershipType int64
	DisplayName           string
	UniqueName            string
	IconPath              string
	AlternateNames        []string
	Characters            []domain.Character
}

type BackfillResult struct {
	Updated int
	Failed  int
}

type CharacterGateway interface {
	GetCharacters(ctx context.Context, primaryMembershipID int64, membershipType int64) ([]domain.Character, error)
}

type UserSearcher interface {
	SearchUsers(ctx context.Context, prefix string, page int32) ([]domain.BungieUserSearchResult, bool, error)
}

type Store interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
	GetByIDs(ctx context.Context, userIDs []string) ([]domain.User, error)
	GetAll(ctx context.Context) ([]domain.User, error)
	GetByCharacterID(ctx context.Context, characterID string) (domain.User, bool, error)
	FindByPrefix(ctx context.Context, queryLower string, rawTrimmed string) ([]domain.User, error)
	FindByMembershipIDs(ctx context.Context, bungieNetIDs []string, primaryMembershipIDs []string) ([]domain.User, error)
	FindByPartyMembershipIDs(ctx context.Context, membershipIDs []string) ([]domain.User, error)
	FindByCharacterIDs(ctx context.Context, characterIDs []string) ([]domain.User, error)
	Create(ctx context.Context, user domain.User) (domain.User, error)
	UpdateCharacters(ctx context.Context, userID string, characters []domain.Character, characterIDs []string, updatedAt time.Time) error
	UpdateSearchFields(ctx context.Context, userID string, displayNameLower string, uniqueNameLower string) error
}
