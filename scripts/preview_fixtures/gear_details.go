package main

import (
	"oneTrick/core/domain"
	"oneTrick/core/inventory"
	"strconv"
)

type plug struct {
	hash     int
	name     string
	icon     string
	itemType string
}

// Plug identities and icons come from the public Destiny 2 manifest.
var itemPlugs = map[int64][]plug{
	hunterSubclass.hash: {
		{2370269389, "Shadowshot: Deadfall", "61feac4f1271ba6cecc29cc50e20ab5a.png", "Void Super | Light Ability"},
		{1282157890, "Gambler's Dodge", "5bb832a0d1719210c76442528d9ca1ac.png", "Class Ability"},
		{1128768652, "Triple Jump", "e919562f619672aae70ede8fc29e9bad.jpg", "Movement Ability"},
		{1139822081, "Snare Bomb", "df5d0a9f49f37de0cb781b8d2fd70516.jpg", "Void Melee"},
		{1016030582, "Vortex Grenade", "12997544665705bbbd94742268ce7091.jpg", "Void Grenade"},
		{187655373, "Vanishing Step", "f23323d11f0ad79781f91c70f4c644ac.jpg", "Void Aspect"},
		{187655374, "Stylish Executioner", "ed7f8c49b77fa46f4eec87a3c167c4b1.jpg", "Void Aspect"},
		{2272984671, "Echo of Persistence", "914309029085289921f77d8207765150.jpg", "Void Fragment"},
		{2661180603, "Echo of Starvation", "19219ecd56fef82e9ead65aed8fea63a.jpg", "Void Fragment"},
	},
	warlockSubclass.hash: {
		{2274196886, "Daybreak", "89b89220e92c5b363d3e105c25a21640.png", "Super Ability"},
		{1444664836, "Phoenix Dive", "344563b4a5bee94734c4499ef83a6ac2.jpg", "Class Ability"},
		{1237488986, "Burst Glide", "88d1827b19c92ccc9c6aea0e62369f24.jpg", "Movement Ability"},
		{1470370539, "Celestial Fire", "fb42651d89b71d2ca952f593c09b1448.jpg", "Solar Melee"},
		{1841016428, "Healing Grenade", "d7fa54aea967c101aeafcbc1163508d6.jpg", "Solar Grenade"},
		{83039194, "Heat Rises", "d647fd2019707f044ce97b52f802e465.jpg", "Solar Aspect"},
		{83039195, "Icarus Dash", "55a690bbd9cd53777df674a279422865.jpg", "Solar Aspect"},
		{362132288, "Ember of Torches", "1ef2e34dad0d52c762ed96e8c932dc38.jpg", "Solar Fragment"},
		{362132300, "Ember of Solace", "fb46711e0dff2bc2f55c21271e838fe2.jpg", "Solar Fragment"},
	},
	titanSubclass.hash: {
		{4260353952, "Sentinel Shield", "a929ea604d638e5e99125e48f76989e2.png", "Super Ability"},
		{2087010645, "Towering Barricade", "04e9c35e9f14147ce3898cea505dc7cf.png", "Class Ability"},
		{1380268164, "Catapult Lift", "b00e7edf76ae296eee2cca55c3a57fa6.jpg", "Movement Ability"},
		{1980796560, "Shield Throw", "18ba97e43f603ca3cbc1507255992d39.jpg", "Void Melee | Light Ability"},
		{1016030582, "Vortex Grenade", "12997544665705bbbd94742268ce7091.jpg", "Void Grenade"},
		{1602994569, "Bastion", "5428b311ff07d2bacb073e551ed2bea1.jpg", "Void Aspect"},
		{1602994568, "Controlled Demolition", "ab2545998f350de7b29549d2b19996e2.jpg", "Void Aspect"},
		{2272984656, "Echo of Dilation", "029faa3dc0d82eefef581dec7820d643.jpg", "Void Fragment"},
		{2272984671, "Echo of Persistence", "914309029085289921f77d8207765150.jpg", "Void Fragment"},
	},
	hawkmoon.hash: {
		{213689231, "Paracausal Shot", "243f5529bbd845871803181958599473.png", "Intrinsic"},
	},
	ace.hash: {
		{647617635, "Memento Mori", "e52c148b184269c02a7c67cace4284ff.png", "Intrinsic"},
	},
	shotgun.hash: {
		{1047830412, "Full Choke", "629246e67fc8690d56b5478b0262131a.png", "Barrel"},
		{706527188, "Quickdraw", "6893bb2c7ec7d13cb0d91ec9dd8b6500.png", "Trait"},
		{957782887, "Snapshot Sights", "ce16c9e2cbd73bb548af3e15bdfc7177.png", "Trait"},
	},
	launcher.hash: {
		{981914802, "Hard Launch", "8bedf618841b334417b8f95c2aa35d57.png", "Launcher Barrel"},
		{3301904089, "Spike Grenades", "05302d5b12e5f68541622766f18d3797.png", "Magazine"},
		{968510818, "Envious Assassin", "bf7fccf6de8ee6d2e9e6285c004a4758.png", "Trait"},
		{3078487919, "Bait and Switch", "bc91e95edfbc9163dd88339a93b66913.png", "Trait"},
	},
}

