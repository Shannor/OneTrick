package main

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"strconv"
	"strings"
)

const bungieIcons = "https://www.bungie.net/common/destiny2_content/icons/"

type item struct {
	hash     int64
	name     string
	icon     string
	itemType string
	exotic   bool
}

// These hashes and icons come from the public Destiny 2 manifest.
var (
	hawkmoon = item{3856705927, "Hawkmoon", "cef1290d58a2d94d1437e1e569fa7996.jpg", "Hand Cannon", true}
	ace      = item{347366834, "Ace of Spades", "cdfbfd3f098329a367294f191070f8c4.jpg", "Hand Cannon", true}
	shotgun  = item{1402766122, "Retrofuturist", "dc195804e148ccdc8fce73754c80bacd.jpg", "Shotgun", false}
	launcher = item{2228325504, "Edge Transit", "643ca50ea333ddd7121380703292fa4a.jpg", "Grenade Launcher", false}

	hunterSubclass  = item{2453351420, "Nightstalker", "32b112a9460e6f0e2b9ee15dc53fe1c1.png", "Hunter Subclass", false}
	warlockSubclass = item{3941205951, "Dawnblade", "fedcb91b7ab0584c12f0e9fec730702b.png", "Warlock Subclass", false}
	titanSubclass   = item{2842471112, "Sentinel", "32b112a9460e6f0e2b9ee15dc53fe1c1.png", "Titan Subclass", false}

	hunterArmor = [5]item{
		{1000646860, "Illicit Sentry Mask", "f86f63ae8d0abbfa00dd6a9ac475f763.jpg", "Helmet", false},
		{100226755, "Moonfang-X7 Grips", "3258b928e78e43d56bc5fc119bac3eb9.jpg", "Gauntlets", false},
		{1017542806, "Thunderhead Vest", "cc0d1746ffdfcd7e67e49368cf573989.jpg", "Chest Armor", false},
		{100528251, "Collective Psyche Strides", "a9e018626027a983489784576d83090a.jpg", "Leg Armor", false},
		{1003997240, "Smoke Jumper Cloak", "4e700b992eb737d488fb0063aab4300e.jpg", "Hunter Cloak", false},
	}
	warlockArmor = [5]item{
		{1013137701, "Ancient Apocalypse Hood", "2246d3d654c9f57a7c79b1c49ccaddf1.jpg", "Helmet", false},
		{1001635962, "Per Audacia Gloves", "f0421f7291c786cdc829a85c003e039f.jpg", "Gauntlets", false},
		{1011882337, "Iron Companion Vestments", "4a015dc802a783961ecd80d36d393f18.jpg", "Chest Armor", false},
		{1009385327, "Iron Remembrance Legs", "f41d8bb64bfc152b7ad0d2e0d8f8cf85.jpg", "Leg Armor", false},
		{1002555530, "Sunlit Bond (Unkindled)", "1fba7543d636183f879a33de26a3dee1.jpg", "Warlock Bond", false},
	}
	titanArmor = [5]item{
		{1010733668, "Exodus Down Helm", "6f1821a5dd339a9aaf60ad523528980c.jpg", "Helmet", false},
		{1004271921, "Collective Psyche Gauntlets", "f5cdbdfb22f0f78b7acd318ddb2ad035.jpg", "Gauntlets", false},
		{1002301118, "BrayTech Iron-Heart Engine", "a5fe5638ededc05b94e4a4daf97c114d.jpg", "Chest Armor", false},
		{1006824129, "Terra Concord Greaves", "633ef697987f335d0cc73aabee677934.jpg", "Leg Armor", false},
		{1010196641, "Pathfinder's Mark", "5d45f3753c155ee218ae6c5ffd87532b.jpg", "Titan Mark", false},
	}
)

var armorBuckets = [5]int64{inventory.HelmetArmor, inventory.GauntletsArmor, inventory.ChestArmor, inventory.LegArmor, inventory.ClassArmor}

func (i item) snapshot(characterID string, bucket int64) domain.ItemSnapshot {
	instanceID := characterID + "-" + strconv.FormatInt(i.hash, 10)
	base := domain.BaseItemInfo{
		InstanceID: instanceID, ItemHash: i.hash, BucketHash: bucket,
		Name: i.name, Icon: bungieIcons + i.icon, ItemTypeDisplayName: i.itemType,
	}
	if i.exotic {
		base.TierType, base.TierTypeName = 6, "Exotic"
	} else if bucket != inventory.SubClass {
		base.TierType, base.TierTypeName = 5, "Legendary"
	}
	base.ItemTypeAndTierDisplayName = strings.TrimSpace(base.TierTypeName + " " + i.itemType)
	return domain.ItemSnapshot{
		InstanceID: instanceID, Name: i.name, ItemHash: i.hash, BucketHash: new(bucket),
		Details: gearDetails(characterID, base),
	}
}

func loadoutFor(character domain.Character, primary, subclass item, armor [5]item) domain.Loadout {
	characterID := character.ID
	loadout := domain.Loadout{
		inventory.KineticKey:  primary.snapshot(characterID, inventory.Kinetic),
		inventory.EnergyKey:   shotgun.snapshot(characterID, inventory.Energy),
		inventory.PowerKey:    launcher.snapshot(characterID, inventory.Power),
		inventory.SubClassKey: subclass.snapshot(characterID, inventory.SubClass),
	}
	for i, bucket := range armorBuckets {
		piece := armor[i].snapshot(characterID, bucket)
		piece.Details.Stats = armorStats(character.Stats, i)
		loadout[inventory.BucketKey(bucket)] = piece
	}
	return loadout
}

// Each class uses a distinct icon and banner from public Destiny artwork.
var emblems = map[string]struct{ icon, background string }{
	"Hunter":  {"7c931d6e23ec89ef8579d83df85e752b.jpg", "24dc9c0554fbf82515ea988c80fe2656.jpg"},
	"Warlock": {"116dd3b4c893a104c7b1b56a3453ee35.jpg", "a5513eb805d16725121d0ac19e05e070.jpg"},
	"Titan":   {"03c9e0e4e0d22a60e2409b882c44eb18.jpg", "0493664089f4e55fedc8b6d08812121f.jpg"},
}
