package stats

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"reflect"
	"slices"
	"testing"
	"time"
)

type fakeMergedLoadoutMatchReader struct {
	matches           []MergedLoadoutMatch
	err               error
	calls             int
	capturedCharID    string
	capturedSnapshots []string
}

func (f *fakeMergedLoadoutMatchReader) StreamMergedLoadoutMatches(
	_ context.Context,
	characterID string,
	snapshotIDs []string,
	visit func(MergedLoadoutMatch),
) error {
	f.calls++
	f.capturedCharID = characterID
	f.capturedSnapshots = slices.Clone(snapshotIDs)
	if f.err != nil {
		return f.err
	}
	for _, m := range f.matches {
		visit(m)
	}
	return nil
}

type fakeMergedSourceReader struct {
	childrenByTarget map[string][]domain.CharacterSnapshot
	requested        [][]string
}

func (f *fakeMergedSourceReader) ListMergedInto(_ context.Context, targets []string) ([]domain.CharacterSnapshot, error) {
	f.requested = append(f.requested, slices.Clone(targets))
	var children []domain.CharacterSnapshot
	for _, target := range targets {
		children = append(children, f.childrenByTarget[target]...)
	}
	return children, nil
}

func makeMergedTestLoadout(kinHash, enHash, powHash, subHash, helmHash int64, kinTrait, enTrait int) domain.Loadout {
	return domain.Loadout{
		inventory.KineticKey: {
			InstanceID: "kin-inst",
			ItemHash:   kinHash,
			Details: domain.ItemProperties{
				BaseInfo:   domain.BaseItemInfo{InstanceID: "kin-inst", ItemHash: kinHash, TierType: domain.LegendaryTierType},
				HasSockets: true,
				Sockets: []domain.Socket{
					{PlugHash: kinTrait, IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		},
		inventory.EnergyKey: {
			InstanceID: "en-inst",
			ItemHash:   enHash,
			Details: domain.ItemProperties{
				BaseInfo:   domain.BaseItemInfo{InstanceID: "en-inst", ItemHash: enHash, TierType: domain.LegendaryTierType},
				HasSockets: true,
				Sockets: []domain.Socket{
					{PlugHash: enTrait, IsEnabled: new(true), IsVisible: new(true)},
				},
			},
		},
		inventory.PowerKey: {
			InstanceID: "pow-inst",
			ItemHash:   powHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "pow-inst", ItemHash: powHash, TierType: domain.LegendaryTierType},
			},
		},
		inventory.SubClassKey: {
			InstanceID: "sub-inst",
			ItemHash:   subHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "sub-inst", ItemHash: subHash},
			},
		},
		inventory.HelmetArmorKey: {
			InstanceID: "helm-inst",
			ItemHash:   helmHash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "helm-inst", ItemHash: helmHash, TierType: domain.ExoticTierType},
			},
		},
	}
}

