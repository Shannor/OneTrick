package domain

import (
	"cmp"
	"maps"
	"math"
	"oneTrick/set"
	"slices"
	"strings"
)

const (
	sessionTopWeaponsLimit    = 5
	sessionUnknownWeaponLabel = "Unknown Weapon"
	bungieAssetBaseURL        = "https://www.bungie.net"
	httpSchemePrefix          = "http"
	estimatedCharsPerUser     = 3
	minRatioDenominator       = 1.0
	kdaAssistWeight           = 0.5
	twoDecimalPrecisionScale  = 100.0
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
	byChar := make(map[string]ParticipantMeta, len(users)*estimatedCharsPerUser)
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
		if !ownerStats.IsFireteamCompanion(otherPerf.PlayerStats) {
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
	WeaponKillTally
	fallbackName string
	fallbackIcon string
}

type SessionSummaryDraft struct {
	session               Session
	totalMatches          int
	wins                  int
	kills                 int
	weaponKills           int
	weaponKillsIncomplete bool
	deaths                int
	assists               int
	modes                 []string
	missingModeHashes     []int64
	weapons               map[int64]weaponTally
	companionObs          []companionObservation
}

type SessionSummaryLookups struct {
	ExtraModes      []string
	ItemDefs        map[int64]ItemManifest
	ParticipantMeta map[string]ParticipantMeta
}

func EmptySessionSummary() SessionSummary {
	return SessionSummary{
		HasWeaponKills: true,
		ModesPlayed:    make([]string, 0),
		TopWeapons:     make([]SessionWeaponSummary, 0),
		Companions:     make([]SessionCompanion, 0),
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
		var mode string
		draft, mode = draft.recordMatch(i, agg)
		if mode != "" {
			modes.Add(mode)
		}
	}
	draft.modes = modes.ToSlice()
	return draft
}

func (d SessionSummaryDraft) recordMatch(matchIndex int, agg Aggregate) (SessionSummaryDraft, string) {
	var mode string
	d, mode = d.recordMode(agg.ActivityDetails)

	perf, ok := agg.Performance[d.session.CharacterID]
	if !ok {
		d.weaponKillsIncomplete = true
		return d, mode
	}
	d = d.recordCombatStats(perf.PlayerStats)
	d = d.recordWeapons(perf)
	d = d.recordCompanions(matchIndex, agg, perf.PlayerStats)
	return d, mode
}

func (d SessionSummaryDraft) recordMode(info ActivityInfo) (SessionSummaryDraft, string) {
	switch {
	case info.Mode != "":
		return d, info.Mode
	case info.ActivityHash != 0:
		d.missingModeHashes = append(d.missingModeHashes, info.ActivityHash)
	case info.ReferenceID != 0:
		d.missingModeHashes = append(d.missingModeHashes, info.ReferenceID)
	}
	return d, ""
}

func (d SessionSummaryDraft) recordCombatStats(stats PlayerStats) SessionSummaryDraft {
	if stats.IsWin() {
		d.wins++
	}
	d.kills += stats.Kills.IntValue()
	d.deaths += stats.Deaths.IntValue()
	d.assists += stats.Assists.IntValue()
	return d
}

func (d SessionSummaryDraft) recordWeapons(perf Performance) SessionSummaryDraft {
	if len(perf.Weapons) == 0 && !perf.HasWeaponStats {
		d.weaponKillsIncomplete = true
	}
	for mapKey, metrics := range perf.Weapons {
		counts, hasKills := metrics.KillTally()
		d.weaponKillsIncomplete = d.weaponKillsIncomplete || !hasKills
		d.weaponKills += counts.Kills
		refID := metrics.ItemHash(mapKey)
		if refID == 0 {
			continue
		}
		tally := d.weapons[refID]
		tally.Kills += counts.Kills
		tally.PrecisionKills += counts.PrecisionKills
		if metrics.HasDisplay || metrics.Display.Name != "" || metrics.Display.Icon != "" {
			if tally.fallbackName == "" && metrics.Display.Name != "" {
				tally.fallbackName = metrics.Display.Name
			}
			if tally.fallbackIcon == "" && metrics.Display.Icon != "" {
				tally.fallbackIcon = metrics.Display.Icon
			}
		}
		d.weapons[refID] = tally
	}
	return d
}

func (d SessionSummaryDraft) recordCompanions(matchIndex int, agg Aggregate, ownerStats PlayerStats) SessionSummaryDraft {
	links := VerifiedCompanionLinks(agg, d.session, ownerStats)
	if len(links) == 0 {
		return d
	}
	ownerWon := ownerStats.IsWin()
	for _, cl := range links {
		d.companionObs = append(d.companionObs, companionObservation{
			matchIndex:     matchIndex,
			characterID:    cl.CharacterID,
			sessionID:      cl.SessionID,
			userID:         cl.Meta.UserID,
			displayName:    cl.Meta.DisplayName,
			characterClass: cl.Meta.CharacterClass,
			emblemURL:      cl.Meta.EmblemURL,
			won:            ownerWon,
		})
	}
	return d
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

// KillDeathRatio calculates the rounded K/D used in player summaries.
func KillDeathRatio(kills, deaths int) float64 {
	return roundToTwoDecimals(RawKillDeathRatio(kills, deaths))
}

// RawKillDeathRatio is the unrounded ratio used when comparing performance to a target.
func RawKillDeathRatio(kills, deaths int) float64 {
	return float64(kills) / max(float64(deaths), minRatioDenominator)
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
	if d.weaponKillsIncomplete {
		d.weaponKills = 0
		for i := range topWeapons {
			topWeapons[i].PrecisionKills = 0
		}
	}
	companions := buildCompanions(d.session, d.companionObs, d.StampedParticipantMeta(), lookups.ParticipantMeta)

	losses := d.totalMatches - d.wins
	denom := max(float64(d.deaths), minRatioDenominator)

	return SessionSummary{
		TotalMatches:   d.totalMatches,
		Wins:           d.wins,
		Losses:         losses,
		WinRate:        roundToTwoDecimals(float64(d.wins) / float64(d.totalMatches)),
		Kills:          d.kills,
		WeaponKills:    d.weaponKills,
		HasWeaponKills: !d.weaponKillsIncomplete,
		Deaths:         d.deaths,
		Assists:        d.assists,
		KDRatio:        KillDeathRatio(d.kills, d.deaths),
		KDARatio:       roundToTwoDecimals((float64(d.kills) + float64(d.assists)*kdaAssistWeight) / denom),
		ModesPlayed:    modesSet.ToSlice(),
		TopWeapons:     topWeapons,
		Companions:     companions,
	}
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
		lookupCharID := cmp.Or(mapCharID, link.CharacterID)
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
	type rankedWeapon struct {
		SessionWeaponSummary
		hash int64
	}
	ranked := make([]rankedWeapon, 0, len(weapons))
	for hash, tally := range weapons {
		def := defs[hash]
		ranked = append(ranked, rankedWeapon{
			hash: hash,
			SessionWeaponSummary: SessionWeaponSummary{
				Name:           cmp.Or(def.Name, tally.fallbackName, sessionUnknownWeaponLabel),
				Icon:           formatBungieIconURL(cmp.Or(def.IconURL, tally.fallbackIcon)),
				Kills:          tally.Kills,
				PrecisionKills: tally.PrecisionKills,
				TierType:       def.TierType,
				TierTypeName:   def.TierTypeName,
			},
		})
	}
	slices.SortFunc(ranked, func(a, b rankedWeapon) int {
		return cmp.Or(
			cmp.Compare(b.Kills, a.Kills),
			strings.Compare(a.Name, b.Name),
			cmp.Compare(a.hash, b.hash),
		)
	})
	topWeapons := make([]SessionWeaponSummary, min(len(ranked), sessionTopWeaponsLimit))
	for i := range topWeapons {
		topWeapons[i] = ranked[i].SessionWeaponSummary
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
		userID := cmp.Or(o.userID, meta.UserID)
		if userID == "" || (ses.UserID != "" && userID == ses.UserID) {
			continue
		}
		displayName := cmp.Or(o.displayName, meta.DisplayName)
		charClass := cmp.Or(o.characterClass, meta.CharacterClass)
		emblemURL := cmp.Or(o.emblemURL, meta.EmblemURL)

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

func formatBungieIconURL(icon string) string {
	if icon != "" && !strings.HasPrefix(icon, httpSchemePrefix) {
		return bungieAssetBaseURL + icon
	}
	return icon
}

func roundToTwoDecimals(v float64) float64 {
	return math.Round(v*twoDecimalPrecisionScale) / twoDecimalPrecisionScale
}
