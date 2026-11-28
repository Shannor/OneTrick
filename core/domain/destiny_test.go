package domain

import "testing"

func TestBungieAccountIsEmpty(t *testing.T) {
	if !(BungieAccount{}).IsEmpty() {
		t.Fatal("expected zero-value BungieAccount to be empty")
	}
	if (BungieAccount{DisplayName: "Guardian"}).IsEmpty() != true {
		t.Fatal("expected BungieAccount without BungieNet ID or Destiny memberships to be empty")
	}
	if (BungieAccount{BungieNetMembershipID: "bnet-1"}).IsEmpty() {
		t.Fatal("expected BungieAccount with BungieNetMembershipID not to be empty")
	}
	if (BungieAccount{DestinyMemberships: []Membership{{ID: "123", Type: 3}}}).IsEmpty() {
		t.Fatal("expected BungieAccount with DestinyMemberships not to be empty")
	}
}
