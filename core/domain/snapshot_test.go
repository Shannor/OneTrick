package domain_test

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"strconv"
	"testing"
	"time"
)

func makeTestLoadout(kinInst string, kinHash int64, enInst string, enHash int64, subHash int64, powInst string, powHash int64) domain.Loadout {
	return domain.Loadout{
		inventory.KineticKey: {
			InstanceID: kinInst,
			ItemHash:   kinHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: kinInst, ItemHash: kinHash},
				Perks:    []domain.Perk{{Hash: 101}, {Hash: 102}},
			},
		},
		inventory.EnergyKey: {
			InstanceID: enInst,
			ItemHash:   enHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: enInst, ItemHash: enHash},
				Perks:    []domain.Perk{{Hash: 201}},
			},
		},
		inventory.SubClassKey: {
			InstanceID: "sub-inst",
			ItemHash:   subHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "sub-inst", ItemHash: subHash},
			},
		},
		inventory.PowerKey: {
			InstanceID: powInst,
			ItemHash:   powHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: powInst, ItemHash: powHash},
				Perks:    []domain.Perk{{Hash: 301}},
			},
		},
	}
}

func TestLoadoutHashAndLegacyHash(t *testing.T) {
	l1 := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	l2 := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	kin := l2[inventory.KineticKey]
	kin.Details.Perks = []domain.Perk{{Hash: 102}, {Hash: 101}}
	l2[inventory.KineticKey] = kin

	h1, err := l1.Hash()
	if err != nil || h1 == "" {
		t.Fatalf("Hash() error = %v, hash = %q", err, h1)
	}
	h2, err := l2.Hash()
	if err != nil {
		t.Fatalf("Hash() error = %v", err)
	}
	if h1 != h2 {
		t.Fatalf("expected deterministic hash across perk ordering: %q vs %q", h1, h2)
	}

	legacyLoadout := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	for k, item := range legacyLoadout {
		if item.ItemHash != 0 {
			item.InstanceID = strconv.FormatInt(item.ItemHash, 10)
			legacyLoadout[k] = item
		}
	}
	legacyFromCanonical, err := l1.LegacyHash()
	if err != nil {
		t.Fatalf("LegacyHash() error = %v", err)
	}
	directLegacyHash, err := legacyLoadout.Hash()
	if err != nil {
		t.Fatalf("Hash() on legacy loadout error = %v", err)
	}
	if legacyFromCanonical != directLegacyHash {
		t.Fatalf("expected LegacyHash (%q) to equal historical server-tick Hash (%q)", legacyFromCanonical, directLegacyHash)
	}
	if legacyFromCanonical == h1 {
		t.Fatalf("expected LegacyHash to differ from canonical Hash when InstanceID != ItemHash")
	}

	// Toggling an active weapon trait socket plug must produce a distinct Hash even
	// when InstanceID and Details.Perks stay identical, while PreTraitHash stays equal.
	socketedA := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	kinA := socketedA[inventory.KineticKey]
	kinA.Details.HasSockets = true
	kinA.Details.Sockets = []domain.Socket{
		{PlugHash: 201, Name: "Slideshot", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: 202, Name: "Kill Clip", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
	}
	socketedA[inventory.KineticKey] = kinA

	socketedAReordered := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	kinAReordered := socketedAReordered[inventory.KineticKey]
	kinAReordered.Details.HasSockets = true
	kinAReordered.Details.Sockets = []domain.Socket{
		{PlugHash: 202, Name: "Kill Clip", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: 201, Name: "Slideshot", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
	}
	socketedAReordered[inventory.KineticKey] = kinAReordered

	socketedB := makeTestLoadout("kin-64", 1001, "en-64", 2002, 3003, "pow-64", 4004)
	kinB := socketedB[inventory.KineticKey]
	kinB.Details.HasSockets = true
	kinB.Details.Sockets = []domain.Socket{
		{PlugHash: 201, Name: "Slideshot", ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
		{PlugHash: 203, Name: "Precision Instrument", ItemTypeDisplayName: "Enhanced Trait", IsEnabled: new(true), IsVisible: new(true)},
	}
	socketedB[inventory.KineticKey] = kinB

	hashA, err := socketedA.Hash()
	if err != nil {
		t.Fatalf("socketedA.Hash() error = %v", err)
	}
	hashAReordered, err := socketedAReordered.Hash()
	if err != nil {
		t.Fatalf("socketedAReordered.Hash() error = %v", err)
	}
	hashB, err := socketedB.Hash()
	if err != nil {
		t.Fatalf("socketedB.Hash() error = %v", err)
	}
	if hashA != hashAReordered {
		t.Fatalf("expected deterministic hash across trait socket order: %q vs %q", hashA, hashAReordered)
	}
	if hashA == hashB {
		t.Fatalf("expected toggled weapon trait socket plug to produce distinct Hash (%q)", hashA)
	}
	preA, _ := socketedA.PreTraitHash()
	preB, _ := socketedB.PreTraitHash()
	if preA != preB || preA != h1 {
		t.Fatalf("expected PreTraitHash to match pre-trait canonical hash: preA=%q preB=%q h1=%q", preA, preB, h1)
	}
	if !socketedA.SameWeaponTraitPerks(socketedAReordered) {
		t.Fatal("expected SameWeaponTraitPerks true for reordered identical traits")
	}
	if socketedA.SameWeaponTraitPerks(socketedB) {
		t.Fatal("expected SameWeaponTraitPerks false for toggled trait")
	}
	if l1.SameWeaponTraitPerks(socketedA) {
		t.Fatal("expected SameWeaponTraitPerks false when legacy loadout lacks trait sockets")
	}
}

func TestEffectiveInstanceIDAndCanMerge(t *testing.T) {
	backendItem := domain.ItemSnapshot{
		InstanceID: "999000111",
		ItemHash:   12345,
		Details:    domain.ItemProperties{BaseInfo: domain.BaseItemInfo{InstanceID: "999000111"}},
	}
	if got := backendItem.EffectiveInstanceID(); got != "999000111" {
		t.Fatalf("expected 999000111, got %q", got)
	}

	serverTickItem := domain.ItemSnapshot{
		InstanceID: "12345",
		ItemHash:   12345,
		Details:    domain.ItemProperties{BaseInfo: domain.BaseItemInfo{InstanceID: "999000111"}},
	}
	if got := serverTickItem.EffectiveInstanceID(); got != "999000111" {
		t.Fatalf("expected BaseInfo.InstanceID 999000111 over itemHash string, got %q", got)
	}

	snapA := domain.CharacterSnapshot{
		Loadout: makeTestLoadout("kin-1", 1001, "en-1", 2002, 3003, "pow-1", 4004),
	}
	snapB := domain.CharacterSnapshot{
		Loadout: makeTestLoadout("kin-1", 1001, "en-1", 2002, 3003, "pow-999", 9999),
	}
	kinB := snapB.Loadout[inventory.KineticKey]
	kinB.InstanceID = "1001"
	snapB.Loadout[inventory.KineticKey] = kinB

	if !snapA.CanMerge(snapB) {
		t.Fatalf("expected snapshots with matching Kinetic/Energy effective instance IDs and Subclass hash to merge")
	}

	snapDiffSubclass := domain.CharacterSnapshot{
		Loadout: makeTestLoadout("kin-1", 1001, "en-1", 2002, 9999, "pow-1", 4004),
	}
	if snapA.CanMerge(snapDiffSubclass) {
		t.Fatalf("expected different subclass hash to block merge")
	}
}

func TestSnapshotOwnershipAndArchiveHelpers(t *testing.T) {
	active := domain.CharacterSnapshot{ID: "s1", UserID: "u1", CharacterID: "c1"}
	if active.IsArchived() {
		t.Fatalf("expected active snapshot not to be archived")
	}
	if !active.IsActiveFor("u1", "c1") {
		t.Fatalf("expected active snapshot to be active for u1/c1")
	}
	if active.BelongsTo("u2", "c1") {
		t.Fatalf("expected BelongsTo false for different user")
	}

	archived := active
	archived.MergedIntoID = "target-1"
	if !archived.IsArchived() {
		t.Fatalf("expected MergedIntoID to mark snapshot archived")
	}
	if archived.IsActiveFor("u1", "c1") {
		t.Fatalf("expected archived snapshot not to be active")
	}
}

func TestLoadoutWithManifestInfo(t *testing.T) {
	loadout := makeTestLoadout("kin-1", 1001, "en-1", 2002, 3003, "pow-1", 4004)
	setHash := int64(777)
	updated, failed := loadout.WithManifestInfo(func(itemHash int64) (domain.ItemManifest, bool) {
		if itemHash == 1001 {
			return domain.ItemManifest{
				Hash:                       1001,
				ItemTypeDisplayName:        "Hand Cannon",
				ItemTypeAndTierDisplayName: "Exotic Hand Cannon",
				TierTypeName:               "Exotic",
				TierType:                   6,
				EquipableItemSetHash:       &setHash,
			}, true
		}
		return domain.ItemManifest{}, false
	})
	if failed != 3 {
		t.Fatalf("expected 3 failed lookups, got %d", failed)
	}
	gotKin := updated[inventory.KineticKey].Details.BaseInfo
	if gotKin.ItemTypeDisplayName != "Hand Cannon" || gotKin.TierType != 6 || gotKin.EquipableItemSetHash == nil || *gotKin.EquipableItemSetHash != 777 {
		t.Fatalf("unexpected backfilled BaseInfo: %+v", gotKin)
	}
	if loadout[inventory.KineticKey].Details.BaseInfo.ItemTypeDisplayName != "" {
		t.Fatalf("expected original loadout to remain unmutated")
	}
}

func TestEnrichPerformance(t *testing.T) {
	snap := domain.CharacterSnapshot{
		Loadout: makeTestLoadout("kin-1", 1001, "en-1", 2002, 3003, "pow-1", 4004),
	}
	perf := domain.Performance{
		Weapons: map[string]domain.WeaponMetrics{
			"1001": {
				ReferenceID: 1001,
				HasDisplay:  true,
				Display:     domain.WeaponDisplay{Name: "Ace of Spades"},
				Stats: map[string]domain.UniqueStatValue{
					"uniqueWeaponKills": {Basic: domain.StatValuePair{Value: 12, Present: true}},
				},
			},
			"unattributed": {Stats: map[string]domain.UniqueStatValue{
				"uniqueWeaponKills": {Basic: domain.StatValuePair{Value: 2, Present: true}},
			}},
		},
	}

	enriched := snap.EnrichPerformance(perf)
	unnamedKills, known := enriched.Weapons["unattributed"].KillTally()
	if len(enriched.Weapons) != 2 || !known || unnamedKills.Kills != 2 {
		t.Fatalf("expected enrichment to retain kills without an item hash: %+v", enriched.Weapons)
	}
	w := enriched.Weapons["1001"]
	if w.Properties == nil || w.Properties.BaseInfo.InstanceID != "kin-1" {
		t.Fatalf("expected weapon properties attached from snapshot loadout, got %+v", w.Properties)
	}
	if !w.HasDisplay || w.Display.Name != "Ace of Spades" {
		t.Fatalf("expected weapon display preserved, got %+v", w.Display)
	}
	if perf.Weapons["1001"].Properties != nil {
		t.Fatalf("expected input performance not to be mutated")
	}
}

func TestMatchBestFitHistory(t *testing.T) {
	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	if _, conf, ok := domain.MatchBestFitHistory(nil, base, nil); ok || conf != domain.ConfidenceNotFound {
		t.Fatalf("expected empty histories -> ConfidenceNotFound, got ok=%v conf=%s", ok, conf)
	}

	histories := []domain.HistoryEntry{
		{ID: "h-far", ParentID: "s-far", Timestamp: base.Add(-20 * time.Minute), Meta: domain.HistoryMeta{KineticID: "100", EnergyID: "200", PowerID: "300"}},
		{ID: "h-near", ParentID: "s-near", Timestamp: base.Add(-5 * time.Minute), Meta: domain.HistoryMeta{KineticID: "100", EnergyID: "200", PowerID: "999"}},
	}

	if _, conf, ok := domain.MatchBestFitHistory(histories, base, map[string]domain.WeaponMetrics{"888": {ReferenceID: 888}}); ok || conf != domain.ConfidenceNoMatch {
		t.Fatalf("expected unmatched weapons -> ConfidenceNoMatch, got ok=%v conf=%s", ok, conf)
	}

	best, conf, ok := domain.MatchBestFitHistory(histories, base, map[string]domain.WeaponMetrics{
		"100": {ReferenceID: 100},
		"200": {ReferenceID: 200},
	})
	if !ok || conf != domain.ConfidenceHigh || best.ID != "h-near" {
		t.Fatalf("expected tie-break to pick closer h-near with High confidence, got id=%q conf=%s ok=%v", best.ID, conf, ok)
	}
}

func TestSelectHistoryMeta(t *testing.T) {
	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	matchTime := base.Add(10 * time.Minute)
	weapons := map[string]domain.WeaponMetrics{
		"100": {ReferenceID: 100},
		"200": {ReferenceID: 200},
		"300": {ReferenceID: 300},
	}

	metaWith := func(kin, en, pow string, state, tier int32) domain.HistoryMeta {
		return domain.HistoryMeta{
			KineticID: kin,
			EnergyID:  en,
			PowerID:   pow,
			Items: map[string]domain.ItemStateMeta{
				kin: {State: new(state), GearTier: new(tier)},
			},
		}
	}

	t.Run("prefers latest compatible capture at or before match when later capture is closer", func(t *testing.T) {
		oldest := domain.HistoryEntry{ID: "h-oldest", ParentID: "s-1", Timestamp: base.Add(-10 * time.Minute), Meta: metaWith("100", "200", "300", 0, 2)}
		pre := domain.HistoryEntry{ID: "h-pre", ParentID: "s-1", Timestamp: base, Meta: metaWith("100", "200", "300", 0, 3)}
		post := domain.HistoryEntry{ID: "h-post", ParentID: "s-1", Timestamp: matchTime.Add(time.Minute), Meta: metaWith("100", "200", "300", 5, 5)}
		histories := []domain.HistoryEntry{oldest, pre, post}

		best, _, ok := domain.MatchBestFitHistory(histories, matchTime, weapons)
		if !ok || best.ID != "h-post" {
			t.Fatalf("expected MatchBestFitHistory to pick closer h-post, got id=%q ok=%v", best.ID, ok)
		}

		got := domain.SelectHistoryMeta(histories, best, matchTime, weapons)
		if got.Items["100"].GearTier == nil || *got.Items["100"].GearTier != 3 {
			t.Fatalf("expected latest pre-match gearTier=3, got %+v", got.Items["100"])
		}
	})

	t.Run("ignores weaker-score and empty-Items pre-match captures", func(t *testing.T) {
		weaker := domain.HistoryEntry{ID: "h-weak", ParentID: "s-old", Timestamp: matchTime.Add(-2 * time.Minute), Meta: metaWith("100", "999", "998", 0, 2)}
		legacy := domain.HistoryEntry{ID: "h-legacy", ParentID: "s-1", Timestamp: matchTime.Add(-time.Minute), Meta: domain.HistoryMeta{KineticID: "100", EnergyID: "200", PowerID: "300"}}
		post := domain.HistoryEntry{ID: "h-post", ParentID: "s-1", Timestamp: matchTime.Add(time.Minute), Meta: metaWith("100", "200", "300", 5, 5)}

		got := domain.SelectHistoryMeta([]domain.HistoryEntry{weaker, legacy, post}, post, matchTime, weapons)
		if got.Items["100"].GearTier == nil || *got.Items["100"].GearTier != 5 {
			t.Fatalf("expected fallback to bestFit gearTier=5, got %+v", got.Items["100"])
		}
	})

	t.Run("ignores captures from a different snapshot parent even with equal weapon score", func(t *testing.T) {
		otherCloser := domain.HistoryEntry{ID: "h-other", ParentID: "s-other", Timestamp: matchTime.Add(-2 * time.Minute), Meta: metaWith("100", "200", "300", 0, 2)}
		sameEarlier := domain.HistoryEntry{ID: "h-same", ParentID: "s-best", Timestamp: base, Meta: metaWith("100", "200", "300", 0, 4)}
		post := domain.HistoryEntry{ID: "h-post", ParentID: "s-best", Timestamp: matchTime.Add(time.Minute), Meta: metaWith("100", "200", "300", 5, 5)}

		gotWithSameParent := domain.SelectHistoryMeta([]domain.HistoryEntry{otherCloser, sameEarlier, post}, post, matchTime, weapons)
		if gotWithSameParent.Items["100"].GearTier == nil || *gotWithSameParent.Items["100"].GearTier != 4 {
			t.Fatalf("expected same-parent pre-match gearTier=4, got %+v", gotWithSameParent.Items["100"])
		}

		gotWithoutSameParent := domain.SelectHistoryMeta([]domain.HistoryEntry{otherCloser, post}, post, matchTime, weapons)
		if gotWithoutSameParent.Items["100"].GearTier == nil || *gotWithoutSameParent.Items["100"].GearTier != 5 {
			t.Fatalf("expected bestFit meta gearTier=5 instead of borrowing from s-other, got %+v", gotWithoutSameParent.Items["100"])
		}
	})

	t.Run("does not cross-match empty parent IDs", func(t *testing.T) {
		otherEmpty := domain.HistoryEntry{ID: "h-empty-pre", Timestamp: base, Meta: metaWith("100", "200", "300", 0, 2)}
		postEmpty := domain.HistoryEntry{ID: "h-empty-post", Timestamp: matchTime.Add(time.Minute), Meta: metaWith("100", "200", "300", 5, 5)}

		got := domain.SelectHistoryMeta([]domain.HistoryEntry{otherEmpty, postEmpty}, postEmpty, matchTime, weapons)
		if got.Items["100"].GearTier == nil || *got.Items["100"].GearTier != 5 {
			t.Fatalf("expected bestFit meta gearTier=5 when ParentID is empty, got %+v", got.Items["100"])
		}
	})

	t.Run("returns bestFit meta when bestFit is at or before match time", func(t *testing.T) {
		atMatch := domain.HistoryEntry{ID: "h-at", ParentID: "s-1", Timestamp: matchTime, Meta: metaWith("100", "200", "300", 5, 5)}
		got := domain.SelectHistoryMeta([]domain.HistoryEntry{atMatch}, atMatch, matchTime, weapons)
		if got.Items["100"].GearTier == nil || *got.Items["100"].GearTier != 5 {
			t.Fatalf("expected at-match gearTier=5, got %+v", got.Items["100"])
		}
	})

	t.Run("falls back to bestFit meta when no pre-match capture exists", func(t *testing.T) {
		post := domain.HistoryEntry{ID: "h-post", ParentID: "s-1", Timestamp: matchTime.Add(time.Minute), Meta: metaWith("100", "200", "300", 5, 5)}
		got := domain.SelectHistoryMeta([]domain.HistoryEntry{post}, post, matchTime, weapons)
		if got.Items["100"].GearTier == nil || *got.Items["100"].GearTier != 5 {
			t.Fatalf("expected post-match fallback gearTier=5, got %+v", got.Items["100"])
		}
	})
}

func TestCharacterSnapshotIsRestoreEligible(t *testing.T) {
	tests := []struct {
		name         string
		mergedIntoID string
		deleteFenced bool
		want         bool
	}{
		{name: "active and unfenced", mergedIntoID: "", deleteFenced: false, want: true},
		{name: "active and delete-fenced", mergedIntoID: "", deleteFenced: true, want: false},
		{name: "archived and unfenced", mergedIntoID: "snap-b", deleteFenced: false, want: false},
		{name: "archived and delete-fenced", mergedIntoID: "snap-b", deleteFenced: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap := domain.CharacterSnapshot{MergedIntoID: tc.mergedIntoID}
			if got := snap.IsRestoreEligible(tc.deleteFenced); got != tc.want {
				t.Fatalf("IsRestoreEligible(%v) = %v, want %v", tc.deleteFenced, got, tc.want)
			}
		})
	}
}

func TestCharacterSnapshotIsMakePrimaryEligible(t *testing.T) {
	tests := []struct {
		name            string
		mergedIntoID    string
		activePrimaryID string
		deleteFenced    bool
		want            bool
	}{
		{name: "direct child and unfenced", mergedIntoID: "snap-b", activePrimaryID: "snap-b", deleteFenced: false, want: true},
		{name: "direct child and delete-fenced", mergedIntoID: "snap-b", activePrimaryID: "snap-b", deleteFenced: true, want: false},
		{name: "nested chain child rejected", mergedIntoID: "snap-b", activePrimaryID: "snap-c", deleteFenced: false, want: false},
		{name: "empty active primary rejected", mergedIntoID: "snap-b", activePrimaryID: "", deleteFenced: false, want: false},
		{name: "active and unfenced", mergedIntoID: "", activePrimaryID: "snap-b", deleteFenced: false, want: false},
		{name: "active and delete-fenced", mergedIntoID: "", activePrimaryID: "snap-b", deleteFenced: true, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap := domain.CharacterSnapshot{MergedIntoID: tc.mergedIntoID}
			if got := snap.IsMakePrimaryEligible(tc.activePrimaryID, tc.deleteFenced); got != tc.want {
				t.Fatalf("IsMakePrimaryEligible(%q, %v) = %v, want %v", tc.activePrimaryID, tc.deleteFenced, got, tc.want)
			}
		})
	}
}

func TestPlanMakePrimary(t *testing.T) {
	const userID, characterID = "user-1", "char-1"
	focusedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)
	sibMergedAt := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

	oldPrimary := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        userID,
		CharacterID:   characterID,
		Name:          "Build B",
		Description:   "Desc B",
		MergedFromIDs: []string{"snap-a1", "snap-a2"},
		IsFocused:     true,
		FocusedAt:     &focusedAt,
	}
	newPrimary := domain.CharacterSnapshot{
		ID:           "snap-a1",
		UserID:       userID,
		CharacterID:  characterID,
		Name:         "Build A1",
		Description:  "Desc A1",
		MergedIntoID: "snap-b",
		MergedAt:     &sibMergedAt,
	}
	siblings := []domain.CharacterSnapshot{
		{ID: "snap-a3", UserID: userID, CharacterID: characterID, MergedIntoID: "snap-b"},
		{ID: "snap-a2", UserID: userID, CharacterID: characterID, MergedIntoID: "snap-b"},
		newPrimary,
		oldPrimary,
		{ID: "restored", UserID: userID, CharacterID: characterID},
		{ID: "moved", UserID: userID, CharacterID: characterID, MergedIntoID: "other"},
		{ID: "other-user", UserID: "user-2", CharacterID: characterID, MergedIntoID: "snap-b"},
		{ID: "other-character", UserID: userID, CharacterID: "char-2", MergedIntoID: "snap-b"},
	}

	plan, ok := domain.PlanMakePrimary(oldPrimary, newPrimary, siblings, now)
	if !ok {
		t.Fatal("expected PlanMakePrimary to succeed")
	}
	if plan.NewPrimary.MergedIntoID != "" || plan.NewPrimary.MergedAt != nil {
		t.Fatalf("expected new primary unarchived, got mergedInto=%q mergedAt=%v", plan.NewPrimary.MergedIntoID, plan.NewPrimary.MergedAt)
	}
	wantFrom := []string{"snap-b", "snap-a2", "snap-a3"}
	if !slices.Equal(plan.NewPrimary.MergedFromIDs, wantFrom) {
		t.Fatalf("NewPrimary.MergedFromIDs = %v, want %v", plan.NewPrimary.MergedFromIDs, wantFrom)
	}
	if !slices.Equal(plan.SiblingIDs, []string{"snap-a2", "snap-a3"}) {
		t.Fatalf("SiblingIDs = %v, want [snap-a2 snap-a3]", plan.SiblingIDs)
	}
	if plan.NewPrimary.Name != "Build A1" || plan.OldPrimary.Name != "Build B" {
		t.Fatalf("names were not preserved: new=%q old=%q", plan.NewPrimary.Name, plan.OldPrimary.Name)
	}
	if plan.NewPrimary.Description != "Desc A1" || plan.OldPrimary.Description != "Desc B" {
		t.Fatalf("descriptions were not preserved: new=%q old=%q", plan.NewPrimary.Description, plan.OldPrimary.Description)
	}
	if !plan.NewPrimary.IsFocused || plan.NewPrimary.FocusedAt == nil || !plan.NewPrimary.FocusedAt.Equal(focusedAt) {
		t.Fatalf("expected focus transferred to new primary, got focused=%v at=%v", plan.NewPrimary.IsFocused, plan.NewPrimary.FocusedAt)
	}
	if plan.OldPrimary.MergedIntoID != "snap-a1" || plan.OldPrimary.MergedAt == nil || !plan.OldPrimary.MergedAt.Equal(now) {
		t.Fatalf("expected old primary archived into snap-a1 at %v, got %q %v", now, plan.OldPrimary.MergedIntoID, plan.OldPrimary.MergedAt)
	}
	if plan.OldPrimary.IsFocused || plan.OldPrimary.FocusedAt != nil || len(plan.OldPrimary.MergedFromIDs) != 0 {
		t.Fatalf("expected old primary focus/mergedFrom cleared, got %+v", plan.OldPrimary)
	}
	if !plan.NewPrimary.UpdatedAt.Equal(now) || !plan.OldPrimary.UpdatedAt.Equal(now) {
		t.Fatalf("expected both snapshots updated at %v, got new=%v old=%v", now, plan.NewPrimary.UpdatedAt, plan.OldPrimary.UpdatedAt)
	}

	for _, candidate := range []domain.CharacterSnapshot{
		{ID: "snap-x", MergedIntoID: "other", UserID: userID, CharacterID: characterID},
		{ID: "snap-x", MergedIntoID: oldPrimary.ID, UserID: "user-2", CharacterID: characterID},
		{ID: "snap-x", MergedIntoID: oldPrimary.ID, UserID: userID, CharacterID: "char-2"},
	} {
		if _, ok := domain.PlanMakePrimary(oldPrimary, candidate, nil, now); ok {
			t.Errorf("expected mismatched candidate to be rejected: %+v", candidate)
		}
	}

	for _, tc := range []struct {
		name      string
		oldID     string
		newID     string
		oldTarget string
	}{
		{name: "archived old primary", oldID: oldPrimary.ID, newID: newPrimary.ID, oldTarget: "other"},
		{name: "empty old primary ID", newID: newPrimary.ID},
		{name: "empty new primary ID", oldID: oldPrimary.ID},
		{name: "identical primary IDs", oldID: oldPrimary.ID, newID: oldPrimary.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, candidate := oldPrimary, newPrimary
			old.ID, old.MergedIntoID = tc.oldID, tc.oldTarget
			candidate.ID, candidate.MergedIntoID = tc.newID, tc.oldID
			if _, ok := domain.PlanMakePrimary(old, candidate, nil, now); ok {
				t.Fatal("expected PlanMakePrimary to reject invalid primary snapshots")
			}
		})
	}
}

