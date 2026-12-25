package stats

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"slices"
	"testing"
	"time"
)

type libraryManifestReaderFunc func([]int64) (map[int64]domain.ItemManifest, error)

func (read libraryManifestReaderFunc) GetItemsByIDs(_ context.Context, ids []int64) (map[int64]domain.ItemManifest, error) {
	return read(ids)
}

func TestSnapshotLibraryManifestFailures(t *testing.T) {
	const weaponHash, frameHash = 100, 300
	readErr := errors.New("manifest read failed")
	snapshots := &fakeSnapshotService{all: []domain.CharacterSnapshot{{
		ID: "legacy",
		Loadout: domain.Loadout{
			inventory.KineticKey: {ItemHash: weaponHash},
		},
	}}}
	readFailure := libraryManifestReaderFunc(func([]int64) (map[int64]domain.ItemManifest, error) {
		return nil, readErr
	})
	missingDefinition := libraryManifestReaderFunc(func([]int64) (map[int64]domain.ItemManifest, error) {
		return nil, nil
	})
	defaultFrameFailure := libraryManifestReaderFunc(func(ids []int64) (map[int64]domain.ItemManifest, error) {
		if slices.Equal(ids, []int64{weaponHash}) {
			return map[int64]domain.ItemManifest{
				weaponHash: {ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{frameHash}},
			}, nil
		}
		return nil, readErr
	})
	typeFilter := SnapshotGearFilters{Kinetic: SnapshotWeaponFilter{Type: "Hand Cannon"}}
	for _, test := range []struct {
		name  string
		read  ItemManifestReader
		gear  SnapshotGearFilters
		retry bool
		total int
	}{
		{
			name: "type filter depends on failed read", read: readFailure, gear: typeFilter, retry: true,
		},
		{
			name: "type definition is absent", read: missingDefinition, gear: typeFilter,
		},
		{
			name: "frame filter depends on failed plug read", read: defaultFrameFailure,
			gear: SnapshotGearFilters{IntrinsicFrame: "300"}, retry: true,
		},
		{
			name: "kinetic frame filter depends on failed plug read", read: defaultFrameFailure,
			gear: SnapshotGearFilters{Kinetic: SnapshotWeaponFilter{Frame: "300"}}, retry: true,
		},
		{
			name: "matching exact weapon still needs its default frame", read: defaultFrameFailure,
			gear: SnapshotGearFilters{Kinetic: SnapshotWeaponFilter{Hash: "100", Frame: "300"}}, retry: true,
		},
		{
			name: "energy frame filter permits a failed optional kinetic plug read", read: defaultFrameFailure,
			gear: SnapshotGearFilters{Energy: SnapshotWeaponFilter{Frame: "300"}},
		},
		{
			name: "type filter succeeds with optional frame unavailable", read: defaultFrameFailure, gear: typeFilter, total: 1,
		},
		{
			name: "cross-slot weaponType fails when item definition lookup fails", read: readFailure,
			gear: SnapshotGearFilters{WeaponType: "Hand Cannon"}, retry: true,
		},
		{
			name: "cross-slot weaponType and weaponFrame fail when default plug lookup fails", read: defaultFrameFailure,
			gear: SnapshotGearFilters{WeaponType: "Hand Cannon", WeaponFrame: "Aggressive Frame"}, retry: true,
		},
		{
			name: "cross-slot weaponType succeeds with optional frame plug unavailable", read: defaultFrameFailure,
			gear: SnapshotGearFilters{WeaponType: "Hand Cannon"}, total: 1,
		},
		{
			name: "hash filter needs no manifest", read: readFailure,
			gear: SnapshotGearFilters{Kinetic: SnapshotWeaponFilter{Hash: "100"}}, total: 1,
		},
		{
			name: "unfiltered caller needs no manifest", read: readFailure, total: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &fakeStatsStore{matches: []CharacterMatchStat{{SnapshotID: "legacy", Kills: 5}}}
			svc := NewService(store, nil, snapshots, nil, test.read)
			result, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
				CharacterID: "hunter", Gear: test.gear, IncludeStats: true,
			})
			if test.retry {
				if !errors.Is(err, ErrLibraryManifestUnavailable) || !errors.Is(err, readErr) {
					t.Fatalf("expected retryable manifest error, got %v", err)
				}
				return
			}
			if err != nil || result.TotalCount != test.total || len(result.Items) != test.total {
				t.Fatalf("expected %d items, got %+v / %v", test.total, result, err)
			}
			if test.total > 0 && result.Stats["legacy"].Kills.Value != 5 {
				t.Fatalf("expected snapshot stats, got %+v", result.Stats)
			}
		})
	}
}

