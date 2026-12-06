package domain

import (
	"cmp"
	"maps"
	"math"
	"oneTrick/set"
	"slices"
	"strconv"
	"strings"
)

const (
	sessionTopWeaponsLimit      = 5
	sessionUniqueWeaponKillsKey = "uniqueWeaponKills"
	sessionUnknownWeaponLabel   = "Unknown Weapon"
	sessionBungieAssetBaseURL   = "https://www.bungie.net"
)

type ParticipantMeta struct {
	UserID         string
	DisplayName    string
	CharacterClass string
	EmblemURL      string
}

func (m ParticipantMeta) Merge(incoming ParticipantMeta) ParticipantMeta {
	if m.UserID == "" {
		m.UserID = incoming.UserID
	}
	if m.DisplayName == "" {
		m.DisplayName = incoming.DisplayName
	}
	if m.CharacterClass == "" {
		m.CharacterClass = incoming.CharacterClass
	}
	if m.EmblemURL == "" {
		m.EmblemURL = incoming.EmblemURL
	}
	return m
}

func IndexUserCharacterMeta(users []User) map[string]ParticipantMeta {
	byChar := make(map[string]ParticipantMeta, len(users)*3)
	for _, u := range users {
		if u.ID == "" {
			continue
		}
		for _, cid := range u.CharacterIDs {
			if cid == "" {
				continue
			}
			byChar[cid] = byChar[cid].Merge(ParticipantMeta{
				UserID:      u.ID,
				DisplayName: u.DisplayName,
			})
		}
		for _, ch := range u.Characters {
			if ch.ID == "" {
				continue
			}
			byChar[ch.ID] = byChar[ch.ID].Merge(ParticipantMeta{
				UserID:         u.ID,
				DisplayName:    u.DisplayName,
				CharacterClass: ch.Class,
				EmblemURL:      ch.EmblemURL,
			})
		}
	}
	return byChar
}

type VerifiedCompanionLink struct {
	CharacterID string
	SessionID   string
	SnapshotID  string
	Meta        ParticipantMeta
}

func VerifiedCompanionLinks(agg Aggregate, ses Session, ownerStats PlayerStats) []VerifiedCompanionLink {
	if agg.ActivityDetails.IsPrivate || len(agg.SnapshotLinks) <= 1 {
		return nil
	}
	links := make([]VerifiedCompanionLink, 0, len(agg.SnapshotLinks)-1)
	for mapCharID, link := range agg.SnapshotLinks {
		charID := mapCharID
		if charID == "" {
			charID = link.CharacterID
		}
		if charID == "" || charID == ses.CharacterID {
			continue
		}
		if link.SessionID == "" || link.SessionID == ses.ID {
			continue
		}
		otherPerf, ok := agg.Performance[charID]
		if !ok {
			continue
		}
		if !AreFireteamCompanions(ownerStats, otherPerf.PlayerStats) {
			continue
		}
		if ses.UserID != "" && link.UserID != "" && link.UserID == ses.UserID {
			continue
		}
		links = append(links, VerifiedCompanionLink{
			CharacterID: charID,
			SessionID:   link.SessionID,
			SnapshotID:  link.SnapshotID,
			Meta: ParticipantMeta{
				UserID:         link.UserID,
				DisplayName:    link.DisplayName,
				CharacterClass: link.CharacterClass,
				EmblemURL:      link.EmblemURL,
			},
		})
	}
	slices.SortFunc(links, func(a, b VerifiedCompanionLink) int {
		return strings.Compare(a.CharacterID, b.CharacterID)
	})
	return links
}

func AreFireteamCompanions(a, b PlayerStats) bool {
	if !sameNonZeroFireteamID(a.FireteamID, b.FireteamID) {
		return false
	}
	return sameTeamOrStanding(a, b)
}

func IsWin(stats PlayerStats) bool {
	return stats.Standing.Present && stats.Standing.Value == 0
}

type companionObservation struct {
	matchIndex     int
	characterID    string
	sessionID      string
	userID         string
	displayName    string
	characterClass string
	emblemURL      string
	won            bool
}

type weaponTally struct {
	hash         int64
	kills        int
	fallbackName string
	fallbackIcon string
}

type SessionSummaryDraft struct {
	session           Session
	totalMatches      int
	wins              int
	kills             int
	deaths            int
	assists           int
	modes             []string
	missingModeHashes []int64
	weapons           map[int64]weaponTally
	companionObs      []companionObservation
}

