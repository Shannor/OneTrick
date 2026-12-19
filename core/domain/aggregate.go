package domain

import (
	"maps"
	"oneTrick/set"
	"slices"
	"strings"
	"time"
)

type ConfidenceLevel string

const (
	ConfidenceNotFound ConfidenceLevel = "notFound"
	ConfidenceNoMatch  ConfidenceLevel = "noMatch"
	ConfidenceLow      ConfidenceLevel = "low"
	ConfidenceMedium   ConfidenceLevel = "medium"
	ConfidenceHigh     ConfidenceLevel = "high"
)

type ConfidenceSource string

const (
	ConfidenceSourceSystem ConfidenceSource = "system"
	ConfidenceSourceUser   ConfidenceSource = "user"
)

type SnapshotLinkParticipant struct {
	UserID         string
	DisplayName    string
	CharacterClass string
	EmblemURL      string
}

type SnapshotLink struct {
	CharacterID        string
	SnapshotID         string
	OriginalSnapshotID string
	SessionID          string
	ConfidenceLevel    ConfidenceLevel
	ConfidenceSource   ConfidenceSource
	CreatedAt          time.Time
	UserID             string
	DisplayName        string
	CharacterClass     string
	EmblemURL          string
}

func (l SnapshotLink) IsValidSnapshotLink() bool {
	return strings.TrimSpace(l.SnapshotID) != "" &&
		l.ConfidenceLevel != ConfidenceNotFound &&
		l.ConfidenceLevel != ConfidenceNoMatch
}

func (l SnapshotLink) SessionIDForSnapshot(snapshotID string) string {
	if snapshotID == "" || l.SnapshotID != snapshotID || !l.IsValidSnapshotLink() {
		return ""
	}
	return strings.TrimSpace(l.SessionID)
}

func (l SnapshotLink) ActiveConfidenceLevel(snapshotID string) ConfidenceLevel {
	if strings.TrimSpace(l.SessionID) == "" && strings.TrimSpace(snapshotID) == "" {
		return ""
	}
	return l.ConfidenceLevel
}

func (l SnapshotLink) WithParticipant(p SnapshotLinkParticipant) SnapshotLink {
	out := l
	if p.UserID != "" {
		out.UserID = p.UserID
	}
	if p.DisplayName != "" {
		out.DisplayName = p.DisplayName
	}
	if p.CharacterClass != "" {
		out.CharacterClass = p.CharacterClass
	}
	if p.EmblemURL != "" {
		out.EmblemURL = p.EmblemURL
	}
	return out
}

type Aggregate struct {
	ID              string
	ActivityID      string
	SessionIDs      []string
	CharacterIDs    []string
	SnapshotIDs     []string
	ActivityDetails ActivityInfo
	SnapshotLinks   map[string]SnapshotLink
	Performance     map[string]Performance
	CreatedAt       time.Time
}

func (a Aggregate) LinkFor(characterID string) (SnapshotLink, bool) {
	if len(a.SnapshotLinks) == 0 {
		return SnapshotLink{}, false
	}
	link, ok := a.SnapshotLinks[characterID]
	return link, ok
}

func (a Aggregate) PerformanceFor(characterID string) (Performance, bool) {
	if len(a.Performance) == 0 {
		return Performance{}, false
	}
	perf, ok := a.Performance[characterID]
	return perf, ok
}

func (a Aggregate) UniqueSnapshotIDs() []string {
	if len(a.SnapshotLinks) == 0 {
		return nil
	}
	ids := set.NewOrdered[string]()
	for _, link := range a.SnapshotLinks {
		if id := strings.TrimSpace(link.SnapshotID); id != "" {
			ids.Add(id)
		}
	}
	return ids.ToSlice()
}

func (a Aggregate) IsOrphaned() bool {
	if len(a.SessionIDs) > 0 || len(a.SnapshotIDs) > 0 {
		return false
	}
	for _, link := range a.SnapshotLinks {
		if link.SnapshotID != "" || link.SessionID != "" {
			return false
		}
	}
	return true
}