var armorPlugs = map[int64][]plug{
	inventory.HelmetArmor:    {{1388734897, "Kinetic Siphon", "03f0ec4cf0a678b451ebd55c2a005d06.png", "Helmet Armor Mod"}},
	inventory.GauntletsArmor: {{2649291407, "Fastball", "9f06fa14aa6b9558b5dd58a7c980a65e.png", "Arms Armor Mod"}},
	inventory.ChestArmor:     {{3719981603, "Concussive Dampener", "6df50890b5e91f346630ab461cd78388.png", "Chest Armor Mod"}},
	inventory.LegArmor:       {{4087056174, "Recuperation", "db7f4f4f8c9ec48b5303cf5a2f8dc662.png", "Leg Armor Mod"}},
	inventory.ClassArmor:     {{40751621, "Reaper", "f1fba3ecacb97239cb2f8422dd8c7a03.png", "Class Item Armor Mod"}},
}

// Weapon stat values describe the synthetic rolls used in these loadouts.
var weaponStatValues = map[int64][]domain.GunStat{
	hawkmoon.hash: {
		{Hash: 4043523819, Name: "Impact", Value: 84},
		{Hash: 1240592695, Name: "Range", Value: 52},
		{Hash: 155624089, Name: "Stability", Value: 68},
		{Hash: 943549884, Name: "Handling", Value: 63},
		{Hash: 4188031367, Name: "Reload Speed", Value: 59},
	},
	ace.hash: {
		{Hash: 4043523819, Name: "Impact", Value: 84},
		{Hash: 1240592695, Name: "Range", Value: 75},
		{Hash: 155624089, Name: "Stability", Value: 45},
		{Hash: 943549884, Name: "Handling", Value: 50},
		{Hash: 4188031367, Name: "Reload Speed", Value: 46},
	},
	shotgun.hash: {
		{Hash: 4043523819, Name: "Impact", Value: 65},
		{Hash: 1240592695, Name: "Range", Value: 48},
		{Hash: 155624089, Name: "Stability", Value: 44},
		{Hash: 943549884, Name: "Handling", Value: 73},
		{Hash: 4188031367, Name: "Reload Speed", Value: 52},
	},
	launcher.hash: {
		{Hash: 3614673599, Name: "Blast Radius", Value: 50},
		{Hash: 2523465841, Name: "Velocity", Value: 64},
		{Hash: 155624089, Name: "Stability", Value: 31},
		{Hash: 943549884, Name: "Handling", Value: 43},
		{Hash: 4188031367, Name: "Reload Speed", Value: 37},
	},
}

func gearDetails(characterID string, base domain.BaseItemInfo) domain.ItemProperties {
	plugs := itemPlugs[base.ItemHash]
	if inventory.IsArmorBucket(base.BucketHash) {
		plugs = armorPlugs[base.BucketHash]
	}
	sockets := make([]domain.Socket, 0, len(plugs))
	perks := make([]domain.Perk, 0, len(plugs))
	for _, p := range plugs {
		icon := bungieIcons + p.icon
		sockets = append(sockets, domain.Socket{
			PlugHash: p.hash, Name: p.name, Icon: icon,
			IsEnabled: new(true), IsVisible: new(true), ItemTypeDisplayName: p.itemType,
		})
		perks = append(perks, domain.Perk{Hash: int64(p.hash), Name: p.name, IconPath: icon})
	}
	statValues := weaponStatValues[base.ItemHash]
	weaponStats := make(map[string]domain.GunStat, len(statValues))
	for _, stat := range statValues {
		weaponStats[strconv.FormatInt(stat.Hash, 10)] = stat
	}
	return domain.ItemProperties{
		CharacterID: characterID, BaseInfo: base, Sockets: sockets, HasSockets: len(sockets) > 0,
		Perks: perks, Stats: weaponStats,
	}
}

var armorStatHashes = map[string]int64{
	"Weapons": 2996146975,
	"Health":  392767087,
	"Class":   1943323491,
	"Grenade": 1735777505,
	"Super":   144602215,
	"Melee":   4244567218,
}

func armorStats(totals map[string]domain.ClassStat, slot int) map[string]domain.GunStat {
	stats := make(map[string]domain.GunStat, len(armorStatHashes))
	pieceCount := int64(len(armorBuckets))
	for name, hash := range armorStatHashes {
		total := int64(totals[name].Value)
		value := total / pieceCount
		if int64(slot) < total%pieceCount {
			value++
		}
		stats[strconv.FormatInt(hash, 10)] = domain.GunStat{Hash: hash, Name: name, Value: value}
	}
	return stats
}
