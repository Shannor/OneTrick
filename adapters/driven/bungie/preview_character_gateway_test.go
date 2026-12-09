package bungie

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"strconv"
	"testing"
)

type previewUserLookup func(context.Context, string) (domain.User, error)

func (f previewUserLookup) GetUser(ctx context.Context, id string) (domain.User, error) {
	return f(ctx, id)
}

type previewLiveCharacters func(context.Context, int64, int64) ([]domain.Character, error)

func (f previewLiveCharacters) GetCharacters(ctx context.Context, membershipID, membershipType int64) ([]domain.Character, error) {
	return f(ctx, membershipID, membershipType)
}

func TestPreviewCharacterGatewayReadsSeededCharacters(t *testing.T) {
	for _, membership := range []int64{PreviewGuardianMembershipID, PreviewRegularMembershipID, PreviewVeteranMembershipID} {
		lookupID := strconv.FormatInt(membership, 10)
		t.Run(lookupID, func(t *testing.T) {
			users := previewUserLookup(func(_ context.Context, id string) (domain.User, error) {
				if id != lookupID {
					t.Fatalf("lookup ID = %q, want %q", id, lookupID)
				}
				return domain.User{Characters: []domain.Character{{ID: "seeded-character", Class: "Hunter"}}}, nil
			})
			gateway := NewPreviewCharacterGateway(nil, users)
			chars, err := gateway.GetCharacters(t.Context(), membership, PreviewMembershipType)
			if err != nil || len(chars) != 1 || chars[0].ID != "seeded-character" {
				t.Fatalf("GetCharacters = %v, %v", chars, err)
			}
		})
	}
}

func TestPreviewCharacterGatewayDelegatesOtherMemberships(t *testing.T) {
	for _, tc := range []struct{ membershipID, membershipType int64 }{
		{123, PreviewMembershipType},
		{PreviewVeteranMembershipID, 1},
	} {
		live := previewLiveCharacters(func(_ context.Context, id, kind int64) ([]domain.Character, error) {
			if id != tc.membershipID || kind != tc.membershipType {
				t.Fatalf("live membership = (%d, %d), want %+v", id, kind, tc)
			}
			return []domain.Character{{ID: "live-character"}}, nil
		})
		gateway := NewPreviewCharacterGateway(live, nil)
		chars, err := gateway.GetCharacters(t.Context(), tc.membershipID, tc.membershipType)
		if err != nil || len(chars) != 1 || chars[0].ID != "live-character" {
			t.Fatalf("GetCharacters = %v, %v", chars, err)
		}
	}
}

func TestPreviewCharacterGatewayDoesNotFetchMissingFixturesFromBungie(t *testing.T) {
	users := previewUserLookup(func(context.Context, string) (domain.User, error) {
		return domain.User{}, domain.ErrUserNotFound
	})
	gateway := NewPreviewCharacterGateway(nil, users)
	if _, err := gateway.GetCharacters(t.Context(), PreviewGuardianMembershipID, PreviewMembershipType); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("GetCharacters error = %v, want ErrUserNotFound", err)
	}
}