type SessionSummaryLookups struct {
	ExtraModes      []string
	ItemDefs        map[int64]ItemManifest
	ParticipantMeta map[string]ParticipantMeta
}

func EmptySessionSummary() SessionSummary {
	return SessionSummary{
		ModesPlayed: make([]string, 0),
		TopWeapons:  make([]SessionWeaponSummary, 0),
		Companions:  make([]SessionCompanion, 0),
	}
}

func PrepareSessionSummary(ses Session, aggregates []Aggregate) SessionSummaryDraft {
	draft := SessionSummaryDraft{
		session:      ses,
		totalMatches: len(aggregates),
		weapons:      make(map[int64]weaponTally),
	}
	if len(aggregates) == 0 {
		return draft
	}

	modes := set.NewOrdered[string]()
	for i, agg := range aggregates {
		switch {
		case agg.ActivityDetails.Mode != "":
			modes.Add(agg.ActivityDetails.Mode)
		case agg.ActivityDetails.ActivityHash != 0:
			draft.missingModeHashes = append(draft.missingModeHashes, agg.ActivityDetails.ActivityHash)
		case agg.ActivityDetails.ReferenceID != 0:
			draft.missingModeHashes = append(draft.missingModeHashes, agg.ActivityDetails.ReferenceID)
		}

		perf, ok := agg.Performance[ses.CharacterID]
		if !ok {
			continue
		}
		if IsWin(perf.PlayerStats) {
			draft.wins++
		}
		draft.kills += statPairInt(perf.PlayerStats.Kills)
		draft.deaths += statPairInt(perf.PlayerStats.Deaths)
		draft.assists += statPairInt(perf.PlayerStats.Assists)

		for mapKey, metrics := range perf.Weapons {
			refID := resolveWeaponRefID(mapKey, metrics)
			if refID == 0 {
				continue
			}
			tally, exists := draft.weapons[refID]
			if !exists {
				tally = weaponTally{hash: refID}
			}
			tally.kills += weaponKillCount(metrics)
			if metrics.HasDisplay || metrics.Display.Name != "" || metrics.Display.Icon != "" {
				if tally.fallbackName == "" && metrics.Display.Name != "" {
					tally.fallbackName = metrics.Display.Name
				}
				if tally.fallbackIcon == "" && metrics.Display.Icon != "" {
					tally.fallbackIcon = metrics.Display.Icon
				}
			}
			draft.weapons[refID] = tally
		}

		links := VerifiedCompanionLinks(agg, ses, perf.PlayerStats)
		if len(links) > 0 {
			ownerWon := IsWin(perf.PlayerStats)
			for _, cl := range links {
				draft.companionObs = append(draft.companionObs, companionObservation{
					matchIndex:     i,
					characterID:    cl.CharacterID,
					sessionID:      cl.SessionID,
					userID:         cl.Meta.UserID,
					displayName:    cl.Meta.DisplayName,
					characterClass: cl.Meta.CharacterClass,
					emblemURL:      cl.Meta.EmblemURL,
					won:            ownerWon,
				})
			}
		}
	}
	draft.modes = modes.ToSlice()
	return draft
}

func (d SessionSummaryDraft) MissingModeHashes() []int64 {
	return slices.Clone(d.missingModeHashes)
}

func (d SessionSummaryDraft) WeaponHashes() []int64 {
	if len(d.weapons) == 0 {
		return nil
	}
	hashes := make([]int64, 0, len(d.weapons))
	for h := range d.weapons {
		hashes = append(hashes, h)
	}
	return hashes
}

func (d SessionSummaryDraft) StampedParticipantMeta() map[string]ParticipantMeta {
	if len(d.companionObs) == 0 {
		return nil
	}
	metaByChar := make(map[string]ParticipantMeta, len(d.companionObs))
	for _, o := range d.companionObs {
		if o.userID == "" {
			continue
		}
		metaByChar[o.characterID] = metaByChar[o.characterID].Merge(ParticipantMeta{
			UserID:         o.userID,
			DisplayName:    o.displayName,
			CharacterClass: o.characterClass,
			EmblemURL:      o.emblemURL,
		})
	}
	return metaByChar
}

