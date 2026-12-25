package httpadapter

import (
	"oneTrick/api"
	"oneTrick/core/inventory"
	"oneTrick/core/telemetry"
	"slices"
	"testing"
	"time"
)

func TestToTelemetryQuery(t *testing.T) {
	from := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	q := ToTelemetryQuery(api.GetCharacterTelemetryRequestObject{
		UserID:      "u1",
		CharacterID: "c1",
		Params: api.GetCharacterTelemetryParams{
			From:       &from,
			To:         &to,
			GameMode:   new(api.GameModeTrials),
			SnapshotID: new("snap-1"),
			Limit:      new(125),
		},
	})

	if q.UserID != "u1" || q.CharacterID != "c1" || !q.From.Equal(from) || !q.To.Equal(to) || q.GameMode != telemetry.GameModeTrials || q.SnapshotID != "snap-1" || q.Limit != 125 {
		t.Fatalf("unexpected converted query: %+v", q)
	}

	empty := ToTelemetryQuery(api.GetCharacterTelemetryRequestObject{
		UserID:      "u1",
		CharacterID: "c1",
	})
	if !empty.From.IsZero() || !empty.To.IsZero() || empty.GameMode != "" || empty.SnapshotID != "" || empty.Limit != 0 {
		t.Fatalf("expected zero optional query fields, got %+v", empty)
	}
}

