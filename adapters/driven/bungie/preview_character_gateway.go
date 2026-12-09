package bungie

import (
	"context"
	"fmt"
	"oneTrick/core/auth"
	"oneTrick/core/domain"
	"strconv"
)

// Preview fixtures use synthetic Steam membership IDs.
const (
	PreviewGuardianMembershipID int64 = 4611686019000000001
	PreviewRegularMembershipID  int64 = 4611686019000000011
	PreviewVeteranMembershipID  int64 = 4611686019000000021
	PreviewMembershipType       int64 = 3
)

type previewCharacterUserReader interface {
	GetUser(ctx context.Context, lookupID string) (domain.User, error)
}

// PreviewCharacterGateway resolves synthetic memberships from the sandbox.
type PreviewCharacterGateway struct {
	live  auth.CharacterGateway
	users previewCharacterUserReader
}

func NewPreviewCharacterGateway(live auth.CharacterGateway, users previewCharacterUserReader) *PreviewCharacterGateway {
	return &PreviewCharacterGateway{live: live, users: users}
}

func (g *PreviewCharacterGateway) GetCharacters(ctx context.Context, membershipID, membershipType int64) ([]domain.Character, error) {
	if membershipType == PreviewMembershipType {
		switch membershipID {
		case PreviewGuardianMembershipID, PreviewRegularMembershipID, PreviewVeteranMembershipID:
			profile, err := g.users.GetUser(ctx, strconv.FormatInt(membershipID, 10))
			if err != nil {
				return nil, fmt.Errorf("read preview character fixture: %w", err)
			}
			return profile.Characters, nil
		}
	}
	return g.live.GetCharacters(ctx, membershipID, membershipType)
}
