package httpadapter

import (
	"context"
	"oneTrick/core/domain"
)

// OAuthClient, CharacterReader, and ItemManifestLookup are temporary driving-layer consumer ports
// until Login/RefreshToken move into core/auth (OT-27) and BackfillSnapshotInfo moves into core/snapshot (OT-29).
type OAuthClient interface {
	ExchangeCode(ctx context.Context, code string) (domain.OAuthToken, error)
	RefreshAccessToken(ctx context.Context, refreshToken string) (domain.OAuthToken, error)
	GetCurrentAccount(ctx context.Context, accessToken string) (domain.BungieAccount, error)
}

type CharacterReader interface {
	GetCharacters(ctx context.Context, primaryMembershipID int64, membershipType int64) ([]domain.Character, error)
}

type ItemManifestLookup interface {
	GetItem(ctx context.Context, id int64) (domain.ItemManifest, bool, error)
}