func TestGetMergedLoadoutsAuthAndValidation(t *testing.T) {
	owner := domain.User{
		ID:         "user-1",
		Characters: []domain.Character{{ID: "2305843009261519028", Class: "Hunter"}},
	}
	svc := NewService(&fakeStatsStore{}, nil, &fakeSnapshotService{}, nil, nil)

	tests := []struct {
		name    string
		owner   domain.User
		params  MergedLoadoutsParams
		wantErr error
	}{
		{
			name:    "empty owner id forbidden",
			owner:   domain.User{},
			params:  MergedLoadoutsParams{UserID: "user-1", CharacterID: "2305843009261519028"},
			wantErr: ErrMergedLoadoutsForbidden,
		},
		{
			name:    "non-owner forbidden",
			owner:   owner,
			params:  MergedLoadoutsParams{UserID: "user-2", CharacterID: "2305843009261519028"},
			wantErr: ErrMergedLoadoutsForbidden,
		},
		{
			name:    "empty character id rejected",
			owner:   owner,
			params:  MergedLoadoutsParams{UserID: "user-1", CharacterID: ""},
			wantErr: ErrCharacterIDRequired,
		},
		{
			name:    "non-numeric character id rejected",
			owner:   owner,
			params:  MergedLoadoutsParams{UserID: "user-1", CharacterID: "abc"},
			wantErr: ErrCharacterIDRequired,
		},
		{
			name:    "zero character id rejected",
			owner:   owner,
			params:  MergedLoadoutsParams{UserID: "user-1", CharacterID: "0"},
			wantErr: ErrCharacterIDRequired,
		},
		{
			name:    "unowned character returns not found",
			owner:   owner,
			params:  MergedLoadoutsParams{UserID: "user-1", CharacterID: "9999999"},
			wantErr: domain.ErrDestinyCharacterNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.GetMergedLoadouts(t.Context(), tt.owner, tt.params)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestGetMergedLoadoutsEmptyAndMissingReader(t *testing.T) {
	owner := domain.User{
		ID:         "user-1",
		Characters: []domain.Character{{ID: "12345", Class: "Hunter"}},
	}
	reader := &fakeMergedLoadoutMatchReader{}
	snaps := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			{ID: "snap-1", UserID: owner.ID, CharacterID: "12345"},
		},
	}
	svc := NewService(&fakeStatsStore{}, nil, snaps, nil, nil).WithMergedLoadoutMatches(reader)

	res, err := svc.GetMergedLoadouts(t.Context(), owner, MergedLoadoutsParams{UserID: owner.ID, CharacterID: "12345"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Groups == nil || len(res.Groups) != 0 {
		t.Fatalf("expected non-nil empty groups slice, got %+v", res.Groups)
	}
	if reader.calls != 0 {
		t.Fatalf("expected zero match reader calls when no merged groups exist, got %d", reader.calls)
	}

	mergedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	snapsWithMerge := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			{ID: "b", UserID: owner.ID, CharacterID: "12345", MergedFromIDs: []string{"a"}},
			{ID: "a", UserID: owner.ID, CharacterID: "12345", MergedIntoID: "b", MergedAt: new(mergedAt)},
		},
	}
	svcNoReader := NewService(&fakeStatsStore{}, nil, snapsWithMerge, nil, nil)
	if _, err := svcNoReader.GetMergedLoadouts(t.Context(), owner, MergedLoadoutsParams{UserID: owner.ID, CharacterID: "12345"}); !errors.Is(err, errMergedLoadoutMatchesMissing) {
		t.Fatalf("expected errMergedLoadoutMatchesMissing, got %v", err)
	}
}

func TestGetMergedLoadoutsMultiSourceDormantAndDiffs(t *testing.T) {
	const (
		userID       = "user-1"
		charID       = "2305843009261519028"
		armorModHash = 3775916472
	)
	owner := domain.User{
		ID:         userID,
		Characters: []domain.Character{{ID: charID, Class: "Hunter"}},
	}

	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	a1MergedAt := t0.Add(2 * time.Hour) // 12:00
	a2MergedAt := t0.Add(6 * time.Hour) // 16:00
	dormantMergedAt := t0.Add(3 * time.Hour)

	manifest := &mockManifestService{
		items: map[int64]domain.ItemManifest{
			10: {Hash: 10, Name: "Keep Away", IconURL: "https://www.bungie.net/keepaway.png", HasIcon: true, ItemTypeDisplayName: "Trait"},
			11: {Hash: 11, Name: "Opening Shot", IconURL: "https://www.bungie.net/os.png", HasIcon: true, ItemTypeDisplayName: "Trait"},
			20: {Hash: 20, Name: "Snapshot Sights", IconURL: "https://www.bungie.net/snap.png", HasIcon: true, ItemTypeDisplayName: "Trait"},
		},
	}

	primaryB := domain.CharacterSnapshot{
		ID:            "snap-b",
		UserID:        userID,
		CharacterID:   charID,
		Name:          "Primary B",
		CreatedAt:     t0,
		MergedFromIDs: []string{"snap-a1", "snap-a2", "snap-missing"},
		Loadout:       makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
		Stats: map[string]domain.ClassStat{
			"1943323491": {Name: "Recovery", Value: 80},
			"1935470627": {Name: "Power", Value: 2000},
		},
	}
	helmet := primaryB.Loadout[inventory.HelmetArmorKey]
	helmet.Details.Sockets = []domain.Socket{{PlugHash: armorModHash, IsEnabled: new(true), IsVisible: new(true)}}
	primaryB.Loadout[inventory.HelmetArmorKey] = helmet
	sourceA1 := domain.CharacterSnapshot{
		ID:           "snap-a1",
		UserID:       userID,
		CharacterID:  charID,
		Name:         "Source A1",
		CreatedAt:    t0.Add(-1 * time.Hour),
		MergedIntoID: "snap-b",
		MergedAt:     new(a1MergedAt),
		Loadout:      makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
		Stats: map[string]domain.ClassStat{
			"1943323491": {Name: "Recovery", Value: 100},
			"1935470627": {Name: "Power", Value: 2010},
		},
	}
	sourceA2Loadout := makeMergedTestLoadout(100, 200, 301, 400, 501, 11, 20)
	powA2 := sourceA2Loadout[inventory.PowerKey]
	powA2.InstanceID = "pow-inst-a2"
	powA2.Details.BaseInfo.InstanceID = "pow-inst-a2"
	sourceA2Loadout[inventory.PowerKey] = powA2

	sourceA2 := domain.CharacterSnapshot{
		ID:           "snap-a2",
		UserID:       userID,
		CharacterID:  charID,
		Name:         "Source A2 (Outpacing)",
		CreatedAt:    t0.Add(-2 * time.Hour),
		MergedIntoID: "snap-b",
		MergedAt:     new(a2MergedAt),
		Loadout:      sourceA2Loadout,
	}
	dormantPrimary := domain.CharacterSnapshot{
		ID:            "snap-dormant-b",
		UserID:        userID,
		CharacterID:   charID,
		Name:          "Dormant Primary",
		CreatedAt:     t0.Add(-3 * time.Hour),
		MergedFromIDs: []string{"snap-dormant-a"},
		Loadout:       makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
	}
	dormantSource := domain.CharacterSnapshot{
		ID:           "snap-dormant-a",
		UserID:       userID,
		CharacterID:  charID,
		Name:         "Dormant Source",
		CreatedAt:    t0.Add(-4 * time.Hour),
		MergedIntoID: "snap-dormant-b",
		MergedAt:     new(dormantMergedAt),
		Loadout:      makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
	}
	legacyNoTimestampPrimary := domain.CharacterSnapshot{
		ID:          "snap-legacy-b",
		UserID:      userID,
		CharacterID: charID,
		Name:        "Legacy Primary",
		CreatedAt:   t0.Add(-5 * time.Hour),
		Loadout:     makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
		// Intentionally omit MergedFromIDs to verify MergedIntoID fallback discovery.
	}
	legacyNoTimestampSource := domain.CharacterSnapshot{
		ID:           "snap-legacy-a",
		UserID:       userID,
		CharacterID:  charID,
		Name:         "Legacy Source",
		CreatedAt:    t0.Add(-6 * time.Hour),
		MergedIntoID: "snap-legacy-b",
		Loadout:      makeMergedTestLoadout(100, 200, 300, 400, 500, 10, 20),
	}

	reader := &fakeMergedLoadoutMatchReader{
		matches: []MergedLoadoutMatch{
			// Pre-merge rebound match for A1 (11:00 < 12:00)
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-a1", Period: t0.Add(1 * time.Hour)},
			// Post-merge match for A1 at 13:00 (>= 12:00)
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-a1", Period: t0.Add(3 * time.Hour)},
			// Direct match on B at 14:00 (after A1's 12:00 merge, BEFORE A2's 16:00 merge!)
			{SnapshotID: "snap-b", OriginalSnapshotID: "", Period: t0.Add(4 * time.Hour)},
			// Exact-boundary match for A2 at 16:00 (== A2.mergedAt)
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2", Period: a2MergedAt},
			// Post-merge match for A2 at 18:00
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-a2", Period: t0.Add(8 * time.Hour)},
			// Direct match on B with legacy originalSnapshotId == B.ID at 17:00 (after both merges)
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-b", Period: t0.Add(7 * time.Hour)},
			// Deleted source match still bound to B: counts toward TotalBoundMatches only
			{SnapshotID: "snap-b", OriginalSnapshotID: "snap-deleted", Period: t0.Add(9 * time.Hour)},
			// Un-rebound legacy match still directly on A1: counts toward sourceLifetimeMatches only
			{SnapshotID: "snap-a1", OriginalSnapshotID: "", Period: t0},
			// Dormant group: only pre-merge matches
			{SnapshotID: "snap-dormant-b", OriginalSnapshotID: "snap-dormant-a", Period: t0},
			{SnapshotID: "snap-dormant-b", OriginalSnapshotID: "", Period: t0.Add(5 * time.Hour)},
			// Legacy merge without mergedAt: lifetime matches counted, post-merge stays 0
			{SnapshotID: "snap-legacy-b", OriginalSnapshotID: "snap-legacy-a", Period: t0.Add(10 * time.Hour)},
			{SnapshotID: "snap-legacy-b", OriginalSnapshotID: "", Period: t0.Add(11 * time.Hour)},
		},
	}

	snaps := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			dormantPrimary, dormantSource,
			legacyNoTimestampPrimary, legacyNoTimestampSource,
			primaryB, sourceA1, sourceA2,
		},
	}
	svc := NewService(&fakeStatsStore{}, nil, snaps, nil, manifest).
		WithMergedLoadoutMatches(reader).
		WithSimilarityV2(true)

	res, err := svc.GetMergedLoadouts(t.Context(), owner, MergedLoadoutsParams{UserID: userID, CharacterID: charID})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reader.calls != 1 {
		t.Fatalf("expected single batched StreamMergedLoadoutMatches call, got %d", reader.calls)
	}
	if manifest.getItemsByIDsCalls != 1 {
		t.Fatalf("expected single batched manifest lookup across all groups, got %d", manifest.getItemsByIDsCalls)
	}
	if slices.Contains(manifest.requestedBatches[0], armorModHash) {
		t.Fatalf("merged loadouts requested armor mod hash %d", armorModHash)
	}
	if len(res.Groups) != 3 {
		t.Fatalf("expected 3 merged groups, got %d", len(res.Groups))
	}

	// Outpacing group must sort first.
	activeGroup := res.Groups[0]
	if activeGroup.Primary.ID != "snap-b" {
		t.Fatalf("expected snap-b first, got %s", activeGroup.Primary.ID)
	}
	if !activeGroup.HasOutpacingSource || !activeGroup.HasPostMergeActivity {
		t.Fatalf("expected HasOutpacingSource and HasPostMergeActivity true, got %+v", activeGroup)
	}
	if activeGroup.PrimaryLifetimeMatches != 2 || activeGroup.TotalBoundMatches != 7 {
		t.Fatalf("expected primaryLifetime=2 totalBound=7, got %d / %d", activeGroup.PrimaryLifetimeMatches, activeGroup.TotalBoundMatches)
	}
	if len(activeGroup.Sources) != 2 {
		t.Fatalf("expected 2 surviving sources (excluding missing), got %d", len(activeGroup.Sources))
	}

	// A2 outpaces primary (2 vs 0; legacy self-link excluded from primary post-merge) and sorts ahead of A1 (1 vs 1).
	gotA2 := activeGroup.Sources[0]
	if gotA2.Snapshot.ID != "snap-a2" {
		t.Fatalf("expected snap-a2 first, got %s", gotA2.Snapshot.ID)
	}
	if gotA2.SourcePostMergeMatches != 2 || gotA2.PrimaryPostMergeMatches != 0 || !gotA2.OutpacingPrimary {
		t.Fatalf("unexpected A2 post-merge counts: %+v", gotA2)
	}
	if gotA2.SourceLifetimeMatches != 2 || gotA2.PrimaryLifetimeMatches != 2 {
		t.Fatalf("unexpected A2 lifetime counts: src=%d prim=%d", gotA2.SourceLifetimeMatches, gotA2.PrimaryLifetimeMatches)
	}
	if gotA2.SourcePostMergeLastPlayedAt == nil || !gotA2.SourcePostMergeLastPlayedAt.Equal(t0.Add(8*time.Hour)) {
		t.Fatalf("unexpected A2 source lastPlayedAt: %v", gotA2.SourcePostMergeLastPlayedAt)
	}
	if gotA2.PrimaryPostMergeLastPlayedAt != nil {
		t.Fatalf("expected nil A2 primary lastPlayedAt (legacy self-link excluded), got %v", gotA2.PrimaryPostMergeLastPlayedAt)
	}
	if gotA2.ExoticArmorMatch || gotA2.PowerWeaponMatch {
		t.Fatalf("expected exoticArmorMatch=false and powerWeaponMatch=false for A2, got exotic=%v power=%v", gotA2.ExoticArmorMatch, gotA2.PowerWeaponMatch)
	}
	if !gotA2.WeaponTraits.Kinetic.Available || gotA2.WeaponTraits.Kinetic.Match || len(gotA2.WeaponTraits.Kinetic.Added) != 1 || gotA2.WeaponTraits.Kinetic.Added[0].Name != "Opening Shot" {
		t.Fatalf("unexpected A2 kinetic trait diff: %+v", gotA2.WeaponTraits.Kinetic)
	}

	gotA1 := activeGroup.Sources[1]
	if gotA1.Snapshot.ID != "snap-a1" {
		t.Fatalf("expected snap-a1 second, got %s", gotA1.Snapshot.ID)
	}
	if gotA1.SourcePostMergeMatches != 1 || gotA1.PrimaryPostMergeMatches != 1 || gotA1.OutpacingPrimary {
		t.Fatalf("unexpected A1 post-merge counts: %+v", gotA1)
	}
	if gotA1.PrimaryPostMergeLastPlayedAt == nil || !gotA1.PrimaryPostMergeLastPlayedAt.Equal(t0.Add(4*time.Hour)) {
		t.Fatalf("unexpected A1 primary lastPlayedAt: %v", gotA1.PrimaryPostMergeLastPlayedAt)
	}
	// A1 lifetime: 1 pre-merge rebound + 1 post-merge rebound + 1 un-rebound legacy direct = 3.
	if gotA1.SourceLifetimeMatches != 3 {
		t.Fatalf("expected A1 sourceLifetimeMatches=3, got %d", gotA1.SourceLifetimeMatches)
	}
	if !gotA1.ExoticArmorMatch || !gotA1.PowerWeaponMatch || gotA1.StatDiffs["Recovery"] != 20 {
		t.Fatalf("unexpected A1 gear diffs: exotic=%v power=%v stats=%+v", gotA1.ExoticArmorMatch, gotA1.PowerWeaponMatch, gotA1.StatDiffs)
	}
	if _, hasPower := gotA1.StatDiffs["Power"]; hasPower {
		t.Fatalf("expected Power level delta excluded from StatDiffs, got %+v", gotA1.StatDiffs)
	}

	// Dormant group: 0 post-merge matches for source, 1 for primary after merge.
	dormant := res.Groups[1]
	if dormant.Primary.ID != "snap-dormant-b" || dormant.HasPostMergeActivity || dormant.HasOutpacingSource {
		t.Fatalf("unexpected dormant group ordering/flags: %+v", dormant)
	}
	if dormant.Sources[0].SourcePostMergeMatches != 0 || dormant.Sources[0].SourcePostMergeLastPlayedAt != nil || dormant.Sources[0].PrimaryPostMergeMatches != 1 || dormant.Sources[0].OutpacingPrimary {
		t.Fatalf("unexpected dormant source stats: %+v", dormant.Sources[0])
	}

	// Legacy group without mergedAt: discovered via MergedIntoID, lifetime counts intact, post-merge zero.
	legacy := res.Groups[2]
	if legacy.Primary.ID != "snap-legacy-b" || legacy.HasPostMergeActivity || legacy.HasOutpacingSource {
		t.Fatalf("unexpected legacy group: %+v", legacy)
	}
	ls := legacy.Sources[0]
	if ls.MergedAt != nil || ls.SourcePostMergeMatches != 0 || ls.PrimaryPostMergeMatches != 0 || ls.SourcePostMergeLastPlayedAt != nil || ls.PrimaryPostMergeLastPlayedAt != nil || ls.OutpacingPrimary {
		t.Fatalf("expected zero post-merge metrics for nil mergedAt, got %+v", ls)
	}
	if ls.SourceLifetimeMatches != 1 || ls.PrimaryLifetimeMatches != 1 || legacy.TotalBoundMatches != 2 {
		t.Fatalf("expected lifetime counts preserved for nil mergedAt, got src=%d prim=%d total=%d", ls.SourceLifetimeMatches, ls.PrimaryLifetimeMatches, legacy.TotalBoundMatches)
	}

	t.Run("single primary matches the character-wide group", func(t *testing.T) {
		snaps.byID = map[string]*domain.CharacterSnapshot{primaryB.ID: &primaryB}
		sourceReader := &fakeMergedSourceReader{
			childrenByTarget: map[string][]domain.CharacterSnapshot{
				primaryB.ID: {sourceA1, sourceA2},
			},
		}
		svc.WithMergedSourceSnapshots(sourceReader)
		manifest.getItemsByIDsCalls = 0
		got, err := svc.GetMergedSources(t.Context(), owner, primaryB.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, activeGroup) {
			t.Fatalf("single primary group differs from the character-wide group:\ngot  %+v\nwant %+v", got, activeGroup)
		}
		if snaps.getAllHits.Load() != 1 {
			t.Fatal("single primary request listed all snapshots for the character")
		}
		if want := [][]string{{primaryB.ID}, {sourceA1.ID, sourceA2.ID}}; !reflect.DeepEqual(sourceReader.requested, want) {
			t.Fatalf("merge traversal queried %v, want %v", sourceReader.requested, want)
		}
		if want := []string{primaryB.ID, sourceA1.ID, sourceA2.ID}; !slices.Equal(reader.capturedSnapshots, want) {
			t.Fatalf("match query selected %v, want %v", reader.capturedSnapshots, want)
		}
		if manifest.getItemsByIDsCalls != 1 {
			t.Fatalf("expected one manifest batch for the selected group, got %d", manifest.getItemsByIDsCalls)
		}
	})
}

