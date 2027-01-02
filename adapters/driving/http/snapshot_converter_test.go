package httpadapter

import (
	"errors"
	"fmt"
	"oneTrick/api"
	"oneTrick/core/domain"
	"oneTrick/core/snapshot"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestExtractMergeSourceIDs(t *testing.T) {
	if got := ExtractMergeSourceIDs(nil); got != nil {
		t.Fatalf("expected nil for nil body, got %v", got)
	}

	got := ExtractMergeSourceIDs(&api.MergeSnapshotsJSONRequestBody{
		SourceSnapshotID:  new(" src-1 "),
		SourceSnapshotIDs: new([]string{"", "src-2", "src-1", "   ", "src-3", "src-2"}),
	})
	want := []string{"src-1", "src-2", "src-3"}
	if !slices.Equal(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
}

func TestToAPICharacterSnapshotMapsLoadoutAndMetadata(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	focusedAt := now.Add(-15 * time.Minute)
	setHash := int64(500001)
	snap := domain.CharacterSnapshot{
		ID:            "snap-1",
		Name:          "Trials Hawkmoon",
		Description:   "Adept",
		UserID:        "user-1",
		CharacterID:   "char-1",
		Hash:          "hash-1",
		CreatedAt:     now,
		UpdatedAt:     now,
		MergedFromIDs: []string{"src-1"},
		IsFocused:     true,
		FocusedAt:     new(focusedAt),
		Loadout: domain.Loadout{
			"1498876634": {
				InstanceID: "inst-1",
				Name:       "Hawkmoon",
				ItemHash:   3856705927,
				Details: domain.ItemProperties{
					BaseInfo: domain.BaseItemInfo{
						Name:                 "Hawkmoon",
						ItemHash:             3856705927,
						InstanceID:           "inst-1",
						TierType:             6,
						EquipableItemSetHash: &setHash,
					},
					HasSockets: true,
					Sockets: []domain.Socket{
						{PlugHash: 111, IsEnabled: new(true), Name: "Hammer-Forged Rifling"},
					},
				},
			},
		},
	}

	got := ToAPICharacterSnapshot(snap)
	if got.ID != "snap-1" || got.Description == nil || *got.Description != "Adept" {
		t.Fatalf("unexpected top-level snapshot mapping: %+v", got)
	}
	if !got.IsFocused || got.FocusedAt == nil || !got.FocusedAt.Equal(focusedAt) {
		t.Fatalf("expected focus metadata mapped, got isFocused=%v focusedAt=%v", got.IsFocused, got.FocusedAt)
	}

	archived := snap
	archived.MergedIntoID = "snap-target"
	gotArchived := ToAPICharacterSnapshot(archived)
	if gotArchived.IsFocused || gotArchived.FocusedAt != nil {
		t.Fatalf("expected archived snapshot focus cleared in DTO, got isFocused=%v focusedAt=%v", gotArchived.IsFocused, gotArchived.FocusedAt)
	}
	if got.MergedFromIDs == nil || len(*got.MergedFromIDs) != 1 || (*got.MergedFromIDs)[0] != "src-1" {
		t.Fatalf("unexpected MergedFromIDs: %+v", got.MergedFromIDs)
	}
	item := got.Loadout["1498876634"]
	if item.ItemProperties.BaseInfo.EquipableItemSetHash == nil || *item.ItemProperties.BaseInfo.EquipableItemSetHash != setHash {
		t.Fatalf("expected EquipableItemSetHash=%d, got %+v", setHash, item.ItemProperties.BaseInfo)
	}
	if item.ItemProperties.Sockets == nil || len(*item.ItemProperties.Sockets) != 1 {
		t.Fatalf("expected 1 mapped socket, got %+v", item.ItemProperties.Sockets)
	}
}

func TestToAPIBaseItemInfoStateAndGearTier(t *testing.T) {
	t.Run("maps bitmask flags and gearTier when populated", func(t *testing.T) {
		state := domain.ItemStateMasterwork | domain.ItemStateCrafted | domain.ItemStateHighlightedObjective | domain.ItemStateEnhanced
		got := ToAPIBaseItemInfo(domain.BaseItemInfo{
			Name:           "Rose",
			State:          new(state),
			GearTier:       new(int32(5)),
			StyleBasicInfo: &domain.BaseItemInfo{Name: "Ornament"},
		})
		if got.State == nil || *got.State != state {
			t.Fatalf("expected State=%d, got %v", state, got.State)
		}
		if got.IsMasterwork == nil || !*got.IsMasterwork ||
			got.IsCrafted == nil || !*got.IsCrafted ||
			got.IsHighlightedObjective == nil || !*got.IsHighlightedObjective ||
			got.IsEnhanced == nil || !*got.IsEnhanced {
			t.Fatalf("expected all state booleans true, got %+v", got)
		}
		if got.GearTier == nil || *got.GearTier != 5 {
			t.Fatalf("expected GearTier=5, got %v", got.GearTier)
		}
		if got.StyleBasicInfo == nil || got.StyleBasicInfo.State != nil || got.StyleBasicInfo.IsMasterwork != nil || got.StyleBasicInfo.GearTier != nil {
			t.Fatalf("expected StyleBasicInfo without instance state/gearTier, got %+v", got.StyleBasicInfo)
		}
	})

	t.Run("maps explicit zero state to false booleans", func(t *testing.T) {
		got := ToAPIBaseItemInfo(domain.BaseItemInfo{Name: "Plain", State: new(domain.ItemStateNone)})
		if got.State == nil || *got.State != 0 {
			t.Fatalf("expected State=0, got %v", got.State)
		}
		if got.IsMasterwork == nil || *got.IsMasterwork ||
			got.IsCrafted == nil || *got.IsCrafted ||
			got.IsHighlightedObjective == nil || *got.IsHighlightedObjective ||
			got.IsEnhanced == nil || *got.IsEnhanced {
			t.Fatalf("expected all state booleans false, got %+v", got)
		}
	})

	t.Run("omits state and derived booleans when nil on legacy snapshot", func(t *testing.T) {
		got := ToAPIBaseItemInfo(domain.BaseItemInfo{Name: "Legacy"})
		if got.State != nil || got.IsMasterwork != nil || got.IsCrafted != nil || got.IsHighlightedObjective != nil || got.IsEnhanced != nil || got.GearTier != nil {
			t.Fatalf("expected all optional state/gearTier fields nil, got %+v", got)
		}
	})
}

func TestSnapshotErrorConverters(t *testing.T) {
	if _, ok := ToAPIDeleteSnapshotError(fmt.Errorf("wrap: %w", snapshot.ErrNotFound)).(api.DeleteSnapshot404JSONResponse); !ok {
		t.Fatal("expected DeleteSnapshot404JSONResponse")
	}
	if _, ok := ToAPIDeleteSnapshotError(snapshot.ErrUnauthorized).(api.DeleteSnapshot401JSONResponse); !ok {
		t.Fatal("expected DeleteSnapshot401JSONResponse")
	}
	if _, ok := ToAPIDeleteSnapshotError(errors.New("boom")).(api.DeleteSnapshot500JSONResponse); !ok {
		t.Fatal("expected DeleteSnapshot500JSONResponse")
	}

	if _, ok := ToAPIMergeSnapshotsError(fmt.Errorf("%w: bad", snapshot.ErrInvalidMerge)).(api.MergeSnapshots400JSONResponse); !ok {
		t.Fatal("expected MergeSnapshots400JSONResponse")
	}
	if _, ok := ToAPIMergeSnapshotsError(snapshot.ErrUnauthorized).(api.MergeSnapshots401JSONResponse); !ok {
		t.Fatal("expected MergeSnapshots401JSONResponse")
	}
	if _, ok := ToAPIMergeSnapshotsError(snapshot.ErrNotFound).(api.MergeSnapshots404JSONResponse); !ok {
		t.Fatal("expected MergeSnapshots404JSONResponse")
	}

	if _, ok := ToAPIUpdateSnapshotError(snapshot.ErrNotFound).(api.UpdateSnapshot404JSONResponse); !ok {
		t.Fatal("expected UpdateSnapshot404JSONResponse")
	}
	if _, ok := ToAPIUpdateSnapshotError(snapshot.ErrUnauthorized).(api.UpdateSnapshot401JSONResponse); !ok {
		t.Fatal("expected UpdateSnapshot401JSONResponse")
	}

	if _, ok := ToAPISetSnapshotFocusError(t.Context(), fmt.Errorf("%w: %w", snapshot.ErrInvalidFocus, snapshot.ErrFocusLimitReached)).(api.SetSnapshotFocus400JSONResponse); !ok {
		t.Fatal("expected SetSnapshotFocus400JSONResponse")
	}
	if _, ok := ToAPISetSnapshotFocusError(t.Context(), domain.ErrInvalidCredentials).(api.SetSnapshotFocus401JSONResponse); !ok {
		t.Fatal("expected SetSnapshotFocus401JSONResponse")
	}
	if _, ok := ToAPISetSnapshotFocusError(t.Context(), snapshot.ErrUnauthorized).(api.SetSnapshotFocus403JSONResponse); !ok {
		t.Fatal("expected SetSnapshotFocus403JSONResponse")
	}
	focusNotFound, ok := ToAPISetSnapshotFocusError(t.Context(), snapshot.ErrNotFound).(api.SetSnapshotFocus404JSONResponse)
	if !ok || focusNotFound.Message != "snapshot not found" {
		t.Fatalf("expected SetSnapshotFocus404JSONResponse(snapshot not found), got %#v", focusNotFound)
	}
	focusUserNotFound, ok := ToAPISetSnapshotFocusError(t.Context(), domain.ErrUserNotFound).(api.SetSnapshotFocus404JSONResponse)
	if !ok || focusUserNotFound.Message != "user not found" {
		t.Fatalf("expected SetSnapshotFocus404JSONResponse(user not found), got %#v", focusUserNotFound)
	}
	if _, ok := ToAPISetSnapshotFocusError(t.Context(), errors.New("boom")).(api.SetSnapshotFocus500JSONResponse); !ok {
		t.Fatal("expected SetSnapshotFocus500JSONResponse")
	}

	if _, ok := ToAPIRestoreSnapshotError(t.Context(), fmt.Errorf("%w: not merged", snapshot.ErrInvalidRestore)).(api.RestoreSnapshot400JSONResponse); !ok {
		t.Fatal("expected RestoreSnapshot400JSONResponse")
	}
	if _, ok := ToAPIRestoreSnapshotError(t.Context(), domain.ErrInvalidCredentials).(api.RestoreSnapshot401JSONResponse); !ok {
		t.Fatal("expected RestoreSnapshot401JSONResponse")
	}
	if _, ok := ToAPIRestoreSnapshotError(t.Context(), snapshot.ErrUnauthorized).(api.RestoreSnapshot403JSONResponse); !ok {
		t.Fatal("expected RestoreSnapshot403JSONResponse")
	}
	restoreNotFound, ok := ToAPIRestoreSnapshotError(t.Context(), snapshot.ErrNotFound).(api.RestoreSnapshot404JSONResponse)
	if !ok || restoreNotFound.Message != "snapshot not found" {
		t.Fatalf("expected RestoreSnapshot404JSONResponse(snapshot not found), got %#v", restoreNotFound)
	}
	restoreUserNotFound, ok := ToAPIRestoreSnapshotError(t.Context(), domain.ErrUserNotFound).(api.RestoreSnapshot404JSONResponse)
	if !ok || restoreUserNotFound.Message != "user not found" {
		t.Fatalf("expected RestoreSnapshot404JSONResponse(user not found), got %#v", restoreUserNotFound)
	}
	if _, ok := ToAPIRestoreSnapshotError(t.Context(), errors.New("boom")).(api.RestoreSnapshot500JSONResponse); !ok {
		t.Fatal("expected RestoreSnapshot500JSONResponse")
	}

	makePrimaryCases := []struct {
		name string
		err  error
		want api.MakePrimarySnapshotResponseObject
	}{
		{"invalid source", snapshot.ErrInvalidRestore, api.MakePrimarySnapshot400JSONResponse{}},
		{"invalid credentials", domain.ErrInvalidCredentials, api.MakePrimarySnapshot401JSONResponse{}},
		{"non-owner", snapshot.ErrUnauthorized, api.MakePrimarySnapshot403JSONResponse{}},
		{"missing snapshot", snapshot.ErrNotFound, api.MakePrimarySnapshot404JSONResponse{}},
		{"missing user", domain.ErrUserNotFound, api.MakePrimarySnapshot404JSONResponse{}},
		{"revision conflict", snapshot.ErrRevisionConflict, api.MakePrimarySnapshot409JSONResponse{}},
		{"unexpected failure", errors.New("boom"), api.MakePrimarySnapshot500JSONResponse{}},
	}
	for _, tc := range makePrimaryCases {
		t.Run("make primary/"+tc.name, func(t *testing.T) {
			got := ToAPIMakePrimarySnapshotError(t.Context(), fmt.Errorf("make primary: %w", tc.err))
			if reflect.TypeOf(got) != reflect.TypeOf(tc.want) {
				t.Fatalf("expected %T, got %T", tc.want, got)
			}
		})
	}
}

func TestToUpdateSnapshotInput(t *testing.T) {
	omitted := ToUpdateSnapshotInput(api.UpdateSnapshotJSONRequestBody{Name: "Name Only"})
	if omitted.Name != "Name Only" || omitted.HasDescription || omitted.Description != "" {
		t.Fatalf("expected HasDescription=false when omitted, got %+v", omitted)
	}

	cleared := ToUpdateSnapshotInput(api.UpdateSnapshotJSONRequestBody{Name: "Keep", Description: new("")})
	if !cleared.HasDescription || cleared.Description != "" {
		t.Fatalf("expected HasDescription=true Description='' when empty string sent, got %+v", cleared)
	}

	updated := ToUpdateSnapshotInput(api.UpdateSnapshotJSONRequestBody{Name: "Keep", Description: new("Notes")})
	if !updated.HasDescription || updated.Description != "Notes" {
		t.Fatalf("expected HasDescription=true Description='Notes', got %+v", updated)
	}
}
