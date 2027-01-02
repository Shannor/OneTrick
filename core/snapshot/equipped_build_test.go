package snapshot_test

import (
	"context"
	"errors"
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"oneTrick/core/snapshot"
	"testing"
	"time"
)

func TestGetEquippedBuild(t *testing.T) {
	owner := domain.User{
		ID: "player", PrimaryMembershipID: "1234",
		Memberships: []domain.Membership{{ID: "1234", Type: 3}}, CharacterIDs: []string{"100"},
	}
	loadout := domain.Loadout{
		inventory.KineticKey: {
			InstanceID: "10001",
			ItemHash:   101,
			Details: domain.ItemProperties{
				BaseInfo: domain.BaseItemInfo{InstanceID: "10001", Name: "Rose"},
				Perks:    []domain.Perk{{Hash: 20}},
			},
		},
	}
	hash, err := loadout.Hash()
	if err != nil {
		t.Fatal(err)
	}
	legacyHash, err := loadout.LegacyHash()
	if err != nil || legacyHash == hash {
		t.Fatalf("expected a distinct legacy hash, got %q and %v", legacyHash, err)
	}
	exact := domain.CharacterSnapshot{ID: "exact", Hash: hash, UserID: owner.ID, CharacterID: "100"}
	legacy := domain.CharacterSnapshot{ID: "legacy", Hash: legacyHash, UserID: owner.ID, CharacterID: "100"}
	archived := exact
	archived.MergedIntoID = legacy.ID
	brokenArchive := exact
	brokenArchive.MergedIntoID = "missing"
	otherOwner := exact
	otherOwner.ID = "other-owner"
	otherOwner.UserID = "viewer"
	otherCharacter := exact
	otherCharacter.ID = "other-character"
	otherCharacter.CharacterID = "200"

	for _, tc := range []struct {
		name         string
		docs         []domain.CharacterSnapshot
		matchErr     error
		missingPerks bool
		want         string
	}{
		{name: "new player"},
		{name: "exact match takes priority over legacy", docs: []domain.CharacterSnapshot{exact, legacy}, want: exact.ID},
		{name: "missing perks leaves the preview without a match", docs: []domain.CharacterSnapshot{exact}, missingPerks: true},
		{name: "legacy match", docs: []domain.CharacterSnapshot{legacy}, want: legacy.ID},
		{name: "merged match resolves to active target", docs: []domain.CharacterSnapshot{archived, legacy}, want: legacy.ID},
		{name: "missing merge target is left unchanged", docs: []domain.CharacterSnapshot{brokenArchive}},
		{name: "legacy match survives missing current merge target", docs: []domain.CharacterSnapshot{brokenArchive, legacy}, want: legacy.ID},
		{name: "match must belong to owner and character", docs: []domain.CharacterSnapshot{otherOwner, otherCharacter}},
		{name: "store failure leaves the preview available", matchErr: errors.New("unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newMemSnapshotStore(tc.docs...)
			store.characterLookupErr = tc.matchErr
			gateway := &fakeLiveLoadoutReader{loadout: loadout, missingEquippedPerks: tc.missingPerks}
			svc := snapshot.NewService(store, nil, gateway, nil, nil)
			got, err := svc.GetEquippedBuild(t.Context(), owner, owner.ID, "100")
			if err != nil {
				t.Fatal(err)
			}
			if got.MatchedSnapshotID != tc.want || got.CheckedAt.IsZero() || got.Loadout[inventory.KineticKey].DisplayName() != "Rose" {
				t.Fatalf("unexpected build %+v, wanted match %q", got, tc.want)
			}
			if len(store.docs) != len(tc.docs) || len(store.histories) != 0 {
				t.Fatal("reading the equipped build wrote a snapshot or history")
			}
			for _, doc := range tc.docs {
				if store.docs[doc.ID].MergedIntoID != doc.MergedIntoID {
					t.Fatal("reading the equipped build rewrote a merge")
				}
			}
		})
	}

	t.Run("guards pre-trait hash match against mismatched weapon trait plugs", func(t *testing.T) {
		makeTraitLoadout := func(traitHash int, traitName string) domain.Loadout {
			return domain.Loadout{
				inventory.KineticKey: {
					InstanceID: "10001",
					ItemHash:   101,
					Details: domain.ItemProperties{
						HasSockets: true,
						BaseInfo:   domain.BaseItemInfo{InstanceID: "10001", Name: "Rose"},
						Perks:      []domain.Perk{{Hash: 20}},
						Sockets: []domain.Socket{
							{PlugHash: traitHash, Name: traitName, ItemTypeDisplayName: "Trait", IsEnabled: new(true), IsVisible: new(true)},
						},
					},
				},
			}
		}

		kcLoadout := makeTraitLoadout(202, "Kill Clip")
		piLoadout := makeTraitLoadout(203, "Precision Instrument")
		preTraitHash, err := kcLoadout.PreTraitHash()
		if err != nil {
			t.Fatal(err)
		}
		preTraitDoc := domain.CharacterSnapshot{
			ID:          "snap-pretrait-kc",
			Hash:        preTraitHash,
			UserID:      owner.ID,
			CharacterID: "100",
			Loadout:     kcLoadout,
		}

		// Matching traits reuse the pre-trait snapshot.
		svcSame := snapshot.NewService(newMemSnapshotStore(preTraitDoc), nil, &fakeLiveLoadoutReader{loadout: kcLoadout}, nil, nil)
		gotSame, err := svcSame.GetEquippedBuild(t.Context(), owner, owner.ID, "100")
		if err != nil || gotSame.MatchedSnapshotID != preTraitDoc.ID {
			t.Fatalf("expected pre-trait match for identical traits, got %+v err=%v", gotSame, err)
		}

		// Toggled traits with identical Perks must NOT match the Kill Clip pre-trait snapshot.
		svcDiff := snapshot.NewService(newMemSnapshotStore(preTraitDoc), nil, &fakeLiveLoadoutReader{loadout: piLoadout}, nil, nil)
		gotDiff, err := svcDiff.GetEquippedBuild(t.Context(), owner, owner.ID, "100")
		if err != nil || gotDiff.MatchedSnapshotID != "" {
			t.Fatalf("expected mismatched traits not to match pre-trait snapshot, got %+v err=%v", gotDiff, err)
		}
	})
}