func (d SessionSummaryDraft) MissingCompanionCharIDs(preResolved map[string]ParticipantMeta) []string {
	if len(d.companionObs) == 0 {
		return nil
	}
	stamped := d.StampedParticipantMeta()
	missing := set.NewOrdered[string]()
	for _, o := range d.companionObs {
		if o.userID != "" {
			continue
		}
		if existing, ok := stamped[o.characterID]; ok && existing.UserID != "" {
			continue
		}
		if pre, ok := preResolved[o.characterID]; ok && pre.UserID != "" {
			continue
		}
		missing.Add(o.characterID)
	}
	return missing.ToSlice()
}

func (d SessionSummaryDraft) Build(lookups SessionSummaryLookups) SessionSummary {
	if d.totalMatches == 0 {
		return EmptySessionSummary()
	}

	modesSet := set.NewOrdered[string]()
	for _, m := range d.modes {
		if m != "" {
			modesSet.Add(m)
		}
	}
	for _, m := range lookups.ExtraModes {
		if m != "" {
			modesSet.Add(m)
		}
	}

	topWeapons := buildTopWeapons(d.weapons, lookups.ItemDefs)
	companions := buildCompanions(d.session, d.companionObs, d.StampedParticipantMeta(), lookups.ParticipantMeta)

	losses := d.totalMatches - d.wins
	denom := max(float64(d.deaths), 1.0)

	return SessionSummary{
		TotalMatches: d.totalMatches,
		Wins:         d.wins,
		Losses:       losses,
		WinRate:      round2(float64(d.wins) / float64(d.totalMatches)),
		Kills:        d.kills,
		Deaths:       d.deaths,
		Assists:      d.assists,
		KDRatio:      round2(float64(d.kills) / denom),
		KDARatio:     round2((float64(d.kills) + float64(d.assists)*0.5) / denom),
		ModesPlayed:  modesSet.ToSlice(),
		TopWeapons:   topWeapons,
		Companions:   companions,
	}
}

func SessionSummariesEqual(a, b *SessionSummary) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.TotalMatches != b.TotalMatches ||
		a.Wins != b.Wins ||
		a.Losses != b.Losses ||
		a.WinRate != b.WinRate ||
		a.Kills != b.Kills ||
		a.Deaths != b.Deaths ||
		a.Assists != b.Assists ||
		a.KDRatio != b.KDRatio ||
		a.KDARatio != b.KDARatio {
		return false
	}
	if !slices.Equal(a.ModesPlayed, b.ModesPlayed) {
		return false
	}
	if !slices.Equal(a.TopWeapons, b.TopWeapons) {
		return false
	}
	if len(a.Companions) != len(b.Companions) {
		return false
	}
	for i := range a.Companions {
		ca, cb := a.Companions[i], b.Companions[i]
		if ca.UserID != cb.UserID ||
			ca.DisplayName != cb.DisplayName ||
			ca.SharedMatches != cb.SharedMatches ||
			ca.Wins != cb.Wins ||
			ca.Losses != cb.Losses ||
			!slices.Equal(ca.Sessions, cb.Sessions) {
			return false
		}
	}
	return true
}

func LinkNeedsParticipantBackfill(link SnapshotLink) bool {
	return link.UserID == "" ||
		link.DisplayName == "" ||
		link.CharacterClass == "" ||
		link.EmblemURL == ""
}

func BuildAggregateParticipantPatches(
	agg Aggregate,
	metaByChar map[string]ParticipantMeta,
) map[string]SnapshotLinkParticipant {
	var patches map[string]SnapshotLinkParticipant
	for mapCharID, link := range agg.SnapshotLinks {
		key := mapCharID
		lookupCharID := firstNonEmptyString(mapCharID, link.CharacterID)
		if key == "" || lookupCharID == "" {
			continue
		}
		meta, ok := metaByChar[lookupCharID]
		if !ok {
			continue
		}
		var patch SnapshotLinkParticipant
		if link.UserID == "" && meta.UserID != "" {
			patch.UserID = meta.UserID
		}
		if link.DisplayName == "" && meta.DisplayName != "" {
			patch.DisplayName = meta.DisplayName
		}
		if link.CharacterClass == "" && meta.CharacterClass != "" {
			patch.CharacterClass = meta.CharacterClass
		}
		if link.EmblemURL == "" && meta.EmblemURL != "" {
			patch.EmblemURL = meta.EmblemURL
		}
		if patch == (SnapshotLinkParticipant{}) {
			continue
		}
		if patches == nil {
			patches = make(map[string]SnapshotLinkParticipant, len(agg.SnapshotLinks))
		}
		patches[key] = patch
	}
	return patches
}