func TestPlanMakePrimaryPreservesExistingDescendant(t *testing.T) {
	const userID, characterID = "user-1", "char-1"
	mergedAt := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	snapA := domain.CharacterSnapshot{
		ID: "snap-a", UserID: userID, CharacterID: characterID,
		MergedIntoID: "snap-b", MergedAt: new(mergedAt),
	}
	snapB := domain.CharacterSnapshot{
		ID: "snap-b", UserID: userID, CharacterID: characterID,
		MergedIntoID: "snap-c", MergedFromIDs: []string{"snap-a", "stale"},
	}
	snapC := domain.CharacterSnapshot{
		ID: "snap-c", UserID: userID, CharacterID: characterID,
		MergedFromIDs: []string{"snap-b"},
	}
	siblings := []domain.CharacterSnapshot{
		snapA,
		{ID: "stale", UserID: "other-user", CharacterID: characterID, MergedIntoID: snapB.ID},
	}

	plan, ok := domain.PlanMakePrimary(snapC, snapB, siblings, mergedAt.Add(time.Hour))
	if !ok {
		t.Fatal("expected PlanMakePrimary to succeed")
	}
	if want := []string{snapC.ID, snapA.ID}; !slices.Equal(plan.NewPrimary.MergedFromIDs, want) {
		t.Fatalf("NewPrimary.MergedFromIDs = %v, want %v", plan.NewPrimary.MergedFromIDs, want)
	}
	// Neither primary update applies to A. Keeping A out of SiblingIDs also
	// leaves its existing merge link and timestamp untouched.
	if len(plan.SiblingIDs) != 0 {
		t.Fatalf("SiblingIDs = %v, want no links to repoint", plan.SiblingIDs)
	}
	if descendant := siblings[0]; descendant.MergedIntoID != snapB.ID || descendant.MergedAt == nil || !descendant.MergedAt.Equal(mergedAt) {
		t.Fatalf("expected A to remain merged into B at %v, got %q at %v", mergedAt, descendant.MergedIntoID, descendant.MergedAt)
	}
}

func TestPlanMakePrimaryClearsStaleFocus(t *testing.T) {
	focusedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := focusedAt.Add(time.Hour)
	oldPrimary := domain.CharacterSnapshot{ID: "old", FocusedAt: new(focusedAt)}
	newPrimary := domain.CharacterSnapshot{
		ID: "new", MergedIntoID: oldPrimary.ID, IsFocused: true, FocusedAt: new(focusedAt),
	}

	plan, ok := domain.PlanMakePrimary(oldPrimary, newPrimary, nil, now)
	if !ok {
		t.Fatal("expected PlanMakePrimary to succeed")
	}
	if plan.NewPrimary.IsFocused || plan.NewPrimary.FocusedAt != nil {
		t.Fatal("promotion retained stale focus on the new primary")
	}
	if plan.OldPrimary.IsFocused || plan.OldPrimary.FocusedAt != nil {
		t.Fatal("promotion retained stale focus on the old primary")
	}
}
