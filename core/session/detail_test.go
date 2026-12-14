package session

import (
	"errors"
	"oneTrick/core/domain"
	"slices"
	"testing"
	"time"
)

func TestGetSessionDetailProjectsVerifiedFireteam(t *testing.T) {
	sessionStore := newFakeSessionStore()
	sessionStore.docs["session"] = domain.Session{
		UserID: "user-owner", CharacterID: "owner", AggregateIDs: []string{"older", "newer"},
	}
	aggregateStore := newFakeAggregateStore()
	period := time.Date(2026, time.April, 1, 20, 0, 0, 0, time.UTC)
	links := map[string]domain.SnapshotLink{
		"owner":     {SessionID: "session", SnapshotID: "owner-snapshot", ConfidenceLevel: domain.ConfidenceHigh},
		"companion": {SessionID: "companion-session", SnapshotID: "companion-snapshot", UserID: "user-companion"},
		"opponent":  {SessionID: "opponent-session", SnapshotID: "opponent-snapshot", UserID: "user-opponent"},
	}
	performance := map[string]domain.Performance{
		"owner":     makeCompanionPerf(0, 1, 42, "42"),
		"companion": makeCompanionPerf(0, 1, 42, "42"),
		"opponent":  makeCompanionPerf(1, 2, 42, "42"),
	}
	aggregateStore.seed(domain.Aggregate{
		ID: "older", ActivityDetails: domain.ActivityInfo{Period: period, IsPrivate: true},
		SnapshotLinks: links, Performance: performance,
	})
	aggregateStore.seed(domain.Aggregate{
		ID: "newer", ActivityDetails: domain.ActivityInfo{InstanceID: "activity", Period: period.Add(time.Minute)},
		SnapshotLinks: links, Performance: performance,
	})
	snapshots := &fakeSnapshotReader{}
	service := NewService(sessionStore, aggregateStore, snapshots, nil, nil)

	got, err := service.GetSessionDetail(t.Context(), "session")
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.ID != "session" || len(got.Matches) != 2 {
		t.Fatalf("unexpected session or match count: %+v", got)
	}
	newer, older := got.Matches[0], got.Matches[1]
	if newer.ID != "newer" || newer.ActivityID != "activity" || newer.SnapshotID != "owner-snapshot" ||
		newer.ConfidenceLevel != domain.ConfidenceHigh || !newer.HasPerformance || !newer.Won ||
		newer.Kills != 10 || newer.Deaths != 5 || newer.Assists != 3 {
		t.Fatalf("unexpected public match: %+v", newer)
	}
	wantCompanions := []SessionMatchCompanion{{
		CharacterID: "companion", SessionID: "companion-session", SnapshotID: "companion-snapshot",
		HasPerformance: true, Kills: 10, Deaths: 5, Assists: 3,
	}}
	if !slices.Equal(newer.Companions, wantCompanions) {
		t.Fatalf("got companions %+v, want %+v", newer.Companions, wantCompanions)
	}
	if older.ID != "older" || !older.IsPrivate || len(older.Companions) != 0 {
		t.Fatalf("unexpected private match: %+v", older)
	}
	if len(got.Participants) != 1 || got.Participants["companion"].UserID != "user-companion" {
		t.Fatalf("unexpected participants: %+v", got.Participants)
	}
	if len(got.Loadouts) != 1 || got.Loadouts["owner-snapshot"].ID != "owner-snapshot" || len(got.CompanionLoadouts) != 1 {
		t.Fatalf("unexpected loadouts: %+v / %+v", got.Loadouts, got.CompanionLoadouts)
	}
	if snapshots.getByIDsCalls.Load() != 1 || !slices.Equal(snapshots.capturedIDs, []string{"owner-snapshot", "companion-snapshot"}) {
		t.Fatalf("expected one snapshot batch limited to verified players, got %v", snapshots.capturedIDs)
	}
}