func TestSnapshotLibraryFrameManifestFailuresOnExcludedLoadouts(t *testing.T) {
	const roseHash, historicalHash, companionHash, lightweightHash, historicalFrameHash = 100, 200, 300, 400, 500
	readErr := errors.New("manifest read failed")
	rose := domain.ItemSnapshot{
		ItemHash: roseHash,
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{Name: "Rose", ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
			Sockets: []domain.Socket{{
				PlugHash: lightweightHash, Name: "Lightweight Frame", ItemTypeDisplayName: "Intrinsic",
				IsEnabled: new(true), IsVisible: new(true),
			}},
		},
	}
	for _, test := range []struct {
		name                  string
		historical            domain.ItemSnapshot
		historicalDefinitions map[int64]domain.ItemManifest
		itemErr               error
	}{
		{
			name:       "partial weapon definition failure",
			historical: domain.ItemSnapshot{ItemHash: historicalHash},
			itemErr:    readErr,
		},
		{
			name: "partial untyped socket failure",
			historical: domain.ItemSnapshot{ItemHash: historicalHash, Details: domain.ItemProperties{Sockets: []domain.Socket{{
				PlugHash: historicalFrameHash, IsEnabled: new(true), IsVisible: new(true),
			}}}},
			historicalDefinitions: map[int64]domain.ItemManifest{historicalHash: {TierType: domain.LegendaryTierType}},
			itemErr:               readErr,
		},
		{
			name:       "default plug failure",
			historical: domain.ItemSnapshot{ItemHash: historicalHash},
			historicalDefinitions: map[int64]domain.ItemManifest{
				historicalHash: {TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{historicalFrameHash}},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshots := &fakeSnapshotService{all: []domain.CharacterSnapshot{
				{ID: "rose", Loadout: domain.Loadout{inventory.KineticKey: rose, inventory.EnergyKey: {ItemHash: companionHash}}},
				{ID: "historical", Loadout: domain.Loadout{inventory.KineticKey: test.historical}},
			}}
			manifest := libraryManifestReaderFunc(func(ids []int64) (map[int64]domain.ItemManifest, error) {
				if slices.Equal(ids, []int64{historicalFrameHash}) {
					return nil, readErr
				}
				defs := map[int64]domain.ItemManifest{companionHash: {Name: "Matador 64", ItemTypeDisplayName: "Shotgun"}}
				for hash, def := range test.historicalDefinitions {
					defs[hash] = def
				}
				return defs, test.itemErr
			})
			svc := NewService(nil, nil, snapshots, nil, manifest)
			for _, gear := range []SnapshotGearFilters{
				{Kinetic: SnapshotWeaponFilter{Hash: "100", Frame: "400"}},
				{Energy: SnapshotWeaponFilter{Hash: "300"}, Kinetic: SnapshotWeaponFilter{Frame: "400"}},
			} {
				result, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
					CharacterID: "hunter", Gear: gear,
				})
				if err != nil || result.TotalCount != 1 || len(result.Items) != 1 || result.Items[0].ID != "rose" {
					t.Fatalf("expected the Rose loadout for %+v, got %+v / %v", gear, result, err)
				}
				if options := result.Facets.Energy; len(options) != 1 || options[0].Label != "Matador 64" {
					t.Fatalf("expected the available manifest definition in the energy facet, got %+v", options)
				}
			}
		})
	}
}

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
		100: {Name: "Rose", ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{400}},
		200: {Name: "Matador", ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{400}},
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

	params.Gear.Kinetic = SnapshotWeaponFilter{Frame: "300", Type: "Hand Cannon"}
	params.Gear.Energy = SnapshotWeaponFilter{Frame: "400"}
	params.Gear.IntrinsicFrame = "999"
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 1 || result.Items[0].ID != "legacy" {
		t.Fatalf("expected the observed kinetic and default energy frames to match together, got %+v, %v", result, err)
	}
	if got := result.Facets.EnergyFrame; len(got) != 1 || got[0].Value != "400" || got[0].Count != 1 {
		t.Fatalf("expected the socketless energy frame facet, got %+v", got)
	}
	params.Gear.Energy.Frame = "300"
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 0 {
		t.Fatalf("expected the kinetic frame to be rejected in the energy slot, got %+v, %v", result, err)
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

func TestSnapshotLibraryOnlyFacetsSharedWeaponFrames(t *testing.T) {
	const (
		aceHash     = 347366834
		roseHash    = 882778888
		mementoMori = 647617635
		lightweight = 1458010786
	)
	item := func(hash int64, name string, tier int32, plugHash int, intrinsic string) domain.ItemSnapshot {
		return domain.ItemSnapshot{
			ItemHash: hash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{Name: name, ItemTypeDisplayName: "Hand Cannon", TierType: tier},
				Sockets: []domain.Socket{{
					PlugHash: plugHash, Name: intrinsic, ItemTypeDisplayName: "Intrinsic",
					IsEnabled: new(true), IsVisible: new(true),
				}},
			},
		}
	}
	snapshot := func(id string, weapon domain.ItemSnapshot) domain.CharacterSnapshot {
		return domain.CharacterSnapshot{ID: id, Loadout: domain.Loadout{inventory.KineticKey: weapon}}
	}
	snapshots := []domain.CharacterSnapshot{
		snapshot("ace", item(aceHash, "Ace of Spades", domain.ExoticTierType, mementoMori, "Memento Mori")),
		snapshot("legacy-ace", item(aceHash, "Ace of Spades", 0, mementoMori, "Memento Mori")),
		snapshot("rose", item(roseHash, "Rose", 0, lightweight, "Lightweight Frame")),
		snapshot("unclassified", item(123, "Unclassified weapon", 0, lightweight, "Lightweight Frame")),
	}
	manifest := &mockManifestService{items: map[int64]domain.ItemManifest{
		aceHash:  {TierType: domain.ExoticTierType},
		roseHash: {TierType: domain.LegendaryTierType},
	}}
	svc := NewService(nil, nil, &fakeSnapshotService{all: snapshots}, nil, manifest)
	params := SnapshotsWithMetricsParams{CharacterID: "hunter"}
	result, err := svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 4 {
		t.Fatalf("expected all four loadouts, got %+v, %v", result, err)
	}
	for _, frames := range [][]SnapshotFacetOption{result.Facets.KineticFrame, result.Facets.IntrinsicFrame} {
		if len(frames) != 1 || frames[0].Value != "1458010786" || frames[0].Count != 1 {
			t.Fatalf("expected only the confirmed non-Exotic frame in facets, got %+v", frames)
		}
	}

	params.Gear.Kinetic.Frame = "647617635"
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 0 {
		t.Fatalf("expected Memento Mori to match zero loadouts as a frame, got %+v, %v", result, err)
	}

	params.Gear.Kinetic = SnapshotWeaponFilter{Hash: "347366834"}
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), params)
	if err != nil || result.TotalCount != 2 {
		t.Fatalf("expected both Ace of Spades loadouts when filtering the weapon by hash, got %+v, %v", result, err)
	}
}

