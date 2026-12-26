package main

import (
	"slices"
	"testing"
)

func gunTestSlot(name string, required bool, ids ...string) armSlot {
	s := armSlot{ID: name + "-slot", NameID: name, Required: required}
	s.Filters.AllowedItems = ids
	return s
}

// A factory gas tube takes one handguard. Its replacement needs a separate
// lower rail and grip. Several tempting options are impossible to install.
func gunTestMarket() *armMarket {
	const id = "57dc2fa62459775949412633"
	m := &armMarket{Filter: armFilter{Level: 4, Budget: 1}, Items: map[string]*armItem{}, Prices: map[string]armQuote{}}
	add := func(id string, unit int, props armProps) *armItem {
		it := &armItem{ID: id, Slug: id, Name: id, Short: id, Properties: props}
		m.Items[id] = it
		m.List = append(m.List, it)
		m.Prices[id] = armQuote{Unit: unit, Level: 1}
		return it
	}
	add(id, 17054, armProps{DefaultPreset: "factory", Caliber: "Caliber545x39", RecoilVertical: 100, RecoilHorizontal: 250, Ergonomics: 44,
		AllowedAmmo: []string{"round"}, Slots: []armSlot{
			gunTestSlot("mod_gas_block", true, "tube"), gunTestSlot("mod_magazine", false, "mag"), gunTestSlot("mod_scope", false, "dot", "glass"),
		}})
	m.Items[id].Categories = []string{"5447b5f14bdc2d61278b4567"}
	preset := add("factory", 30756, armProps{Default: true, BaseItem: id})
	preset.ContainsItems = []struct {
		Item  string
		Count int
	}{{"wood", 1}, {id, 1}, {"tube", 1}, {"mag", 1}}
	add("tube", 2502, armProps{Slots: []armSlot{gunTestSlot("mod_handguard", true, "wood", "railguard")}})
	add("wood", 950, armProps{Ergonomics: 10, RecoilModifier: -0.02})
	add("mag", 2763, armProps{PropertiesType: "ItemPropertiesMagazine", Ergonomics: -1.5, Capacity: 30, AllowedAmmo: []string{"round"}})
	add("round", 100, armProps{})
	add("dot", 9000, armProps{PropertiesType: "ItemPropertiesScope", Ergonomics: -2}).Categories = []string{"55818ad54bdc2ddc698b4569"}
	add("glass", 22000, armProps{PropertiesType: "ItemPropertiesScope", Ergonomics: -3}).Categories = []string{"55818add4bdc2d5b648b456f"}
	add("railguard", 6000, armProps{Ergonomics: 14, Slots: []armSlot{gunTestSlot("mod_mount", false, "rail")}})
	add("rail", 2500, armProps{Slots: []armSlot{gunTestSlot("mod_foregrip", false, "cheap", "pro", "blocked", "unfinished", "slot-conflict")}})
	for _, grip := range []*armItem{
		add("cheap", 8000, armProps{RecoilModifier: -0.02, Ergonomics: 6}),
		add("pro", 35000, armProps{RecoilModifier: -0.05, Ergonomics: 1}),
		add("blocked", 1, armProps{RecoilModifier: -0.2}),
		add("unfinished", 2, armProps{RecoilModifier: -0.2, Slots: []armSlot{gunTestSlot("mod_stock", true, "missing")}}),
		add("slot-conflict", 3, armProps{RecoilModifier: -0.2}),
	} {
		grip.Categories = []string{"grip"}
	}
	m.Items["mag"].ConflictingItems = []string{"blocked"}
	m.Items["slot-conflict"].ConflictingSlotIDs = []string{"mod_gas_block-slot"}
	m.Prices["pro"] = armQuote{Unit: 35000, Level: 4}
	return m
}

func TestArmGunsCountsOnlyPurchasedParts(t *testing.T) {
	m := gunTestMarket()
	guns := armGuns(m)
	if len(guns) != 3 {
		t.Fatalf("expected three distinct tradeoffs, got %+v", guns)
	}
	stock, value, meta := guns[0], guns[1], guns[2]
	if stock.Tier != "budget" || stock.Total != 30756 || len(stock.Lines) != 1 || stock.Vertical != 98 || stock.Ergo != 52.5 || stock.MagazineID != "mag" {
		t.Fatalf("factory package incorrectly priced or assembled: %+v", stock)
	}
	if value.Tier != "balanced" || value.Total != 30756+9000+6000+2500+8000 || value.Vertical != 98 || value.Horizontal != 245 || value.Ergo != 60.5 {
		t.Fatalf("removed part still charged or contributing stats: %+v", value)
	}
	if !slices.Equal(value.Remove, []string{"wood"}) || !slices.Contains(value.Included, "tube") || !slices.Contains(value.Included, "mag") {
		t.Fatalf("unclear replacement: remove %v, keep %v", value.Remove, value.Included)
	}
	if meta.Tier != "meta" || meta.Vertical != 95 || meta.Horizontal != 238 || meta.Ergo != 55.5 || meta.Level != 4 || meta.Total != value.Total-8000+35000 {
		t.Fatalf("recoil variant not using the distinct LL4 grip: %+v", meta)
	}
	grip := meta.Lines[len(meta.Lines)-1]
	if grip.ID != "pro" || len(grip.Alternatives) != 1 || grip.Alternatives[0].ID != "cheap" {
		t.Fatalf("expected a fully compatible drop-in option, got %+v", grip)
	}
	delete(m.Prices, "pro")
	m.Filter.Style = "range"
	guns = armGuns(m)
	if len(guns) != 2 || guns[1].Style != "range" || guns[1].Lines[1].ID != "glass" {
		t.Fatalf("duplicate tier or incorrect optic selection: %+v", guns)
	}
}

func TestArmGunsRejectsUnusablePresets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		breakFit func(*armMarket)
	}{
		{"non-default", func(m *armMarket) { m.Items["factory"].Properties.Default = false }},
		{"missing required part", func(m *armMarket) { m.Items["factory"].ContainsItems = m.Items["factory"].ContainsItems[1:] }},
		{"duplicate in one slot", func(m *armMarket) { m.Items["factory"].ContainsItems[0].Count = 2 }},
		{"conflicting category", func(m *armMarket) {
			m.Items["mag"].ConflictingCategories = []string{"timber"}
			m.Items["wood"].Categories = []string{"timber"}
		}},
		{"wrong magazine caliber", func(m *armMarket) { m.Items["mag"].Properties.AllowedAmmo = []string{"other"} }},
		{"no purchasable ammo", func(m *armMarket) { delete(m.Prices, "round") }},
		{"receiver offer only", func(m *armMarket) { delete(m.Prices, "factory") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := gunTestMarket()
			tc.breakFit(m)
			if got := armGuns(m); len(got) != 0 {
				t.Fatalf("offered an unusable gun: %+v", got[0])
			}
		})
	}
}

func TestGunFactoryRecoilRounding(t *testing.T) {
	// HK 416A5's unrounded vertical recoil is exactly 79.5. Summing the
	// individual fractions in binary can otherwise round it down to 79.
	tree := gunTree{{part: &armItem{Properties: armProps{RecoilVertical: 125, RecoilHorizontal: 359}}}}
	for _, r := range []float64{-0.01, -0.01, -0.074, -0.05, -0.005, -0.215} {
		tree = append(tree, gunNode{part: &armItem{Properties: armProps{RecoilModifier: r}}})
	}
	if v, h, _ := tree.stats(); v != 80 || h != 228 {
		t.Fatalf("HK 416A5 factory recoil = %d / %d", v, h)
	}
}
