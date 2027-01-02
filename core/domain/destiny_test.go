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

func TestBaseItemInfoStateHelpers(t *testing.T) {
	tests := []struct {
		name               string
		state              *int32
		wantMasterwork     bool
		wantCrafted        bool
		wantHighlightedObj bool
		wantEnhanced       bool
	}{
		{name: "nil state", state: nil},
		{name: "none", state: new(ItemStateNone)},
		{name: "locked only", state: new(ItemStateLocked)},
		{name: "masterwork", state: new(ItemStateMasterwork), wantMasterwork: true},
		{name: "crafted", state: new(ItemStateCrafted), wantCrafted: true},
		{name: "highlighted objective", state: new(ItemStateHighlightedObjective), wantHighlightedObj: true},
		{name: "enhanced", state: new(ItemStateEnhanced), wantEnhanced: true},
		{
			name:               "combined bitmask",
			state:              new(ItemStateLocked | ItemStateMasterwork | ItemStateCrafted | ItemStateHighlightedObjective | ItemStateEnhanced),
			wantMasterwork:     true,
			wantCrafted:        true,
			wantHighlightedObj: true,
			wantEnhanced:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info := BaseItemInfo{State: tc.state}
			if info.IsMasterwork() != tc.wantMasterwork ||
				info.IsCrafted() != tc.wantCrafted ||
				info.IsHighlightedObjective() != tc.wantHighlightedObj ||
				info.IsEnhanced() != tc.wantEnhanced {
				t.Fatalf(
					"state=%v got (mw=%v crafted=%v hl=%v enh=%v), want (mw=%v crafted=%v hl=%v enh=%v)",
					tc.state,
					info.IsMasterwork(), info.IsCrafted(), info.IsHighlightedObjective(), info.IsEnhanced(),
					tc.wantMasterwork, tc.wantCrafted, tc.wantHighlightedObj, tc.wantEnhanced,
				)
			}
		})
	}
}

func TestCloneBaseItemInfoCopiesStateAndGearTier(t *testing.T) {
	orig := BaseItemInfo{
		Name:     "Rose",
		State:    new(ItemStateMasterwork | ItemStateEnhanced),
		GearTier: new(int32(5)),
		StyleBasicInfo: &BaseItemInfo{
			Name:     "Ornament",
			State:    new(ItemStateCrafted),
			GearTier: new(int32(3)),
		},
	}
	cp := cloneBaseItemInfo(orig)
	if cp.State == orig.State || *cp.State != *orig.State {
		t.Fatalf("expected cloned State pointer with value %d, got %p/%v", *orig.State, cp.State, cp.State)
	}
	if cp.GearTier == orig.GearTier || *cp.GearTier != *orig.GearTier {
		t.Fatalf("expected cloned GearTier pointer with value %d, got %p/%v", *orig.GearTier, cp.GearTier, cp.GearTier)
	}
	*cp.State = ItemStateNone
	*cp.GearTier = 1
	if *orig.State != (ItemStateMasterwork|ItemStateEnhanced) || *orig.GearTier != 5 {
		t.Fatal("mutating clone modified original pointers")
	}
	if cp.StyleBasicInfo == nil || cp.StyleBasicInfo.State == orig.StyleBasicInfo.State || *cp.StyleBasicInfo.GearTier != 3 {
		t.Fatalf("expected nested StyleBasicInfo pointers cloned, got %+v", cp.StyleBasicInfo)
	}
}
