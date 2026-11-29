package httpadapter

import (
	"oneTrick/core/domain"
	"testing"
)

func TestDestinyConverters(t *testing.T) {
	chars := ToAPICharacters([]domain.Character{{ID: "c-1", Class: "Hunter", Light: 2010}})
	if len(chars) != 1 || chars[0].Id != "c-1" || chars[0].Class != "Hunter" {
		t.Fatalf("unexpected converted characters: %+v", chars)
	}

	u, mType := ToUserFromBungieAccount(domain.BungieAccount{
		PrimaryMembershipID: "mem-steam",
		DestinyMemberships: []domain.Membership{
			{ID: "", Type: 1, DisplayName: "Ignored"},
			{ID: "mem-xbox", Type: 1, DisplayName: "XboxName"},
			{ID: "mem-steam", Type: 3, DisplayName: "SteamName"},
		},
	}, "bnet-fallback")
	if u.MemberID != "bnet-fallback" || u.PrimaryMembershipID != "mem-steam" || mType != 3 || u.DisplayName != "XboxName" || len(u.Memberships) != 2 {
		t.Fatalf("unexpected converted user: %+v mType=%d", u, mType)
	}

	uFallback, mTypeFallback := ToUserFromBungieAccount(domain.BungieAccount{
		BungieNetMembershipID: "bnet-1",
		DisplayName:           "Guardian",
		DestinyMemberships: []domain.Membership{
			{ID: "mem-psn", Type: 2, DisplayName: "PSNName"},
		},
	}, "ignored")
	if uFallback.MemberID != "bnet-1" || uFallback.PrimaryMembershipID != "mem-psn" || mTypeFallback != 2 || uFallback.DisplayName != "Guardian" {
		t.Fatalf("unexpected fallback user: %+v mType=%d", uFallback, mTypeFallback)
	}
}