func TestGetMergedLoadoutsTieNotOutpacingAndChainAndCycleGuard(t *testing.T) {
	owner := domain.User{ID: "u1", Characters: []domain.Character{{ID: "123", Class: "Titan"}}}
	mergedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	snaps := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			{ID: "root", UserID: "u1", CharacterID: "123", MergedFromIDs: []string{"mid"}},
			{ID: "mid", UserID: "u1", CharacterID: "123", MergedIntoID: "root", MergedAt: new(mergedAt)},
			{ID: "leaf", UserID: "u1", CharacterID: "123", MergedIntoID: "mid", MergedAt: new(mergedAt)},
			// Cycle guard: neither should panic or appear as a group.
			{ID: "cyc-a", UserID: "u1", CharacterID: "123", MergedIntoID: "cyc-b"},
			{ID: "cyc-b", UserID: "u1", CharacterID: "123", MergedIntoID: "cyc-a"},
		},
	}
	reader := &fakeMergedLoadoutMatchReader{
		matches: []MergedLoadoutMatch{
			{SnapshotID: "root", OriginalSnapshotID: "mid", Period: mergedAt.Add(time.Minute)},
			{SnapshotID: "root", OriginalSnapshotID: "", Period: mergedAt.Add(2 * time.Minute)},
			// Exact shared cutoff streamed after the later direct match to verify <= matching and max-period tracking.
			{SnapshotID: "root", OriginalSnapshotID: "", Period: mergedAt},
			// Partial chained rebind: match stayed on mid with originalSnapshotId=leaf.
			{SnapshotID: "mid", OriginalSnapshotID: "leaf", Period: mergedAt.Add(3 * time.Minute)},
		},
	}
	svc := NewService(&fakeStatsStore{}, nil, snaps, nil, nil).WithMergedLoadoutMatches(reader)

	res, err := svc.GetMergedLoadouts(t.Context(), owner, MergedLoadoutsParams{UserID: "u1", CharacterID: "123"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Groups) != 1 || res.Groups[0].Primary.ID != "root" || len(res.Groups[0].Sources) != 2 {
		t.Fatalf("expected 1 unflattened group with 2 sources, got %+v", res.Groups)
	}
	if res.Groups[0].HasOutpacingSource {
		t.Fatalf("expected mid (1 vs 2) and leaf (0 vs 2) not to mark outpacing")
	}
	if res.Groups[0].TotalBoundMatches != 3 {
		t.Fatalf("expected TotalBoundMatches=3 (excluding un-rebound chained match), got %d", res.Groups[0].TotalBoundMatches)
	}
	byID := make(map[string]MergedLoadoutSource, len(res.Groups[0].Sources))
	for _, src := range res.Groups[0].Sources {
		byID[src.Snapshot.ID] = src
	}
	if byID["leaf"].SourceLifetimeMatches != 1 || byID["leaf"].SourcePostMergeMatches != 0 || byID["mid"].SourceLifetimeMatches != 1 {
		t.Fatalf("unexpected chained source attribution: leaf=%+v mid=%+v", byID["leaf"], byID["mid"])
	}
	wantDirectAt := mergedAt.Add(2 * time.Minute)
	for _, id := range []string{"mid", "leaf"} {
		if byID[id].PrimaryPostMergeMatches != 2 || byID[id].PrimaryPostMergeLastPlayedAt == nil || !byID[id].PrimaryPostMergeLastPlayedAt.Equal(wantDirectAt) {
			t.Fatalf("expected tied cutoff %s primary post-merge count=2 at %v, got %+v", id, wantDirectAt, byID[id])
		}
	}
}