func TestToAPITelemetryResponse(t *testing.T) {
	period := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	resp := ToAPITelemetryResponse(telemetry.Result{
		Matches: []telemetry.Match{
			{
				ActivityID:           "act-1",
				Period:               period,
				Location:             "Javelin-4",
				Activity:             "Trials of Osiris",
				EstimatedGameMode:    telemetry.GameModeTrials,
				Kills:                14,
				Deaths:               5,
				Assists:              6,
				Won:                  true,
				TimePlayedSeconds:    512,
				HasTimePlayedSeconds: true,
				SessionID:            "sess-1",
				SnapshotID:           "snap-1",
				OriginalSnapshotID:   "snap-orig",
				SnapshotConfidence:   telemetry.ConfidenceHigh,
				WeaponKills:          map[int64]int{1001: 9, 1002: 3, 9999: 0},
				WeaponPrecisionKills: map[int64]int{1001: 6, 1002: 0},
			},
			{
				ActivityID: "act-2",
				Period:     period.Add(time.Minute),
				Location:   "Burnout",
				Activity:   "Control",
			},
		},
		Snapshots: map[string]telemetry.SnapshotSummary{
			"snap-1": {
				ID:        "snap-1",
				Name:      "Solar Hand Cannon",
				IsFocused: true,
				FocusedAt: new(period.Add(-time.Hour)),
				Kinetic: &telemetry.WeaponSummary{
					ItemHash:            1001,
					Name:                "Rose",
					Icon:                "https://www.bungie.net/rose.png",
					BucketHash:          inventory.Kinetic,
					ItemTypeDisplayName: "Hand Cannon",
					TierType:            5,
					InstanceID:          "inst-rose-1",
					TraitPerks: []telemetry.TraitPerk{
						{Hash: 201, Name: "Slideshot", Icon: "https://www.bungie.net/slideshot.png"},
						{Hash: 202, Name: "Kill Clip"},
					},
					IntrinsicFrame: telemetry.IntrinsicFrame{
						Hash: 3661387068,
						Name: "Lightweight Frame",
						Icon: "https://www.bungie.net/lightweight.png",
					},
				},
				Energy: &telemetry.WeaponSummary{
					ItemHash:            1002,
					Name:                "Matador 64",
					BucketHash:          inventory.Energy,
					ItemTypeDisplayName: "Shotgun",
					TierType:            5,
					IntrinsicFrame: telemetry.IntrinsicFrame{
						Hash: 1322370662,
						Name: "Precision Frame",
					},
				},
				Power: &telemetry.WeaponSummary{
					ItemHash:   1003,
					Name:       "Wardcliff Coil",
					BucketHash: inventory.Power,
					TierType:   6,
				},
				ExoticArmor: &telemetry.ExoticArmorSummary{
					ItemHash:            2005,
					Name:                "Relativism",
					Icon:                "https://www.bungie.net/relativism.png",
					BucketHash:          inventory.ClassArmor,
					ItemTypeDisplayName: "Hunter Cloak",
					TierType:            6,
					PerkHashes:          []int64{9001, 9002},
				},
				Subclass: &telemetry.SubclassSummary{
					ItemHash: 3001,
					Name:     "Prismatic",
					Icon:     "https://www.bungie.net/prismatic.png",
				},
			},
			"snap-orig": {
				ID:   "snap-orig",
				Name: "Old Wormhusk",
				ExoticArmor: &telemetry.ExoticArmorSummary{
					ItemHash:   2001,
					Name:       "Wormhusk Crown",
					BucketHash: inventory.HelmetArmor,
					TierType:   6,
				},
			},
		},
		Weapons: map[int64]telemetry.WeaponSummary{
			1001: {
				ItemHash:            1001,
				Name:                "Rose",
				Icon:                "https://www.bungie.net/rose.png",
				BucketHash:          inventory.Kinetic,
				ItemTypeDisplayName: "Hand Cannon",
				TierType:            5,
				IntrinsicFrame: telemetry.IntrinsicFrame{
					Hash: 3661387068,
					Name: "Lightweight Frame",
					Icon: "https://www.bungie.net/lightweight.png",
				},
			},
			4001: {
				ItemHash: 4001,
				Name:     "Unknown Weapon",
				TierType: 0,
			},
		},
		TotalCount: 42,
		Truncated:  true,
	}, 60*time.Second)

	if resp.Headers.CacheControl != "public, max-age=60" || resp.Headers.CDNCacheControl != "public, max-age=60" {
		t.Fatalf("unexpected cache headers: %+v", resp.Headers)
	}
	if resp.Body.TotalCount != 42 || !resp.Body.Truncated || len(resp.Body.Matches) != 2 || len(resp.Body.Snapshots) != 2 || len(resp.Body.Weapons) != 2 {
		t.Fatalf("unexpected response metadata: %+v", resp.Body)
	}
	m0 := resp.Body.Matches[0]
	if m0.EstimatedGameMode == nil || *m0.EstimatedGameMode != api.GameModeTrials ||
		m0.TimePlayedSeconds == nil || *m0.TimePlayedSeconds != 512 ||
		m0.SessionID == nil || *m0.SessionID != "sess-1" ||
		m0.SnapshotID == nil || *m0.SnapshotID != "snap-1" ||
		m0.OriginalSnapshotID == nil || *m0.OriginalSnapshotID != "snap-orig" ||
		m0.SnapshotConfidence == nil || *m0.SnapshotConfidence != api.HighConfidenceLevel {
		t.Fatalf("unexpected populated match DTO: %+v", m0)
	}
	if m0.WeaponKills == nil || len(*m0.WeaponKills) != 2 || (*m0.WeaponKills)["1001"] != 9 || (*m0.WeaponKills)["1002"] != 3 {
		t.Fatalf("unexpected match weaponKills DTO: %+v", m0.WeaponKills)
	}
	if m0.WeaponPrecisionKills == nil || len(*m0.WeaponPrecisionKills) != 1 || (*m0.WeaponPrecisionKills)["1001"] != 6 {
		t.Fatalf("unexpected match weaponPrecisionKills DTO: %+v", m0.WeaponPrecisionKills)
	}
	m1 := resp.Body.Matches[1]
	if m1.EstimatedGameMode != nil || m1.TimePlayedSeconds != nil || m1.SessionID != nil || m1.SnapshotID != nil ||
		m1.OriginalSnapshotID != nil || m1.SnapshotConfidence != nil || m1.WeaponKills != nil || m1.WeaponPrecisionKills != nil {
		t.Fatalf("expected nil optional pointers on sparse match DTO, got %+v", m1)
	}

	s1 := resp.Body.Snapshots["snap-1"]
	if s1.ID != "snap-1" || s1.Name != "Solar Hand Cannon" || !s1.IsFocused || s1.FocusedAt == nil || !s1.FocusedAt.Equal(period.Add(-time.Hour)) {
		t.Fatalf("unexpected snap-1 header: %+v", s1)
	}
	if s1.Kinetic == nil || s1.Kinetic.ItemHash != 1001 || s1.Kinetic.BucketHash == nil || *s1.Kinetic.BucketHash != inventory.Kinetic ||
		s1.Kinetic.Icon == nil || *s1.Kinetic.Icon != "https://www.bungie.net/rose.png" ||
		s1.Kinetic.ItemTypeDisplayName == nil || *s1.Kinetic.ItemTypeDisplayName != "Hand Cannon" || s1.Kinetic.TierType != 5 ||
		s1.Kinetic.InstanceID == nil || *s1.Kinetic.InstanceID != "inst-rose-1" {
		t.Fatalf("unexpected snap-1 kinetic DTO: %+v", s1.Kinetic)
	}
	if s1.Kinetic.TraitPerks == nil || len(*s1.Kinetic.TraitPerks) != 2 ||
		(*s1.Kinetic.TraitPerks)[0].Hash != 201 || (*s1.Kinetic.TraitPerks)[0].Name != "Slideshot" ||
		(*s1.Kinetic.TraitPerks)[0].Icon == nil || *(*s1.Kinetic.TraitPerks)[0].Icon != "https://www.bungie.net/slideshot.png" ||
		(*s1.Kinetic.TraitPerks)[1].Hash != 202 || (*s1.Kinetic.TraitPerks)[1].Name != "Kill Clip" ||
		(*s1.Kinetic.TraitPerks)[1].Icon != nil {
		t.Fatalf("unexpected snap-1 kinetic traitPerks DTO: %+v", s1.Kinetic.TraitPerks)
	}
	if s1.Kinetic.IntrinsicFrame == nil || s1.Kinetic.IntrinsicFrame.Hash != 3661387068 ||
		s1.Kinetic.IntrinsicFrame.Name != "Lightweight Frame" ||
		s1.Kinetic.IntrinsicFrame.Icon == nil || *s1.Kinetic.IntrinsicFrame.Icon != "https://www.bungie.net/lightweight.png" {
		t.Fatalf("unexpected snap-1 kinetic intrinsicFrame DTO: %+v", s1.Kinetic.IntrinsicFrame)
	}
	if s1.Energy == nil || s1.Energy.ItemHash != 1002 ||
		s1.Energy.IntrinsicFrame == nil || s1.Energy.IntrinsicFrame.Hash != 1322370662 ||
		s1.Energy.IntrinsicFrame.Name != "Precision Frame" || s1.Energy.IntrinsicFrame.Icon != nil ||
		s1.Power == nil || s1.Power.ItemHash != 1003 || s1.Power.IntrinsicFrame != nil {
		t.Fatalf("unexpected snap-1 energy/power DTOs: energy=%+v power=%+v", s1.Energy, s1.Power)
	}
	if s1.ExoticArmor == nil || s1.ExoticArmor.ItemHash != 2005 || s1.ExoticArmor.BucketHash != inventory.ClassArmor ||
		s1.ExoticArmor.PerkHashes == nil || !slices.Equal(*s1.ExoticArmor.PerkHashes, []int64{9001, 9002}) {
		t.Fatalf("unexpected snap-1 exoticArmor DTO: %+v", s1.ExoticArmor)
	}
	if s1.Subclass == nil || s1.Subclass.ItemHash != 3001 || s1.Subclass.Name != "Prismatic" ||
		s1.Subclass.Icon == nil || *s1.Subclass.Icon != "https://www.bungie.net/prismatic.png" {
		t.Fatalf("unexpected snap-1 subclass DTO: %+v", s1.Subclass)
	}

	sOrig := resp.Body.Snapshots["snap-orig"]
	if sOrig.IsFocused || sOrig.FocusedAt != nil {
		t.Fatalf("expected unfocused snap-orig DTO, got %+v", sOrig)
	}
	if sOrig.ExoticArmor == nil || sOrig.ExoticArmor.PerkHashes != nil {
		t.Fatalf("expected nil perkHashes on non-class-item exotic armor, got %+v", sOrig.ExoticArmor)
	}

	if w := resp.Body.Weapons["1001"]; w.ItemHash != 1001 || w.Name != "Rose" || w.BucketHash == nil || *w.BucketHash != inventory.Kinetic ||
		w.InstanceID != nil || w.TraitPerks != nil ||
		w.IntrinsicFrame == nil || w.IntrinsicFrame.Hash != 3661387068 || w.IntrinsicFrame.Name != "Lightweight Frame" ||
		w.IntrinsicFrame.Icon == nil || *w.IntrinsicFrame.Icon != "https://www.bungie.net/lightweight.png" {
		t.Fatalf("unexpected weapons[1001] DTO: %+v", w)
	}
	if w := resp.Body.Weapons["4001"]; w.ItemHash != 4001 || w.BucketHash != nil || w.Icon != nil || w.ItemTypeDisplayName != nil || w.TierType != 0 || w.IntrinsicFrame != nil {
		t.Fatalf("unexpected sparse weapons[4001] DTO: %+v", w)
	}
}

func TestTelemetryCacheHeaders(t *testing.T) {
	cc, cdn := TelemetryCacheHeaders(0)
	if cc != "no-store" || cdn != "no-store" {
		t.Fatalf("expected no-store for 0 ttl, got cc=%q cdn=%q", cc, cdn)
	}
	cc, cdn = TelemetryCacheHeaders(500 * time.Millisecond)
	if cc != "no-store" || cdn != "no-store" {
		t.Fatalf("expected no-store for sub-second ttl, got cc=%q cdn=%q", cc, cdn)
	}
	cc, cdn = TelemetryCacheHeaders(90 * time.Second)
	if cc != "public, max-age=90" || cdn != "public, max-age=90" {
		t.Fatalf("expected public, max-age=90, got cc=%q cdn=%q", cc, cdn)
	}
}
