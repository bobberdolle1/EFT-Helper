package main

import (
	"encoding/json"
	"testing"
)

func kitTestMarket() (*armMarket, armGun) {
	m := &armMarket{Items: map[string]*armItem{}, Prices: map[string]armQuote{}, backup: map[string][]armQuote{}}
	add := func(id, kind string) *armItem {
		x := &armItem{ID: id, Properties: armProps{PropertiesType: "ItemProperties" + kind}}
		m.Items[id] = x
		m.List = append(m.List, x)
		m.Prices[id] = armQuote{Unit: 1}
		return x
	}
	add("armor", "Armor").Properties.Class = 2
	rig := add("rig", "ChestRig")
	rig.Properties.Capacity = 6
	rig.Properties.Grids = []struct{ Width, Height int }{{1, 2}, {1, 2}, {1, 2}}
	for _, id := range []string{"helmet", "blocked", "other"} {
		h := add(id, "Helmet")
		h.Types = []string{"helmet"}
		h.Properties.Class = 3
	}
	add("ears", "Headphone").ConflictingItems = []string{"blocked"}
	add("bag", "Backpack").Properties.Capacity = 6
	add("heal", "MedKit").Properties.Hitpoints = 100
	add("bandage", "MedicalItem").Properties.Cures = []string{"LightBleeding"}
	add("tourniquet", "MedicalItem").Properties.Cures = []string{"HeavyBleeding"}
	add("pain", "Painkiller")
	add("base", "Weapon").Properties.AllowedAmmo = []string{"wrong", "round"}
	mag := add("mag", "Magazine")
	mag.Properties.AllowedAmmo = []string{"round"}
	mag.Properties.Capacity, mag.Width, mag.Height = 30, 1, 2
	add("wrong", "Ammo")
	add("round", "Ammo").Properties.Damage = 45
	return m, armGun{ID: "build", BaseID: "base", MagazineID: "mag", Total: 100}
}

func TestArmKitFullPriceAndStockLimit(t *testing.T) {
	m, g := kitTestMarket()
	m.Prices["round"] = armQuote{Unit: 1, Limit: 59}
	if got, _ := armKits(m, []armGun{g}); len(got) != 0 {
		t.Fatal("short trader stock or incompatible round cannot fill two magazines")
	}
	m.backup["round"] = []armQuote{{Unit: 2, Limit: 60, Vendor: "second"}}
	// Gun + nine essentials + a spare + sixty rounds from the eligible seller.
	const cost = 100 + 9 + 1 + 60*2
	m.Filter.Budget = cost - 1
	if got, _ := armKits(m, []armGun{g}); len(got) != 0 {
		t.Fatal("exceeded cap")
	}
	m.Filter.Budget = cost
	got, _ := armKits(m, []armGun{g})
	if len(got) != 1 || got[0].Total != cost {
		t.Fatalf("expected one complete kit costing %d, got %+v", cost, got)
	}
	for _, l := range got[0].Gear {
		switch l.ID {
		case "round":
			if l.Vendor != "second" || l.Count != 60 || len(l.Alternatives) != 0 {
				t.Fatalf("wrong ammo purchase: %+v", l)
			}
		case "helmet", "other":
			if len(l.Alternatives) != 1 || l.Alternatives[0].ID == "blocked" {
				t.Fatalf("unsafe helmet swap: %+v", l)
			}
		case "wrong", "blocked":
			t.Fatalf("incompatible item %q", l.ID)
		}
	}
}

func TestArmKitMagazineSpaceAndFixedFeed(t *testing.T) {
	m, g := kitTestMarket()
	m.Items["mag"].Height = 3
	if got, _ := armKits(m, []armGun{g}); len(got) != 0 {
		t.Fatal("a 1x3 magazine does not fit three 1x2 pouches")
	}
	delete(m.Prices, "mag")
	m.Items["mag"].Properties.Capacity = 6
	m.Filter.Budget = 100 + 9 + 20
	g.BaseID = "54491c4f4bdc2db1078b4568" // MP-133 with its factory tube
	m.Items[g.BaseID] = &armItem{ID: g.BaseID, Properties: armProps{Caliber: "Caliber12g", AllowedAmmo: []string{"round"}}}
	got, _ := armKits(m, []armGun{g})
	if len(got) != 1 || got[0].Total != 100+9+20 {
		t.Fatalf("expected loose shells without spare tubes, got %+v", got)
	}
}

func TestEconomyKitDoesNotForceWeakestAmmo(t *testing.T) {
	m, g := kitTestMarket()
	m.Filter.Task = "pvp"
	m.Items["round"].Properties.PenetrationPower = 32
	m.Items["wrong"].Properties.Damage = 40
	m.Items["mag"].Properties.AllowedAmmo = []string{"round", "wrong"}
	m.Prices["round"] = armQuote{Unit: 2}
	guns := []armGun{g, g, g}
	for i, id := range []string{"one", "two", "three"} {
		guns[i].ID = id
		guns[i].Total = 100 + i
	}
	kits, floor := armKits(m, guns)
	if floor != 170 || len(kits) != 3 || kits[2].Gear[0].ID != "round" || kits[2].Total >= kits[0].Total {
		t.Fatalf("economic option should save on spares rather than penetration: floor=%d kits=%+v", floor, kits)
	}
	m.Filter.Budget = floor - 1
	if got, minimum := armKits(m, guns); len(got) != 0 || minimum != floor {
		t.Fatal("minimum cost hint lost under a tight cap")
	}
}

func TestArmKitPlatePair(t *testing.T) {
	m, g := kitTestMarket()
	err := json.Unmarshal([]byte(`{"properties":{"armorSlots":[
		{"nameId":"Front_plate","allowedPlates":["plate"]},
		{"nameId":"back_plate","allowedPlates":["plate"]}]}}`), m.Items["armor"])
	if err != nil {
		t.Fatal(err)
	}
	m.Items["plate"] = &armItem{ID: "plate", Properties: armProps{Class: 4}}
	m.Prices["plate"] = armQuote{Unit: 50, Limit: 1}
	if got, _ := armKits(m, []armGun{g}); len(got) != 0 {
		t.Fatal("one plate cannot cover both positions")
	}
	m.Prices["plate"] = armQuote{Unit: 50, Limit: 2}
	m.Filter.Budget = 100 + 9 + 1 + 60 + 2*50
	if got, _ := armKits(m, []armGun{g}); len(got) != 1 || got[0].Total != 100+9+1+60+2*50 {
		t.Fatalf("expected two paid plates, got %+v", got)
	}
	delete(m.Prices, "plate")
	delete(m.Prices, "armor")
	var preset armItem
	err = json.Unmarshal([]byte(`{"id":"bundle","properties":{"propertiesType":"ItemPropertiesPreset","baseItem":"armor"},"containsItems":[{"item":"plate","count":2}]}`), &preset)
	if err != nil {
		t.Fatal(err)
	}
	m.List = append(m.List, &preset)
	m.Items[preset.ID] = &preset
	m.Prices[preset.ID] = armQuote{Unit: 80}
	m.Filter.Budget = 100 + 8 + 1 + 60 + 80
	if got, _ := armKits(m, []armGun{g}); len(got) != 1 || got[0].Total != 100+8+1+60+80 {
		t.Fatalf("preset plates must not be purchased again, got %+v", got)
	}
}
