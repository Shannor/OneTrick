package domain

import (
	"errors"
	"fmt"
	"oneTrick/set"
	"slices"
	"strconv"
	"strings"
	"time"
)

type User struct {
	ID                    string
	MemberID              string
	PrimaryMembershipID   string
	UniqueName            string
	DisplayName           string
	DisplayNameLower      string
	UniqueNameLower       string
	Memberships           []Membership
	CreatedAt             time.Time
	CharacterIDs          []string
	Characters            []Character
	LastUpdatedCharacters time.Time
}

func (u User) PrimaryMembership() (int64, int64, error) {
	if u.PrimaryMembershipID == "" {
		return 0, 0, errors.New("user missing primary membership id")
	}
	membershipType := u.PrimaryMembershipType()
	if membershipType == 0 {
		return 0, 0, errors.New("user missing valid membership type")
	}
	pmID, err := strconv.ParseInt(u.PrimaryMembershipID, 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to parse primary membership id: %w", err)
	}
	return pmID, membershipType, nil
}

func (u User) PrimaryMembershipType() int64 {
	for _, membership := range u.Memberships {
		if membership.ID == u.PrimaryMembershipID && membership.Type > 0 {
			return membership.Type
		}
	}
	if len(u.Memberships) > 0 && u.Memberships[0].Type > 0 {
		return u.Memberships[0].Type
	}
	return 0
}

func (u User) MembershipTypeFor(membershipID string) (int64, bool) {
	target := strings.TrimSpace(membershipID)
	if target == "" {
		return 0, false
	}
	for _, m := range u.Memberships {
		if strings.TrimSpace(m.ID) == target && m.Type > 0 {
			return m.Type, true
		}
	}
	return 0, false
}

// OwnsCharacter reports whether characterID belongs to the user.
// Legacy user docs without cached character IDs allow lookups rather than returning a false 404.
func (u User) OwnsCharacter(characterID string) bool {
	hasAny := false
	for _, id := range u.CharacterIDs {
		if id == "" {
			continue
		}
		hasAny = true
		if id == characterID {
			return true
		}
	}
	for _, c := range u.Characters {
		if c.ID == "" {
			continue
		}
		hasAny = true
		if c.ID == characterID {
			return true
		}
	}
	return !hasAny
}

func (u User) MatchesAnyMembership(ids *set.Set[string]) bool {
	if ids == nil || ids.Size() == 0 {
		return false
	}
	if id := strings.TrimSpace(u.PrimaryMembershipID); id != "" && ids.Contains(id) {
		return true
	}
	if id := strings.TrimSpace(u.MemberID); id != "" && ids.Contains(id) {
		return true
	}
	for _, m := range u.Memberships {
		if id := strings.TrimSpace(m.ID); id != "" && ids.Contains(id) {
			return true
		}
	}
	return false
}

func (u User) NeedsSearchFieldBackfill() bool {
	return (u.DisplayName != "" && u.DisplayNameLower == "") ||
		(u.UniqueName != "" && u.UniqueNameLower == "")
}

func CharacterIDsFrom(characters []Character) []string {
	ids := make([]string, 0, len(characters))
	for _, c := range characters {
		ids = append(ids, c.ID)
	}
	return ids
}

// CharacterRosterDiffers reports whether liveCharacters contains a different set of
// character IDs than the user's cached CharacterIDs. An empty live roster never
// reports a difference so partial or failed lookups cannot wipe cached metadata.
func (u User) CharacterRosterDiffers(liveCharacters []Character) bool {
	liveIDs := set.New[string]()
	for _, c := range liveCharacters {
		if id := strings.TrimSpace(c.ID); id != "" {
			liveIDs.Add(id)
		}
	}
	if liveIDs.Size() == 0 {
		return false
	}
	cachedIDs := set.New[string]()
	for _, id := range u.CharacterIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			cachedIDs.Add(trimmed)
		}
	}
	if cachedIDs.Size() != liveIDs.Size() {
		return true
	}
	for id := range liveIDs.All() {
		if !cachedIDs.Contains(id) {
			return true
		}
	}
	return false
}

func (u User) WithCharacters(characters []Character, updatedAt time.Time) User {
	cloned := slices.Clone(characters)
	u.Characters = cloned
	u.CharacterIDs = CharacterIDsFrom(cloned)
	u.LastUpdatedCharacters = updatedAt
	return u
}
