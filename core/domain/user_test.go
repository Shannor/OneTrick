package domain

import (
	"oneTrick/set"
	"reflect"
	"testing"
)

func TestUserPrimaryMembership(t *testing.T) {
	t.Run("matches primary membership type", func(t *testing.T) {
		u := User{
			PrimaryMembershipID: "4611686018467484863",
			Memberships: []Membership{
				{ID: "111", Type: 1},
				{ID: "4611686018467484863", Type: 3},
			},
		}
		pmID, mType, err := u.PrimaryMembership()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pmID != 4611686018467484863 || mType != 3 {
			t.Fatalf("expected (4611686018467484863, 3), got (%d, %d)", pmID, mType)
		}
	})

	t.Run("falls back to first membership type when primary ID not in list", func(t *testing.T) {
		u := User{
			PrimaryMembershipID: "4611686018467484863",
			Memberships: []Membership{
				{ID: "111", Type: 2},
			},
		}
		pmID, mType, err := u.PrimaryMembership()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pmID != 4611686018467484863 || mType != 2 {
			t.Fatalf("expected (4611686018467484863, 2), got (%d, %d)", pmID, mType)
		}
	})

	t.Run("errors on empty or non-numeric primary membership ID or missing membership type", func(t *testing.T) {
		if _, _, err := (User{}).PrimaryMembership(); err == nil {
			t.Fatal("expected error for empty primary membership ID")
		}
		if _, _, err := (User{PrimaryMembershipID: "not-a-number", Memberships: []Membership{{ID: "not-a-number", Type: 3}}}).PrimaryMembership(); err == nil {
			t.Fatal("expected error for non-numeric primary membership ID")
		}
		if _, _, err := (User{PrimaryMembershipID: "4611686018467484863"}).PrimaryMembership(); err == nil {
			t.Fatal("expected error when memberships list is empty")
		}
		if _, _, err := (User{PrimaryMembershipID: "4611686018467484863", Memberships: []Membership{{ID: "4611686018467484863", Type: 0}}}).PrimaryMembership(); err == nil {
			t.Fatal("expected error when membership type is 0")
		}
	})
}

func TestUserMembershipTypeFor(t *testing.T) {
	u := User{
		Memberships: []Membership{
			{ID: "111", Type: 1},
			{ID: " 222 ", Type: 3},
			{ID: "333", Type: 0},
		},
	}

	if got, ok := u.MembershipTypeFor("222"); !ok || got != 3 {
		t.Fatalf("expected (3, true), got (%d, %v)", got, ok)
	}
	if _, ok := u.MembershipTypeFor("333"); ok {
		t.Fatal("expected false for zero membership type")
	}
	if _, ok := u.MembershipTypeFor("   "); ok {
		t.Fatal("expected false for blank membership ID")
	}
	if _, ok := u.MembershipTypeFor("999"); ok {
		t.Fatal("expected false for unknown membership ID")
	}
}

func TestUserOwnsCharacter(t *testing.T) {
	legacy := User{ID: "u-legacy"}
	if !legacy.OwnsCharacter("any-char") {
		t.Fatal("expected legacy user with no cached characters to allow lookup")
	}

	byIDs := User{ID: "u-1", CharacterIDs: []string{"char-1"}}
	if !byIDs.OwnsCharacter("char-1") || byIDs.OwnsCharacter("char-2") {
		t.Fatal("unexpected OwnsCharacter result for CharacterIDs")
	}

	byChars := User{ID: "u-2", Characters: []Character{{ID: "char-9"}}}
	if !byChars.OwnsCharacter("char-9") || byChars.OwnsCharacter("char-1") {
		t.Fatal("unexpected OwnsCharacter result for Characters")
	}
}

func TestUserMatchesAnyMembership(t *testing.T) {
	u := User{
		MemberID:            "bnet-1",
		PrimaryMembershipID: "pm-1",
		Memberships:         []Membership{{ID: "alt-1", Type: 2}},
	}

	if !u.MatchesAnyMembership(set.FromSlice([]string{"pm-1"})) {
		t.Fatal("expected match on PrimaryMembershipID")
	}
	if !u.MatchesAnyMembership(set.FromSlice([]string{"bnet-1"})) {
		t.Fatal("expected match on MemberID")
	}
	if !u.MatchesAnyMembership(set.FromSlice([]string{"alt-1"})) {
		t.Fatal("expected match on secondary Membership")
	}
	if u.MatchesAnyMembership(set.FromSlice([]string{"other"})) {
		t.Fatal("expected no match for unrelated IDs")
	}
	if u.MatchesAnyMembership(nil) {
		t.Fatal("expected false for nil set")
	}
}

func TestUserSearchFieldBackfillAndCharacterIDs(t *testing.T) {
	if !(User{DisplayName: "Weegee"}).NeedsSearchFieldBackfill() {
		t.Fatal("expected NeedsSearchFieldBackfill=true when DisplayNameLower missing")
	}
	if !(User{UniqueName: "Weegee#1234"}).NeedsSearchFieldBackfill() {
		t.Fatal("expected NeedsSearchFieldBackfill=true when UniqueNameLower missing")
	}
	if (User{DisplayName: "Weegee", DisplayNameLower: "weegee", UniqueName: "Weegee#1234", UniqueNameLower: "weegee#1234"}).NeedsSearchFieldBackfill() {
		t.Fatal("expected NeedsSearchFieldBackfill=false when both lower fields populated")
	}

	ids := CharacterIDsFrom([]Character{{ID: "c-1"}, {ID: "c-2"}})
	if !reflect.DeepEqual(ids, []string{"c-1", "c-2"}) {
		t.Fatalf("unexpected CharacterIDsFrom result: %v", ids)
	}
}