func TestGetEquippedBuildRejectsViewerAndUnknownCharacterBeforeBungie(t *testing.T) {
	svc := snapshot.NewService(nil, nil, nil, nil, nil)
	owner := domain.User{ID: "player", CharacterIDs: []string{"100"}}
	_, err := svc.GetEquippedBuild(t.Context(), owner, "another-player", "100")
	if !errors.Is(err, snapshot.ErrUnauthorized) {
		t.Fatalf("viewer error = %v", err)
	}
	_, err = svc.GetEquippedBuild(t.Context(), owner, owner.ID, "200")
	if !errors.Is(err, snapshot.ErrEquippedBuildNotFound) {
		t.Fatalf("unknown character error = %v", err)
	}
}

type slowReviewStore struct{ *memSnapshotStore }

func (slowReviewStore) GetByCharacterHashes(ctx context.Context, _, _ string, _ []string) (*domain.CharacterSnapshot, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestEquippedBuildReturnsGearWhenMatchLookupTimesOut(t *testing.T) {
	owner := domain.User{
		ID: "player", PrimaryMembershipID: "1234",
		Memberships: []domain.Membership{{ID: "1234", Type: 3}}, CharacterIDs: []string{"100"},
	}
	loadout := domain.Loadout{
		inventory.KineticKey: {InstanceID: "10001", ItemHash: 101, Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{InstanceID: "10001", Name: "Rose"},
		}},
	}
	svc := snapshot.NewService(slowReviewStore{newMemSnapshotStore()}, nil, &fakeLiveLoadoutReader{loadout: loadout}, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, err := svc.GetEquippedBuild(ctx, owner, owner.ID, "100")
	if err != nil || len(got.Loadout) == 0 || ctx.Err() != nil {
		t.Fatalf("optional lookup exhausted request deadline: request=%v err=%v gear=%d", ctx.Err(), err, len(got.Loadout))
	}
}

type deadlineCaptureStore struct {
	*memSnapshotStore
	remaining time.Duration
	hasLimit  bool
}

func (s *deadlineCaptureStore) GetByCharacterHashes(ctx context.Context, _, _ string, _ []string) (*domain.CharacterSnapshot, error) {
	deadline, ok := ctx.Deadline()
	s.hasLimit = ok
	if ok {
		s.remaining = time.Until(deadline)
	}
	return nil, nil
}

func TestEquippedBuildWithEquippedMatchTimeout(t *testing.T) {
	owner := domain.User{
		ID: "player", PrimaryMembershipID: "1234",
		Memberships: []domain.Membership{{ID: "1234", Type: 3}}, CharacterIDs: []string{"100"},
	}
	loadout := domain.Loadout{
		inventory.KineticKey: {InstanceID: "10001", ItemHash: 101, Details: domain.ItemProperties{
			BaseInfo: domain.BaseItemInfo{InstanceID: "10001", Name: "Rose"},
		}},
	}
	const customTimeout = 2 * time.Second
	store := &deadlineCaptureStore{memSnapshotStore: newMemSnapshotStore()}
	svc := snapshot.NewService(
		store,
		nil,
		&fakeLiveLoadoutReader{loadout: loadout},
		nil,
		nil,
		snapshot.WithEquippedMatchTimeout(customTimeout),
		snapshot.WithEquippedMatchTimeout(-time.Second),
	)
	if _, err := svc.GetEquippedBuild(t.Context(), owner, owner.ID, "100"); err != nil {
		t.Fatal(err)
	}
	if !store.hasLimit || store.remaining <= customTimeout-500*time.Millisecond || store.remaining > customTimeout {
		t.Fatalf("expected match lookup deadline near %v, got hasLimit=%t remaining=%v", customTimeout, store.hasLimit, store.remaining)
	}
}