func TestSnapshotLibraryTypeFrameFacets(t *testing.T) {
	const (
		lightweight = 1458010786
		adaptive    = 1322370662
		rapidFire   = 1831499663
		mementoMori = 647617635
	)
	weapon := func(hash int64, name, weaponType string, tier int32, frameHash int, frameName string) domain.ItemSnapshot {
		item := domain.ItemSnapshot{
			ItemHash: hash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{Name: name, ItemTypeDisplayName: weaponType, TierType: tier},
			},
		}
		if frameHash != 0 {
			item.Details.Sockets = []domain.Socket{{
				PlugHash: frameHash, Name: frameName, ItemTypeDisplayName: "Intrinsic",
				IsEnabled: new(true), IsVisible: new(true),
			}}
		}
		return item
	}
	snapshots := []domain.CharacterSnapshot{
		{
			ID: "hc-light-1",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(100, "Rose", "Hand Cannon", domain.LegendaryTierType, lightweight, "Lightweight Frame"),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", domain.LegendaryTierType, rapidFire, "Precision Frame"),
			},
		},
		{
			ID: "hc-light-2",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(100, "Rose", "hand cannon", domain.LegendaryTierType, lightweight, "Lightweight Frame"),
				inventory.EnergyKey:  weapon(201, "Igneous", "Hand Cannon", domain.LegendaryTierType, adaptive, "Aggressive Frame"),
			},
		},
		{
			ID: "hc-adapt",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(101, "Austringer", "Hand Cannon", domain.LegendaryTierType, adaptive, "Adaptive Frame"),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", domain.LegendaryTierType, rapidFire, "Precision Frame"),
			},
		},
		{
			ID: "hc-exotic",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(102, "Ace of Spades", "Hand Cannon", domain.ExoticTierType, mementoMori, "Memento Mori"),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", domain.LegendaryTierType, rapidFire, "Precision Frame"),
			},
		},
		{
			ID: "pulse-rapid",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(103, "Piece of Mind", "Pulse Rifle", domain.LegendaryTierType, rapidFire, "Rapid-Fire Frame"),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", domain.LegendaryTierType, rapidFire, "Precision Frame"),
			},
		},
	}

	svc := NewService(nil, nil, &fakeSnapshotService{all: snapshots}, nil, nil)
	result, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		CharacterID: "hunter",
		Gear: SnapshotGearFilters{
			Kinetic: SnapshotWeaponFilter{Type: "Hand Cannon", Frame: "1458010786"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.TotalCount != 2 {
		t.Fatalf("expected 2 matching loadouts, got %d", result.TotalCount)
	}

	// Slot selection is replaced when computing that slot's type->frame choices,
	// and Exotic weapons without verified frames are excluded from typeFrames.
	kinetic := result.Facets.KineticTypeFrames
	if len(kinetic) != 2 {
		t.Fatalf("expected 2 kinetic type groups, got %+v", kinetic)
	}
	if kinetic[0].Value != "Hand Cannon" || kinetic[0].Count != 3 || len(kinetic[0].Frames) != 2 {
		t.Fatalf("unexpected first kinetic group: %+v", kinetic[0])
	}
	if kinetic[0].Frames[0].Value != "1458010786" || kinetic[0].Frames[0].Count != 2 ||
		kinetic[0].Frames[1].Value != "1322370662" || kinetic[0].Frames[1].Count != 1 {
		t.Fatalf("unexpected Hand Cannon frames: %+v", kinetic[0].Frames)
	}
	if kinetic[1].Value != "Pulse Rifle" || kinetic[1].Count != 1 || len(kinetic[1].Frames) != 1 ||
		kinetic[1].Frames[0].Value != "1831499663" || kinetic[1].Frames[0].Count != 1 {
		t.Fatalf("unexpected Pulse Rifle group: %+v", kinetic[1])
	}

	// Other slots respect the active kinetic filter.
	energy := result.Facets.EnergyTypeFrames
	if len(energy) != 2 || energy[0].Value != "Hand Cannon" || energy[0].Count != 1 ||
		energy[1].Value != "Shotgun" || energy[1].Count != 1 {
		t.Fatalf("unexpected energy type groups under kinetic filter: %+v", energy)
	}

	// Filtering another slot narrows kinetic type->frame counts.
	result, err = svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		CharacterID: "hunter",
		Gear: SnapshotGearFilters{
			Energy: SnapshotWeaponFilter{Type: "Shotgun"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	kinetic = result.Facets.KineticTypeFrames
	if len(kinetic) != 2 || kinetic[0].Value != "Hand Cannon" || kinetic[0].Count != 2 ||
		len(kinetic[0].Frames) != 2 || kinetic[0].Frames[0].Count != 1 || kinetic[0].Frames[1].Count != 1 {
		t.Fatalf("expected energy filter to narrow kinetic type groups, got %+v", kinetic)
	}
	if len(result.Facets.PowerTypeFrames) != 0 {
		t.Fatalf("expected empty power type groups, got %+v", result.Facets.PowerTypeFrames)
	}
}

func TestSnapshotLibraryCrossSlotWeaponTypeAndFrame(t *testing.T) {
	const (
		aggressive  = 1831499663
		adaptive    = 1322370662
		mementoMori = 647617635
	)
	weapon := func(hash int64, name, weaponType string, tier int32, frameHash int, frameName string) domain.ItemSnapshot {
		item := domain.ItemSnapshot{
			ItemHash: hash,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{Name: name, ItemTypeDisplayName: weaponType, TierType: tier},
			},
		}
		if frameHash != 0 {
			item.Details.Sockets = []domain.Socket{{
				PlugHash: frameHash, Name: frameName, ItemTypeDisplayName: "Intrinsic",
				IsEnabled: new(true), IsVisible: new(true),
			}}
		}
		return item
	}
	snapshots := []domain.CharacterSnapshot{
		{
			ID: "kinetic-hc",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(100, "Crimil's Dagger", "Hand Cannon", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
				inventory.EnergyKey:  weapon(200, "Matador", "Shotgun", domain.LegendaryTierType, adaptive, "Precision Frame"),
			},
		},
		{
			ID: "energy-hc",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(101, "Frigid Jackal", "Sniper Rifle", domain.LegendaryTierType, adaptive, "Rapid-Fire Frame"),
				inventory.EnergyKey:  weapon(201, "Igneous Hammer", "Hand Cannon", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
			},
		},
		{
			ID: "both-slots-hc",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(100, "Crimil's Dagger", "Hand Cannon", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
				inventory.EnergyKey:  weapon(201, "Igneous Hammer", "Hand Cannon", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
			},
		},
		{
			ID: "power-only-hc",
			Loadout: domain.Loadout{
				inventory.PowerKey: weapon(301, "Power Cannon", "Hand Cannon", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
			},
		},
		{
			ID: "split-type-and-frame",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(102, "Austringer", "Hand Cannon", domain.LegendaryTierType, adaptive, "Adaptive Frame"),
				inventory.PowerKey:   weapon(300, "Apex Predator", "Rocket Launcher", domain.LegendaryTierType, aggressive, "Aggressive Frame"),
			},
		},
		{
			ID: "exotic-hc",
			Loadout: domain.Loadout{
				inventory.KineticKey: weapon(103, "Ace of Spades", "Hand Cannon", domain.ExoticTierType, mementoMori, "Memento Mori"),
			},
		},
	}

	svc := NewService(nil, nil, &fakeSnapshotService{all: snapshots}, nil, nil)
	gotIDs := func(gear SnapshotGearFilters) []string {
		t.Helper()
		result, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
			CharacterID: "hunter", Gear: gear,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.TotalCount != len(result.Items) {
			t.Fatalf("totalCount %d != len(items) %d", result.TotalCount, len(result.Items))
		}
		ids := make([]string, len(result.Items))
		for i, item := range result.Items {
			ids[i] = item.ID
		}
		return ids
	}

	if got := gotIDs(SnapshotGearFilters{WeaponType: "hand cannon", WeaponFrame: "aggressive frame"}); !slices.Equal(got, []string{"kinetic-hc", "energy-hc", "both-slots-hc", "power-only-hc"}) {
		t.Fatalf("expected deduplicated cross-slot Aggressive Hand Cannons, got %v", got)
	}
	if got := gotIDs(SnapshotGearFilters{WeaponType: "Hand Cannon"}); len(got) != 6 {
		t.Fatalf("expected all 6 Hand Cannon loadouts when weaponFrame is omitted, got %v", got)
	}
	if got := gotIDs(SnapshotGearFilters{WeaponFrame: "Aggressive Frame"}); len(got) != 6 {
		t.Fatalf("expected weaponFrame without weaponType to be ignored, got %v", got)
	}
	if got := gotIDs(SnapshotGearFilters{WeaponType: "Hand Cannon", WeaponFrame: "Memento Mori"}); len(got) != 0 {
		t.Fatalf("expected Exotic intrinsic not to match weaponFrame, got %v", got)
	}
	if got := gotIDs(SnapshotGearFilters{
		WeaponType: "Hand Cannon", WeaponFrame: "Aggressive Frame",
		Energy: SnapshotWeaponFilter{Type: "Shotgun"},
	}); !slices.Equal(got, []string{"kinetic-hc"}) {
		t.Fatalf("expected per-slot filter to combine with cross-slot filter, got %v", got)
	}
}

func TestSnapshotLibraryCrossSlotPartialManifestFailure(t *testing.T) {
	const (
		hcHash          = 100
		shotgunHash     = 200
		aggressiveHash  = 300
		shotgunPlugHash = 400
	)
	readErr := errors.New("manifest read failed")
	inlineAggressiveHC := domain.ItemSnapshot{
		ItemHash: hcHash,
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{Name: "Crimil's Dagger", ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
			Sockets: []domain.Socket{{
				PlugHash: aggressiveHash, Name: "Aggressive Frame", ItemTypeDisplayName: "Intrinsic",
				IsEnabled: new(true), IsVisible: new(true),
			}},
		},
	}
	legacyShotgun := domain.ItemSnapshot{
		ItemHash: shotgunHash,
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{Name: "Matador", ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType},
		},
	}
	manifest := libraryManifestReaderFunc(func(ids []int64) (map[int64]domain.ItemManifest, error) {
		if slices.Equal(ids, []int64{shotgunHash}) {
			return map[int64]domain.ItemManifest{
				shotgunHash: {ItemTypeDisplayName: "Shotgun", TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{shotgunPlugHash}},
			}, nil
		}
		return nil, readErr
	})
	svc := NewService(nil, nil, &fakeSnapshotService{all: []domain.CharacterSnapshot{
		{ID: "hc-with-legacy-shotgun", Loadout: domain.Loadout{
			inventory.KineticKey: inlineAggressiveHC,
			inventory.EnergyKey:  legacyShotgun,
		}},
	}}, nil, manifest)

	result, err := svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		CharacterID: "hunter",
		Gear:        SnapshotGearFilters{WeaponType: "Hand Cannon", WeaponFrame: "Aggressive Frame"},
	})
	if err != nil || result.TotalCount != 1 || result.Items[0].ID != "hc-with-legacy-shotgun" {
		t.Fatalf("expected inline Hand Cannon match to succeed when Shotgun frame lookup fails, got %+v / %v", result, err)
	}

	// When the only possible match is a legacy Hand Cannon whose plug lookup fails, error is retryable.
	legacyHC := domain.ItemSnapshot{
		ItemHash: hcHash,
		Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{Name: "Crimil's Dagger", ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType},
		},
	}
	hcManifest := libraryManifestReaderFunc(func(ids []int64) (map[int64]domain.ItemManifest, error) {
		if slices.Equal(ids, []int64{hcHash}) {
			return map[int64]domain.ItemManifest{
				hcHash: {ItemTypeDisplayName: "Hand Cannon", TierType: domain.LegendaryTierType, IntrinsicSocketPlugHashes: []int64{aggressiveHash}},
			}, nil
		}
		return nil, readErr
	})
	svc = NewService(nil, nil, &fakeSnapshotService{all: []domain.CharacterSnapshot{
		{ID: "only-legacy-hc", Loadout: domain.Loadout{inventory.KineticKey: legacyHC}},
	}}, nil, hcManifest)
	_, err = svc.GetSnapshotsWithMetrics(t.Context(), SnapshotsWithMetricsParams{
		CharacterID: "hunter",
		Gear:        SnapshotGearFilters{WeaponType: "Hand Cannon", WeaponFrame: "Aggressive Frame"},
	})
	if !errors.Is(err, ErrLibraryManifestUnavailable) || !errors.Is(err, readErr) {
		t.Fatalf("expected retryable manifest error when only matching Hand Cannon plug fails, got %v", err)
	}
}
