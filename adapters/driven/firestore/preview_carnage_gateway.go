package firestore

import (
	"context"
	"fmt"
	"oneTrick/core/activity"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const previewReportsCollection = "previewMatchReports"

type PreviewCarnageGateway struct {
	db   *firestore.Client
	live activity.CarnageReportGateway
}

func NewPreviewCarnageGateway(db *firestore.Client, live activity.CarnageReportGateway) *PreviewCarnageGateway {
	return &PreviewCarnageGateway{db: db, live: live}
}

type previewReportDoc struct {
	Teams   []previewTeamDoc  `firestore:"teams"`
	Entries []previewEntryDoc `firestore:"entries"`
}

type previewTeamDoc struct {
	ID       string `firestore:"id"`
	Name     string `firestore:"name"`
	Standing string `firestore:"standing"`
	Score    string `firestore:"score"`
}

type previewEntryDoc struct {
	CharacterID    string             `firestore:"characterId"`
	MembershipID   string             `firestore:"membershipId"`
	MembershipType int32              `firestore:"membershipType"`
	Name           string             `firestore:"name"`
	Class          string             `firestore:"class"`
	LightLevel     int32              `firestore:"lightLevel"`
	EmblemURL      string             `firestore:"emblemUrl"`
	Score          *statsValuePairDoc `firestore:"score"`
	PlayerStats    playerStatsDoc     `firestore:"playerStats"`
	Weapons        []previewWeaponDoc `firestore:"weapons"`
}

type previewWeaponDoc struct {
	ReferenceID int64                         `firestore:"referenceId"`
	Stats       map[string]uniqueStatValueDoc `firestore:"stats"`
}

func (g *PreviewCarnageGateway) GetPostGameCarnageReport(ctx context.Context, id string) (activity.CarnageReport, error) {
	snapshot, err := g.db.Collection(previewReportsCollection).Doc(id).Get(ctx)
	if status.Code(err) == codes.NotFound {
		return g.live.GetPostGameCarnageReport(ctx, id)
	}
	if err != nil {
		return activity.CarnageReport{}, fmt.Errorf("read preview match report %s: %w", id, err)
	}
	var doc previewReportDoc
	if err := snapshot.DataTo(&doc); err != nil {
		return activity.CarnageReport{}, fmt.Errorf("decode preview match report %s: %w", id, err)
	}
	report := activity.CarnageReport{
		ActivityDetails: activity.CarnageActivityDetails{InstanceID: id},
		Teams:           make([]activity.Team, 0, len(doc.Teams)),
		Entries:         make([]activity.CarnageEntry, 0, len(doc.Entries)),
	}
	for _, team := range doc.Teams {
		report.Teams = append(report.Teams, activity.Team{
			ID: team.ID, TeamName: team.Name, Standing: team.Standing, Score: team.Score,
		})
	}
	for _, entry := range doc.Entries {
		weapons := make([]activity.CarnageWeapon, 0, len(entry.Weapons))
		for _, weapon := range entry.Weapons {
			weapons = append(weapons, activity.CarnageWeapon{
				ReferenceID: weapon.ReferenceID, Stats: fromUniqueStatsDocMap(weapon.Stats),
			})
		}
		report.Entries = append(report.Entries, activity.CarnageEntry{
			MembershipID: entry.MembershipID, MembershipType: entry.MembershipType,
			CharacterID: entry.CharacterID, DisplayName: entry.Name, CharacterClass: entry.Class,
			LightLevel: entry.LightLevel, EmblemIconURL: entry.EmblemURL, Completed: true,
			Score: fromStatValuePairDocPtr(entry.Score), PlayerStats: fromPlayerStatsDoc(entry.PlayerStats), Weapons: weapons,
		})
	}
	return report, nil
}

func toPreviewReportDoc(report activity.CarnageReport) previewReportDoc {
	doc := previewReportDoc{
		Teams:   make([]previewTeamDoc, 0, len(report.Teams)),
		Entries: make([]previewEntryDoc, 0, len(report.Entries)),
	}
	for _, team := range report.Teams {
		doc.Teams = append(doc.Teams, previewTeamDoc{
			ID: team.ID, Name: team.TeamName, Standing: team.Standing, Score: team.Score,
		})
	}
	for _, entry := range report.Entries {
		weapons := make([]previewWeaponDoc, 0, len(entry.Weapons))
		for _, weapon := range entry.Weapons {
			weapons = append(weapons, previewWeaponDoc{
				ReferenceID: weapon.ReferenceID, Stats: toUniqueStatsDocMap(weapon.Stats),
			})
		}
		doc.Entries = append(doc.Entries, previewEntryDoc{
			MembershipID: entry.MembershipID, MembershipType: entry.MembershipType,
			CharacterID: entry.CharacterID, Name: entry.DisplayName, Class: entry.CharacterClass,
			LightLevel: entry.LightLevel, EmblemURL: entry.EmblemIconURL,
			Score: toStatValuePairDocPtr(entry.Score), PlayerStats: toPlayerStatsDoc(entry.PlayerStats), Weapons: weapons,
		})
	}
	return doc
}