func TestGetSessionDetailEmptyAndInvalid(t *testing.T) {
	store := newFakeSessionStore()
	store.docs["empty"] = domain.Session{ID: "empty"}
	service := NewService(store, nil, nil, nil, nil)
	for _, id := range []string{" ", "invalid/id", "invalid\xff"} {
		if _, err := service.GetSessionDetail(t.Context(), id); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("GetSessionDetail(%q) returned %v, want ErrInvalidRequest", id, err)
		}
	}
	if store.getCalls.Load() != 0 {
		t.Fatal("invalid IDs reached the store")
	}
	empty, err := service.GetSessionDetail(t.Context(), "empty")
	if err != nil {
		t.Fatal(err)
	}
	if empty.Session.AggregateIDs == nil || empty.Matches == nil || empty.Loadouts == nil ||
		empty.CompanionLoadouts == nil || empty.Participants == nil || len(empty.Matches) != 0 {
		t.Fatalf("expected initialized empty collections, got %+v", empty)
	}
}

func TestGetSessionDetailWeaponMetadata(t *testing.T) {
	store := newFakeSessionStore()
	store.docs["session"] = domain.Session{CharacterID: "owner", AggregateIDs: []string{"one", "two"}}
	aggregates := newFakeAggregateStore()
	for _, id := range []string{"one", "two"} {
		seen := weaponMetrics(0, 5, "Stored Rose", "/rose.png")
		seen.Stats["uniqueWeaponPrecisionKills"] = domain.UniqueStatValue{Basic: statVal(3)}
		aggregates.seed(domain.Aggregate{
			ID: id,
			Performance: map[string]domain.Performance{
				"owner":     {Weapons: map[string]domain.WeaponMetrics{"101": seen, "102": weaponMetrics(102, 2, "", "")}},
				"companion": {Weapons: map[string]domain.WeaponMetrics{"103": weaponMetrics(103, 7, "Companion weapon", "")}},
			},
		})
	}

	manifest := &fakeManifestReader{items: map[int64]domain.ItemManifest{
		101: {Name: "Rose", IconURL: "/manifest-rose.png", ItemTypeDisplayName: "Hand Cannon", TierType: 5},
	}}
	service := NewService(store, aggregates, nil, nil, manifest)
	detail, err := service.GetSessionDetail(t.Context(), "session")
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.itemBatches) != 1 || !slices.Equal(manifest.itemBatches[0], []int64{101, 102}) {
		t.Fatalf("expected one manifest batch for the owner weapon hashes, got %v", manifest.itemBatches)
	}
	if len(detail.Matches) != 2 || len(detail.WeaponMetadata) != 2 {
		t.Fatalf("unexpected matches or metadata: %+v", detail)
	}
	for _, match := range detail.Matches {
		if want := (domain.WeaponKillTally{Kills: 5, PrecisionKills: 3}); len(match.WeaponKills) != 2 ||
			match.WeaponKills[101] != want || match.WeaponKills[102].Kills != 2 {
			t.Fatalf("unexpected owner weapon tallies: %+v", match.WeaponKills)
		}
	}
	want := SessionWeaponMetadata{Name: "Rose", Icon: "https://www.bungie.net/manifest-rose.png", ItemTypeDisplayName: "Hand Cannon", TierType: 5}
	if detail.WeaponMetadata[101] != want || detail.WeaponMetadata[102].Name != "Unknown Weapon" {
		t.Fatalf("unexpected weapon metadata: %+v", detail.WeaponMetadata)
	}

	manifest.getItemsErr = errors.New("manifest unavailable")
	detail, err = service.GetSessionDetail(t.Context(), "session")
	if err != nil || detail.WeaponMetadata[101].Name != "Stored Rose" ||
		detail.WeaponMetadata[101].Icon != "https://www.bungie.net/rose.png" {
		t.Fatalf("expected stored metadata fallback, got %+v, err=%v", detail.WeaponMetadata, err)
	}
}