func TestGetSnapshotsWithMetricsMergedGroupCount(t *testing.T) {
	snaps := &fakeSnapshotService{
		all: []domain.CharacterSnapshot{
			{ID: "primary-1", UserID: "u1", CharacterID: "c1", MergedFromIDs: []string{"src-1a", "src-1b", "deleted-src"}},
			{ID: "src-1a", UserID: "u1", CharacterID: "c1", MergedIntoID: "primary-1"},
			{ID: "src-1b", UserID: "u1", CharacterID: "c1", MergedIntoID: "primary-1"},
			{ID: "primary-dangling", UserID: "u1", CharacterID: "c1", MergedFromIDs: []string{"gone"}},
			{ID: "standalone", UserID: "u1", CharacterID: "c1"},
		},
	}
	store := &fakeStatsStore{}
	svc := NewService(store, nil, snaps, nil, nil)

	res, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		UserID:      "u1",
		CharacterID: "c1",
		Count:       10,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.MergedGroupCount != 1 {
		t.Fatalf("MergedGroupCount = %d, want 1", res.MergedGroupCount)
	}
	if res.UnfilteredTotalCount != 3 {
		t.Fatalf("UnfilteredTotalCount = %d, want 3 active snapshots", res.UnfilteredTotalCount)
	}
	if store.calls.Load() != 0 {
		t.Fatalf("expected zero stats store calls on fast path, got %d", store.calls.Load())
	}
}