func (a Aggregate) MembershipIDsFromLinks() (sessionIDs, snapshotIDs, characterIDs []string) {
	if len(a.SnapshotLinks) == 0 {
		return nil, nil, nil
	}
	sessions := set.NewOrdered[string]()
	snapshots := set.NewOrdered[string]()
	characters := set.NewOrdered[string]()

	keys := make([]string, 0, len(a.SnapshotLinks))
	for charID := range a.SnapshotLinks {
		keys = append(keys, charID)
	}
	slices.Sort(keys)

	for _, charID := range keys {
		link := a.SnapshotLinks[charID]
		if link.SessionID != "" {
			sessions.Add(link.SessionID)
		}
		if link.SnapshotID != "" {
			snapshots.Add(link.SnapshotID)
		}
		if link.CharacterID != "" {
			characters.Add(link.CharacterID)
		} else if charID != "" {
			characters.Add(charID)
		}
	}
	return sessions.ToSlice(), snapshots.ToSlice(), characters.ToSlice()
}

type SessionDetachPlan struct {
	Cleaned             Aggregate
	ClearSessionCharIDs []string
	RemoveCharIDs       []string
	SurvivingSessionIDs []string
}

func (a Aggregate) DetachSession(sessionID string) SessionDetachPlan {
	cleaned := a
	remainingSessionIDs := make([]string, 0, len(a.SessionIDs))
	surviving := set.NewOrdered[string]()
	for _, id := range a.SessionIDs {
		if id == "" || id == sessionID {
			continue
		}
		remainingSessionIDs = append(remainingSessionIDs, id)
		surviving.Add(id)
	}
	cleaned.SessionIDs = remainingSessionIDs
	cleaned.SnapshotIDs = slices.Clone(a.SnapshotIDs)
	cleaned.CharacterIDs = slices.Clone(a.CharacterIDs)

	var clearSessionCharIDs []string
	var removeCharIDs []string
	removedSet := set.New[string]()
	if len(a.SnapshotLinks) > 0 {
		cleanedLinks := make(map[string]SnapshotLink, len(a.SnapshotLinks))
		extraLinkSessions := make([]string, 0)
		for charID, link := range a.SnapshotLinks {
			if link.SessionID == sessionID {
				if link.SnapshotID != "" {
					link.SessionID = ""
					cleanedLinks[charID] = link
					clearSessionCharIDs = append(clearSessionCharIDs, charID)
				} else {
					removeCharIDs = append(removeCharIDs, charID)
					removedSet.Add(charID)
				}
				continue
			}
			if link.SessionID != "" {
				extraLinkSessions = append(extraLinkSessions, link.SessionID)
			}
			cleanedLinks[charID] = link
		}
		cleaned.SnapshotLinks = cleanedLinks
		slices.Sort(clearSessionCharIDs)
		slices.Sort(removeCharIDs)
		slices.Sort(extraLinkSessions)
		for _, sid := range extraLinkSessions {
			surviving.Add(sid)
		}
	}

	if removedSet.Size() > 0 {
		if len(a.CharacterIDs) > 0 {
			remainingCharIDs := make([]string, 0, len(a.CharacterIDs))
			for _, cid := range a.CharacterIDs {
				if !removedSet.Contains(cid) {
					remainingCharIDs = append(remainingCharIDs, cid)
				}
			}
			cleaned.CharacterIDs = remainingCharIDs
		}
		if len(a.Performance) > 0 {
			cleanedPerf := make(map[string]Performance, len(a.Performance))
			for cid, perf := range a.Performance {
				if !removedSet.Contains(cid) {
					cleanedPerf[cid] = perf
				}
			}
			cleaned.Performance = cleanedPerf
		}
	} else if a.Performance != nil {
		cleaned.Performance = maps.Clone(a.Performance)
	}

	return SessionDetachPlan{
		Cleaned:             cleaned,
		ClearSessionCharIDs: clearSessionCharIDs,
		RemoveCharIDs:       removeCharIDs,
		SurvivingSessionIDs: surviving.ToSlice(),
	}
}