func ApplyParticipantPatches(agg Aggregate, patches map[string]SnapshotLinkParticipant) Aggregate {
	if len(patches) == 0 {
		return agg
	}
	updatedLinks := make(map[string]SnapshotLink, len(agg.SnapshotLinks))
	maps.Copy(updatedLinks, agg.SnapshotLinks)
	for charID, patch := range patches {
		link, exists := updatedLinks[charID]
		if !exists {
			continue
		}
		updatedLinks[charID] = link.WithParticipant(patch)
	}
	agg.SnapshotLinks = updatedLinks
	return agg
}

func SortAggregatesChronological(aggs []Aggregate) {
	slices.SortFunc(aggs, func(a, b Aggregate) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
}

func CollectSessionAggregates(aggIDs []string, aggsByID map[string]Aggregate) []Aggregate {
	if len(aggIDs) == 0 {
		return nil
	}
	seen := set.New[string]()
	out := make([]Aggregate, 0, len(aggIDs))
	for _, id := range aggIDs {
		if id == "" || seen.Contains(id) {
			continue
		}
		seen.Add(id)
		if agg, ok := aggsByID[id]; ok {
			out = append(out, agg)
		}
	}
	SortAggregatesChronological(out)
	return out
}

func buildTopWeapons(weapons map[int64]weaponTally, defs map[int64]ItemManifest) []SessionWeaponSummary {
	topWeapons := make([]SessionWeaponSummary, 0, len(weapons))
	for _, tally := range weapons {
		name := tally.fallbackName
		icon := tally.fallbackIcon
		if def, found := defs[tally.hash]; found {
			if def.Name != "" {
				name = def.Name
			}
			if def.IconURL != "" {
				icon = def.IconURL
			}
		}
		if name == "" {
			name = sessionUnknownWeaponLabel
		}
		topWeapons = append(topWeapons, SessionWeaponSummary{
			Name:  name,
			Icon:  formatBungieIconURL(icon),
			Kills: tally.kills,
		})
	}
	slices.SortFunc(topWeapons, func(a, b SessionWeaponSummary) int {
		return cmp.Or(
			cmp.Compare(b.Kills, a.Kills),
			strings.Compare(a.Name, b.Name),
		)
	})
	if len(topWeapons) > sessionTopWeaponsLimit {
		topWeapons = topWeapons[:sessionTopWeaponsLimit]
	}
	return topWeapons
}

type companionSessionTally struct {
	sessionID      string
	characterID    string
	characterClass string
	emblemURL      string
	sharedMatches  int
}

type companionTally struct {
	userID        string
	displayName   string
	sharedMatches int
	wins          int
	losses        int
	sessions      map[string]*companionSessionTally
}

func buildCompanions(
	ses Session,
	obs []companionObservation,
	stamped map[string]ParticipantMeta,
	resolved map[string]ParticipantMeta,
) []SessionCompanion {
	if len(obs) == 0 {
		return make([]SessionCompanion, 0)
	}

	metaByChar := make(map[string]ParticipantMeta, len(stamped)+len(resolved))
	maps.Copy(metaByChar, stamped)
	for cid, incoming := range resolved {
		metaByChar[cid] = metaByChar[cid].Merge(incoming)
	}

	type matchEntityKey struct {
		id         string
		matchIndex int
	}

	byUser := make(map[string]*companionTally)
	seenUserMatches := set.New[matchEntityKey]()
	seenSessionMatches := set.New[matchEntityKey]()

	for _, o := range obs {
		meta := metaByChar[o.characterID]
		userID := firstNonEmptyString(o.userID, meta.UserID)
		if userID == "" || (ses.UserID != "" && userID == ses.UserID) {
			continue
		}
		displayName := firstNonEmptyString(o.displayName, meta.DisplayName)
		charClass := firstNonEmptyString(o.characterClass, meta.CharacterClass)
		emblemURL := firstNonEmptyString(o.emblemURL, meta.EmblemURL)

		tally, exists := byUser[userID]
		if !exists {
			tally = &companionTally{
				userID:      userID,
				displayName: displayName,
				sessions:    make(map[string]*companionSessionTally),
			}
			byUser[userID] = tally
		} else if tally.displayName == "" && displayName != "" {
			tally.displayName = displayName
		}

		uKey := matchEntityKey{id: userID, matchIndex: o.matchIndex}
		if !seenUserMatches.Contains(uKey) {
			seenUserMatches.Add(uKey)
			tally.sharedMatches++
			if o.won {
				tally.wins++
			} else {
				tally.losses++
			}
		}

		sesTally, sesExists := tally.sessions[o.sessionID]
		if !sesExists {
			sesTally = &companionSessionTally{
				sessionID:      o.sessionID,
				characterID:    o.characterID,
				characterClass: charClass,
				emblemURL:      emblemURL,
			}
			tally.sessions[o.sessionID] = sesTally
		} else {
			if sesTally.characterClass == "" && charClass != "" {
				sesTally.characterClass = charClass
			}
			if sesTally.emblemURL == "" && emblemURL != "" {
				sesTally.emblemURL = emblemURL
			}
		}

		sKey := matchEntityKey{id: o.sessionID, matchIndex: o.matchIndex}
		if !seenSessionMatches.Contains(sKey) {
			seenSessionMatches.Add(sKey)
			sesTally.sharedMatches++
		}
	}

	companions := make([]SessionCompanion, 0, len(byUser))
	for _, tally := range byUser {
		sessions := make([]CompanionInstance, 0, len(tally.sessions))
		for _, cs := range tally.sessions {
			sessions = append(sessions, CompanionInstance{
				SessionID:     cs.sessionID,
				CharacterID:   cs.characterID,
				Class:         cs.characterClass,
				EmblemURL:     cs.emblemURL,
				SharedMatches: cs.sharedMatches,
			})
		}
		slices.SortFunc(sessions, func(a, b CompanionInstance) int {
			return cmp.Or(
				cmp.Compare(b.SharedMatches, a.SharedMatches),
				strings.Compare(a.SessionID, b.SessionID),
			)
		})
		companions = append(companions, SessionCompanion{
			UserID:        tally.userID,
			DisplayName:   tally.displayName,
			SharedMatches: tally.sharedMatches,
			Wins:          tally.wins,
			Losses:        tally.losses,
			Sessions:      sessions,
		})
	}

	slices.SortFunc(companions, func(a, b SessionCompanion) int {
		return cmp.Or(
			cmp.Compare(b.SharedMatches, a.SharedMatches),
			cmp.Compare(b.Wins, a.Wins),
			strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)),
			strings.Compare(a.UserID, b.UserID),
		)
	})
	return companions
}

