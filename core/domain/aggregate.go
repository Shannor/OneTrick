package domain

import (
	"cmp"
	"maps"
	"oneTrick/set"
	"oneTrick/utils"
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

func (l SnapshotLink) OriginSnapshotID() string {
	return cmp.Or(l.OriginalSnapshotID, l.SnapshotID)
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
		SnapshotIDs: replaceSnapshotIDInSlice(a.SnapshotIDs, a.SnapshotLinks, characterID, sourceSnapshotID, targetSnapshotID),
		UpdatedLink: updatedLink,
		Changed:     true,
	}
}

func CanRestoreSnapshotLink(characterID, mergedIntoID, restoredSnapshotID string) bool {
	return characterID != "" && mergedIntoID != "" && restoredSnapshotID != "" && mergedIntoID != restoredSnapshotID
}

func (a Aggregate) RestoreSnapshot(characterID, mergedIntoID, restoredSnapshotID string) SnapshotRebindPlan {
	if !CanRestoreSnapshotLink(characterID, mergedIntoID, restoredSnapshotID) {
		return SnapshotRebindPlan{}
	}
	existingLink, exists := a.SnapshotLinks[characterID]
	if !exists || existingLink.SnapshotID != mergedIntoID || existingLink.OriginalSnapshotID != restoredSnapshotID {
		return SnapshotRebindPlan{}
	}

	updatedLink := existingLink
	if updatedLink.CharacterID == "" {
		updatedLink.CharacterID = characterID
	}
	updatedLink.SnapshotID = restoredSnapshotID
	updatedLink.OriginalSnapshotID = ""

	return SnapshotRebindPlan{
		SnapshotIDs: replaceSnapshotIDInSlice(a.SnapshotIDs, a.SnapshotLinks, characterID, mergedIntoID, restoredSnapshotID),
		UpdatedLink: updatedLink,
		Changed:     true,
	}
}

func CanMakePrimarySnapshotLink(characterID, oldPrimaryID, newPrimaryID string) bool {
	return characterID != "" && oldPrimaryID != "" && newPrimaryID != "" && oldPrimaryID != newPrimaryID
}

// MakePrimarySnapshot rebinds an aggregate linked to oldPrimaryID onto
// newPrimaryID while preserving provenance: newPrimary's own matches clear
// OriginalSnapshotID, oldPrimary's own matches record oldPrimaryID, and sibling
// matches preserve their existing OriginalSnapshotID.
func (a Aggregate) MakePrimarySnapshot(characterID, oldPrimaryID, newPrimaryID string) SnapshotRebindPlan {
	if !CanMakePrimarySnapshotLink(characterID, oldPrimaryID, newPrimaryID) {
		return SnapshotRebindPlan{}
	}
	existingLink, exists := a.SnapshotLinks[characterID]
	if !exists || existingLink.SnapshotID != oldPrimaryID {
		return SnapshotRebindPlan{}
	}

	updatedLink := existingLink
	if updatedLink.CharacterID == "" {
		updatedLink.CharacterID = characterID
	}
	updatedLink.SnapshotID = newPrimaryID
	switch existingLink.OriginalSnapshotID {
	case newPrimaryID:
		updatedLink.OriginalSnapshotID = ""
	case "":
		updatedLink.OriginalSnapshotID = oldPrimaryID
	default:
		// Sibling match keeps its original source snapshot ID unchanged.
	}

	return SnapshotRebindPlan{
		SnapshotIDs: replaceSnapshotIDInSlice(a.SnapshotIDs, a.SnapshotLinks, characterID, oldPrimaryID, newPrimaryID),
		UpdatedLink: updatedLink,
		Changed:     true,
	}
}

func replaceSnapshotIDInSlice(ids []string, links map[string]SnapshotLink, characterID, fromSnapshotID, toSnapshotID string) []string {
	fromStillLinkedElsewhere := hasOtherCharacterSnapshotLink(links, characterID, fromSnapshotID)

	dedup := make([]string, 0, len(ids)+1)
	seenTo := false
	seenFrom := false
	for _, id := range ids {
		if id == "" {
			continue
		}
		if id == fromSnapshotID {
			if !fromStillLinkedElsewhere || seenFrom {
				continue
			}
			seenFrom = true
		}
		if id == toSnapshotID {
			if seenTo {
				continue
			}
			seenTo = true
		}
		dedup = append(dedup, id)
	}
	if !seenTo {
		dedup = append(dedup, toSnapshotID)
	}
	return dedup
}

func hasOtherCharacterSnapshotLink(links map[string]SnapshotLink, characterID, snapshotID string) bool {
	if snapshotID == "" {
		return false
	}
	for cid, link := range links {
		if cid != characterID && link.SnapshotID == snapshotID {
			return true
		}
	}
	return false
}