type SnapshotRemovalPlan struct {
	Cleaned                      Aggregate
	ClearSnapshotCharIDs         []string
	ClearOriginalSnapshotCharIDs []string
}

func (a Aggregate) RemoveSnapshot(snapshotID string) SnapshotRemovalPlan {
	cleaned := a
	cleaned.SessionIDs = slices.Clone(a.SessionIDs)
	cleaned.CharacterIDs = slices.Clone(a.CharacterIDs)

	remainingSnapshotIDs := make([]string, 0, len(a.SnapshotIDs))
	for _, id := range a.SnapshotIDs {
		if id == "" || id == snapshotID {
			continue
		}
		remainingSnapshotIDs = append(remainingSnapshotIDs, id)
	}
	cleaned.SnapshotIDs = remainingSnapshotIDs

	var clearSnapChars []string
	var clearOrigChars []string
	if len(a.SnapshotLinks) > 0 {
		cleanedLinks := make(map[string]SnapshotLink, len(a.SnapshotLinks))
		for charID, link := range a.SnapshotLinks {
			if link.SnapshotID == snapshotID {
				link.SnapshotID = ""
				clearSnapChars = append(clearSnapChars, charID)
			}
			if link.OriginalSnapshotID == snapshotID {
				link.OriginalSnapshotID = ""
				clearOrigChars = append(clearOrigChars, charID)
			}
			cleanedLinks[charID] = link
		}
		cleaned.SnapshotLinks = cleanedLinks
		slices.Sort(clearSnapChars)
		slices.Sort(clearOrigChars)
	}
	if a.Performance != nil {
		cleaned.Performance = maps.Clone(a.Performance)
	}

	return SnapshotRemovalPlan{
		Cleaned:                      cleaned,
		ClearSnapshotCharIDs:         clearSnapChars,
		ClearOriginalSnapshotCharIDs: clearOrigChars,
	}
}

type SnapshotRebindPlan struct {
	SnapshotIDs []string
	UpdatedLink SnapshotLink
	Changed     bool
}

func (a Aggregate) RebindSnapshot(characterID, sourceSnapshotID, targetSnapshotID string) SnapshotRebindPlan {
	if characterID == "" || sourceSnapshotID == "" || targetSnapshotID == "" || sourceSnapshotID == targetSnapshotID {
		return SnapshotRebindPlan{}
	}
	existingLink, exists := a.SnapshotLinks[characterID]
	if !exists || existingLink.SnapshotID != sourceSnapshotID {
		return SnapshotRebindPlan{}
	}

	sourceStillLinkedElsewhere := false
	for cid, link := range a.SnapshotLinks {
		if cid != characterID && link.SnapshotID == sourceSnapshotID {
			sourceStillLinkedElsewhere = true
			break
		}
	}

	dedup := make([]string, 0, len(a.SnapshotIDs)+1)
	seenTarget := false
	seenSource := false
	for _, id := range a.SnapshotIDs {
		if id == "" {
			continue
		}
		if id == sourceSnapshotID {
			if !sourceStillLinkedElsewhere || seenSource {
				continue
			}
			seenSource = true
		}
		if id == targetSnapshotID {
			if seenTarget {
				continue
			}
			seenTarget = true
		}
		dedup = append(dedup, id)
	}
	if !seenTarget {
		dedup = append(dedup, targetSnapshotID)
	}

	updatedLink := existingLink
	if updatedLink.CharacterID == "" {
		updatedLink.CharacterID = characterID
	}
	updatedLink.SnapshotID = targetSnapshotID
	updatedLink.ConfidenceSource = ConfidenceSourceUser
	if updatedLink.OriginalSnapshotID == "" {
		updatedLink.OriginalSnapshotID = sourceSnapshotID
	}

	return SnapshotRebindPlan{
		SnapshotIDs: dedup,
		UpdatedLink: updatedLink,
		Changed:     true,
	}
}