func sameNonZeroFireteamID(a, b StatValuePair) bool {
	if !a.Present || !b.Present || a.Value == 0 || a.Value != b.Value {
		return false
	}
	if a.DisplayValue != "" && b.DisplayValue != "" && a.DisplayValue != b.DisplayValue {
		return false
	}
	return true
}

func sameTeamOrStanding(a, b PlayerStats) bool {
	if a.Team.Present && b.Team.Present {
		if a.Team.Value < 0 || b.Team.Value < 0 {
			return false
		}
		return a.Team.Value == b.Team.Value
	}
	if (a.Team.Present && a.Team.Value < 0) || (b.Team.Present && b.Team.Value < 0) {
		return false
	}
	return a.Standing.Present && b.Standing.Present && a.Standing.Value == b.Standing.Value
}

func statPairInt(pair StatValuePair) int {
	if !pair.Present {
		return 0
	}
	return int(pair.Value)
}

func resolveWeaponRefID(mapKey string, metrics WeaponMetrics) int64 {
	if metrics.ReferenceID != 0 {
		return metrics.ReferenceID
	}
	parsed, err := strconv.ParseInt(mapKey, 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func weaponKillCount(metrics WeaponMetrics) int {
	if len(metrics.Stats) == 0 {
		return 0
	}
	kills := 0
	for statKey, statVal := range metrics.Stats {
		isKillStat := statKey == sessionUniqueWeaponKillsKey || statVal.Name == sessionUniqueWeaponKillsKey
		if isKillStat && statVal.Basic.Present {
			kills += int(statVal.Basic.Value)
		}
	}
	return kills
}

func formatBungieIconURL(icon string) string {
	if icon != "" && !strings.HasPrefix(icon, "http") {
		return sessionBungieAssetBaseURL + icon
	}
	return icon
}

func firstNonEmptyString(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