// ResolveActiveSnapshotLinks resolves auto-forwarded snapshot links against
// loaded merge targets (id -> mergedIntoID; missing keys represent absent docs
// and empty values represent active unmerged docs), following up to one hop.
func ResolveActiveSnapshotLinks(
	links map[string]SnapshotLink,
	mergedIntoByID map[string]string,
) (map[string]SnapshotLink, bool) {
	if len(links) == 0 || len(mergedIntoByID) == 0 {
		return links, false
	}
	resolved := make(map[string]SnapshotLink, len(links))
	anyChanged := false
	for charID, link := range links {
		updated := link
		originID := link.OriginSnapshotID()
		if originID != "" {
			if direct, ok := mergedIntoByID[originID]; ok {
				if direct == "" {
					if link.OriginalSnapshotID != "" || link.SnapshotID != originID {
						updated.SnapshotID = originID
						updated.OriginalSnapshotID = ""
						anyChanged = true
					}
				} else if next, directExists := mergedIntoByID[direct]; directExists {
					activeTarget := direct
					if next != "" && next != originID && next != direct {
						activeTarget = next
					}
					if activeTarget != link.SnapshotID || link.OriginalSnapshotID == "" {
						updated.SnapshotID = activeTarget
						updated.OriginalSnapshotID = cmp.Or(link.OriginalSnapshotID, originID)
						anyChanged = true
					}
				}
			}
		}
		resolved[charID] = updated
	}
	return resolved, anyChanged
}

// IsSnapshotMergedInto reports whether sourceID currently forwards to
// expectedTargetID (directly or via one hop) in loaded merge targets.
func IsSnapshotMergedInto(sourceID, expectedTargetID string, mergedIntoByID map[string]string) bool {
	if sourceID == "" || expectedTargetID == "" || sourceID == expectedTargetID {
		return false
	}
	directTarget, found := mergedIntoByID[sourceID]
	if !found || directTarget == "" {
		return false
	}
	if directTarget == expectedTargetID {
		return true
	}
	nextTarget, found := mergedIntoByID[directTarget]
	return found && nextTarget == expectedTargetID
}

type SessionLinkUpdatePlan struct {
	ResolvedSnapshotIDs     []string
	CommittedSnapshotIDs    []string
	RebuildSnapshotIDs      bool
	ClearOriginalSnapshotID bool
}

func (a Aggregate) PlanSessionLinkUpdate(
	characterID string,
	incoming SnapshotLink,
	resolved SnapshotLink,
	incomingSnapshotIDs []string,
) SessionLinkUpdatePlan {
	linkChanged := incoming.SnapshotID != resolved.SnapshotID ||
		incoming.OriginalSnapshotID != resolved.OriginalSnapshotID

	resolvedSnapshotIDs := incomingSnapshotIDs
	if linkChanged {
		resolvedSnapshotIDs = replaceSnapshotID(incomingSnapshotIDs, incoming.SnapshotID, resolved.SnapshotID)
	}

	prevLink := a.SnapshotLinks[characterID]
	clearOriginal := resolved.OriginalSnapshotID == "" &&
		(incoming.OriginalSnapshotID != "" || prevLink.OriginalSnapshotID != "")
	rebuild := linkChanged || (prevLink.SnapshotID != "" && prevLink.SnapshotID != resolved.SnapshotID)

	var committedSnapshotIDs []string
	switch {
	case rebuild:
		rebuilt := slices.Clone(a.SnapshotIDs)
		for _, id := range resolvedSnapshotIDs {
			if id != "" && !slices.Contains(rebuilt, id) {
				rebuilt = append(rebuilt, id)
			}
		}
		staleCandidates := utils.UniqueNonZero([]string{incoming.SnapshotID, prevLink.SnapshotID})
		for _, staleID := range staleCandidates {
			if staleID == resolved.SnapshotID || hasOtherCharacterSnapshotLink(a.SnapshotLinks, characterID, staleID) {
				continue
			}
			rebuilt = slices.DeleteFunc(rebuilt, func(id string) bool { return id == staleID })
		}
		committedSnapshotIDs = rebuilt
	case len(resolvedSnapshotIDs) > 0:
		committedSnapshotIDs = utils.UnionNonZero(a.SnapshotIDs, resolvedSnapshotIDs)
	default:
		committedSnapshotIDs = slices.Clone(a.SnapshotIDs)
	}

	return SessionLinkUpdatePlan{
		ResolvedSnapshotIDs:     resolvedSnapshotIDs,
		CommittedSnapshotIDs:    committedSnapshotIDs,
		RebuildSnapshotIDs:      rebuild,
		ClearOriginalSnapshotID: clearOriginal,
	}
}

func replaceSnapshotID(ids []string, oldID, newID string) []string {
	out := make([]string, 0, len(ids)+1)
	seenNew := false
	for _, id := range ids {
		if id == "" {
			continue
		}
		if id == oldID {
			if !seenNew && newID != "" {
				out = append(out, newID)
				seenNew = true
			}
			continue
		}
		if id == newID {
			if seenNew {
				continue
			}
			seenNew = true
		}
		out = append(out, id)
	}
	if !seenNew && newID != "" {
		out = append(out, newID)
	}
	return out
}
