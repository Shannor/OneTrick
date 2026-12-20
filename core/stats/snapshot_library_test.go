package stats

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"testing"
	"time"
)

func TestSnapshotLibraryResolvesLegacyGear(t *testing.T) {
	snapshot := domain.CharacterSnapshot{
		ID: "legacy",
		Loadout: domain.Loadout{
			inventory.KineticKey: {
				ItemHash: 100,
				Details: domain.ItemProperties{Sockets: []domain.Socket{{
					PlugHash: 300, IsEnabled: new(true), IsVisible: new(true),
				}}},
			},
			inventory.EnergyKey:      {ItemHash: 200},
			inventory.HelmetArmorKey: {ItemHash: 500},
			inventory.SubClassKey:    {ItemHash: 600},
		},
	}
	manifest := &mockManifestService{items: map[int64]domain.ItemManifest{
		100: {Name: "Rose", ItemTypeDisplayName: "Hand Cannon", IntrinsicSocketPlugHashes: []int64{400}},
		200: {Name: "Matador", ItemTypeDisplayName: "Shotgun", IntrinsicSocketPlugHashes: []int64{400}},
		300: {Name: "Lightweight Frame", ItemTypeDisplayName: "Intrinsic"},
		400: {Hash: 400, Name: "Precision Frame", ItemTypeDisplayName: "Intrinsic"},
		500: {Name: "Wormhusk Crown", TierType: domain.ExoticTierType},
		600: {Name: "Gunslinger"},
	}}
	svc := NewService(nil, nil, &fakeSnapshotService{all: []domain.CharacterSnapshot{snapshot}}, nil, manifest)
	params := SnapshotsWithMetricsParams{
		CharacterID: "hunter",
		Search:      " gunslinger ROSE wormhusk ",
		Gear: SnapshotGearFilters{
			Kinetic:        SnapshotWeaponFilter{Type: "hand cannon"},
			Exotic:         "500",
			IntrinsicFrame: "300",
		},
	}
	result, err := svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	if result.TotalCount != 1 || result.Items[0].ID != "legacy" {
		t.Fatalf("legacy gear failed to match: %+v", result)
	}
	frames := result.Facets.IntrinsicFrame
	if len(frames) != 1 || frames[0].Value != "300" || frames[0].Label != "Lightweight Frame" || frames[0].Count != 1 {
		t.Fatalf("expected observed kinetic frame only, got %+v", frames)
	}
	if len(manifest.requestedBatches) != 2 || !slices.Equal(manifest.requestedBatches[1], []int64{400}) {
		t.Fatalf("expected one batch for snapshot metadata and one for unresolved default frames, got %v", manifest.requestedBatches)
	}

	params.Gear.Kinetic = SnapshotWeaponFilter{}
	params.Gear.IntrinsicFrame = "400"
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 1 {
		t.Fatalf("expected socketless energy weapon to match its default frame, got %+v, %v", result, err)
	}
}

func TestSnapshotLibrarySortDirectionWithFocusAndMetricTies(t *testing.T) {
	now := time.Now()
	snapshots := []domain.CharacterSnapshot{
		{ID: "low", CreatedAt: now.Add(-time.Hour)},
		{ID: "high", CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "zero-new", CreatedAt: now},
		{ID: "zero-old", CreatedAt: now.Add(-3 * time.Hour)},
		{ID: "focus", IsFocused: true},
	}
	store := &fakeStatsStore{matches: []CharacterMatchStat{
		{SnapshotID: "low", Kills: 1, Deaths: 2},
		{SnapshotID: "high", Kills: 10, Deaths: 1, Won: true},
		{SnapshotID: "high", Kills: 9, Deaths: 1, Won: true},
		{SnapshotID: "focus", Kills: 5, Deaths: 1, Won: true},
	}}
	svc := NewService(store, nil, &fakeSnapshotService{all: snapshots}, nil, nil)
	for _, metric := range []string{sortMatchesPlayed, sortWinRate, sortKDRatio} {
		t.Run(metric, func(t *testing.T) {
			params := SnapshotsWithMetricsParams{CharacterID: "hunter", SortBy: metric, FocusedFirst: true}
			for _, test := range []struct {
				direction string
				want      []string
			}{
				{SortAscending, []string{"focus", "zero-new", "zero-old", "low", "high"}},
				{SortDescending, []string{"focus", "high", "low", "zero-new", "zero-old"}},
			} {
				params.SortDir = test.direction
				result, err := svc.GetSnapshotsWithMetrics(t.Context(), params)
				if err != nil {
					t.Fatal(err)
				}
				got := make([]string, 0, len(result.Items))
				for _, item := range result.Items {
					got = append(got, item.ID)
				}
				want := test.want
				if metric == sortWinRate {
					// Zero wins tie with the low build, with newest snapshots first.
					want = []string{"focus", "zero-new", "low", "zero-old", "high"}
					if test.direction == SortDescending {
						want = []string{"focus", "high", "zero-new", "low", "zero-old"}
					}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("%s order = %v, want %v", test.direction, got, want)
				}
			}
		})
	}
}
