package domain

import "testing"

func TestBungieAccountIsEmpty(t *testing.T) {
	if !(BungieAccount{}).IsEmpty() {
		t.Fatal("expected zero-value BungieAccount to be empty")
	}
	if (BungieAccount{DisplayName: "Guardian"}).IsEmpty() != true {
		t.Fatal("expected BungieAccount without BungieNet ID or Destiny memberships to be empty")
	}
	if (BungieAccount{BungieNetMembershipID: "bnet-1"}).IsEmpty() {
		t.Fatal("expected BungieAccount with BungieNetMembershipID not to be empty")
	}
	if (BungieAccount{DestinyMemberships: []Membership{{ID: "123", Type: 3}}}).IsEmpty() {
		t.Fatal("expected BungieAccount with DestinyMemberships not to be empty")
	}
}

func TestBungieAccountResolveUser(t *testing.T) {
	t.Run("matches cross-save primary membership and falls back to primary membership displayName", func(t *testing.T) {
		u, mType := (BungieAccount{
			PrimaryMembershipID: "mem-steam",
			DestinyMemberships: []Membership{
				{ID: "", Type: 1, DisplayName: "IgnoredEmptyID"},
				{ID: "mem-invalid-type", Type: 0, DisplayName: "IgnoredZeroType"},
				{ID: "mem-xbox", Type: 1, DisplayName: "XboxName"},
				{ID: "mem-steam", Type: 3, DisplayName: "SteamName"},
			},
		}).ResolveUser("bnet-fallback")

		if u.MemberID != "bnet-fallback" || u.PrimaryMembershipID != "mem-steam" || mType != 3 || u.DisplayName != "SteamName" || len(u.Memberships) != 2 {
			t.Fatalf("unexpected resolved user: %+v mType=%d", u, mType)
		}
	})

	t.Run("falls back to first membership displayName when primary membership has blank displayName", func(t *testing.T) {
		u, mType := (BungieAccount{
			PrimaryMembershipID: "mem-steam",
			DestinyMemberships: []Membership{
				{ID: "mem-xbox", Type: 1, DisplayName: "XboxName"},
				{ID: "mem-steam", Type: 3, DisplayName: ""},
			},
		}).ResolveUser("bnet-fallback")

		if u.PrimaryMembershipID != "mem-steam" || mType != 3 || u.DisplayName != "XboxName" {
			t.Fatalf("unexpected resolved user: %+v mType=%d", u, mType)
		}
	})

	t.Run("falls back to first valid membership when primary membership is not set", func(t *testing.T) {
		u, mType := (BungieAccount{
			BungieNetMembershipID: "bnet-1",
			DisplayName:           "Guardian",
			UniqueName:            "Guardian#1234",
			DestinyMemberships: []Membership{
				{ID: "mem-psn", Type: 2, DisplayName: "PSNName"},
				{ID: "mem-steam", Type: 3, DisplayName: "SteamName"},
			},
		}).ResolveUser("ignored-fallback")

		if u.MemberID != "bnet-1" || u.PrimaryMembershipID != "mem-psn" || mType != 2 || u.DisplayName != "Guardian" || u.UniqueName != "Guardian#1234" {
			t.Fatalf("unexpected fallback user: %+v mType=%d", u, mType)
		}
	})

	t.Run("resets both primary membership ID and type to first valid membership when primary ID is absent from list", func(t *testing.T) {
		u, mType := (BungieAccount{
			BungieNetMembershipID: "bnet-2",
			PrimaryMembershipID:   "mem-stale",
			DestinyMemberships: []Membership{
				{ID: "mem-steam", Type: 3, DisplayName: "SteamName"},
			},
		}).ResolveUser("ignored")

		if u.PrimaryMembershipID != "mem-steam" || mType != 3 || u.DisplayName != "SteamName" {
			t.Fatalf("expected primary=mem-steam mType=3 displayName=SteamName, got primary=%q mType=%d displayName=%q", u.PrimaryMembershipID, mType, u.DisplayName)
		}
	})

	t.Run("returns empty memberships and zero type when no valid destiny memberships exist", func(t *testing.T) {
		u, mType := (BungieAccount{
			BungieNetMembershipID: "bnet-3",
			DisplayName:           "NoDestiny",
		}).ResolveUser("ignored")

		if u.PrimaryMembershipID != "" || mType != 0 || len(u.Memberships) != 0 {
			t.Fatalf("expected no destiny membership, got %+v mType=%d", u, mType)
		}
	})
}
