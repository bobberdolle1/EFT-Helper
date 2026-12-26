package main

import "slices"

// Search one functional group at a time. Paths are deliberately short, e.g.
// gas tube -> handguard -> rail -> grip or receiver -> rings -> optic.
// Cache legal candidates by the actual slot (not just its generic name).
type gunBench struct {
	m       *armMarket
	options map[*armSlot][]*armItem
	trial   gunTree
	best    gunTree
}

func (b *gunBench) choices(slot *armSlot) []*armItem {
	if items, ok := b.options[slot]; ok {
		return items
	}
	var items []*armItem
	consider := func(part *armItem) {
		if part != nil && b.m.Prices[part.ID].Unit > 0 && b.m.fits(*slot, part) {
			items = append(items, part)
		}
	}
	if len(slot.Filters.AllowedCategories) != 0 {
		for _, part := range b.m.List {
			consider(part)
		}
	} else {
		for _, id := range slot.Filters.AllowedItems {
			consider(b.m.Items[id])
		}
	}
	b.options[slot] = items
	return items
}

func gunOptic(part *armItem) string {
	if part == nil || part.Properties.PropertiesType != "ItemPropertiesScope" {
		return ""
	}
	for _, id := range part.Categories {
		switch id {
		case "55818add4bdc2d5b648b456f", "55818ae44bdc2dde698b456c": // assault and telescopic scopes
			return "range"
		case "55818ad54bdc2ddc698b4569", "55818acf4bdc2dde698b456b": // reflex and compact reflex sights
			return "push"
		}
	}
	return ""
}

// Preference within a purpose, never a compatibility rule. Prefer a variable
// optic for long lanes, or an unobstructed 1x for close engagements.
func gunSightRank(part *armItem, tier string) int {
	if tier == "meta" {
		switch part.ID {
		case "5b3b99475acfc432ff4dcbee", "618ba27d9008e4636a67f61d", "5c0517910db83400232ffee5", // Vudu, Razor, Valday
			"57ac965c24597706be5f975c", "57aca93d2459771f2c7e26db", "6a3ceaff7047a606b90f5321", // ELCAN, March
			"558022b54bdc2dac148b458d", "58491f3324597764bc48fa02", "59f9d81586f7744c7506ee62", "5d2da1e948f035477b1ce2ba": // EXPS, XPS, UH-1, SRS
			return 2
		}
	}
	if tier != "budget" {
		switch part.ID {
		case "591c4efa86f7741030027726", "5947db3f86f77447880cf76f", "570fd721d2720bc5458b4596", // Kobra, MRS
			"584984812459776a704a82a6", "60a23797a37c940de7062d02": // P1x42, ROMEO8T
			return 1
		}
	}
	return 0
}

// One-for-one substitutes only. A cheap alternative to a rail, stock tube or
// brake isn't useful if its children must be re-mounted or purchased again.
func (b *gunBench) alternative(factory, t gunTree, index int, label string) (armLine, bool) {
	n := t[index]
	if !t.leaf(index) || len(n.part.Categories) == 0 {
		return armLine{}, false
	}
	var best *armItem
	for _, part := range b.choices(n.slot) {
		if part == n.part || !slices.Contains(part.Categories, n.part.Categories[0]) || gunOptic(part) != gunOptic(n.part) {
			continue
		}
		if best != nil && b.m.Prices[part.ID].Unit >= b.m.Prices[best.ID].Unit {
			continue
		}
		if slices.ContainsFunc(factory, func(n gunNode) bool { return n.part == part }) ||
			slices.ContainsFunc(part.Properties.Slots, func(s armSlot) bool { return s.Required }) {
			continue
		}
		// Don't suggest replacing a complete stock with just an adapter,
		// or switching a low-profile gas block back to a fixed front post.
		if n.part.Properties.RecoilModifier < -0.15 && part.Properties.RecoilModifier > -0.15 || part.ID == gunFrontPost {
			continue
		}
		ok := true
		for i, other := range t {
			if i != index && other.part != nil && (part == other.part || gunClash(other, part, n.slot)) {
				ok = false
				break
			}
		}
		if ok {
			best = part
		}
	}
	if best == nil {
		return armLine{}, false
	}
	return b.m.line(best.ID, label, 1)
}

const gunFrontPost = "5ae30e795acfc408fb139a0b" // M4A1 gas block with fixed front sight

type gunSearch struct {
	*gunBench
	factory          gunTree
	tier, group      string
	allowance, spend int
	bestScore        float64
}

func (s *gunSearch) sight() bool { return s.group == "range" || s.group == "push" }

func (s *gunSearch) path(slot *armSlot, depth int) bool {
	kind := gunSlot(slot)
	switch s.group {
	case "range", "push":
		return kind == "mod_scope" || kind == "mod_mount" || depth == 0 && (kind == "mod_reciever" || kind == "mod_sight_rear")
	case "mod_foregrip":
		return kind == "mod_foregrip" || kind == "mod_handguard" || kind == "mod_mount"
	default:
		return kind == s.group
	}
}

// A point of recoil reduction is worth more on the recoil-focused tier;
// balanced builds trade some of it for handling and lower rouble cost.
func (s *gunSearch) value(part *armItem) float64 {
	if s.tier == "meta" {
		return part.Properties.Ergonomics - 480*part.Properties.RecoilModifier
	}
	return part.Properties.Ergonomics - 225*part.Properties.RecoilModifier
}

func (s *gunSearch) consider(t gunTree, gain float64, spend int) {
	score := gain - float64(spend)/4000
	if s.sight() {
		// Always finish the chain with a usable optic, not an empty adapter.
		score = 1e6*float64(1+gunSightRank(t[len(t)-1].part, s.tier)) - float64(spend)
	} else if s.tier == "meta" {
		score = gain - float64(spend)/25000
	}
	if score > s.bestScore || score == s.bestScore && spend < s.spend {
		s.bestScore, s.spend = score, spend
		s.best = append(s.best[:0], t...)
	}
}

func (s *gunSearch) walk(t gunTree, parent int, slot *armSlot, depth, cost int, gain float64) {
	for _, part := range s.choices(slot) {
		spend := cost + s.m.Prices[part.ID].Unit
		if spend > s.allowance || part.ID == "5649a2464bdc2d91118b45a8" { // canted MPR45 isn't a primary sight
			continue
		}
		optic := gunOptic(part)
		if optic != "" && optic != s.group || optic == "" && s.sight() && len(part.Properties.Slots) == 0 {
			continue
		}
		// A factory part already paid for must not reappear as a purchase.
		if slices.ContainsFunc(s.factory, func(n gunNode) bool { return n.part == part }) {
			continue
		}
		blocked, rear := false, -1
		for i, n := range t {
			if n.part == nil {
				continue
			}
			if n.part == part {
				blocked = true
				break
			}
			if gunClash(n, part, slot) {
				if s.sight() && i > 0 && i < len(s.factory) && i != parent && rear < 0 && !n.slot.Required && gunSlot(n.slot) == "mod_sight_rear" && t.leaf(i) {
					rear = i
					continue
				}
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		if rear >= 0 {
			t[rear].part = nil
		}
		branch := append(t, gunNode{part, slot, parent})
		value := gain + s.value(part)
		slots := part.Properties.Slots
		required := -1
		for j := range slots {
			if slots[j].Required {
				if required != -1 {
					required = -2 // two mandatory branches: not a drop-in path
					break
				}
				required = j
			}
		}
		if required == -1 && (optic == s.group || !s.sight() && gunSlot(slot) == s.group) {
			s.consider(branch, value, spend)
		}
		if depth < 2 && optic == "" {
			for j := range slots {
				if (required == -1 || required == j) && s.path(&slots[j], depth+1) {
					s.walk(branch, len(t), &slots[j], depth+1, spend, value)
				}
			}
		}
		if rear >= 0 {
			t[rear].part = s.factory[rear].part
		}
	}
}

// Trial removals are confined to the original subtree. Never discard an
// earlier purchase, a loaded-magazine slot, or a required non-target assembly.
func (s *gunSearch) root(t gunTree, parent int, slot *armSlot) {
	old := t.occupant(parent, slot)
	if old >= len(s.factory) {
		return
	}
	if old < 0 && gunSlot(slot) == "mod_stock" {
		for _, n := range t[parent+1:] {
			if n.part != nil && n.parent == parent && gunSlot(n.slot) == "mod_stock" {
				return
			}
		}
	}
	s.trial = append(s.trial[:0], t...)
	gain := 0.0
	if old >= 0 {
		if s.sight() && !t.leaf(old) || gunSlot(slot) == "mod_mount" {
			return
		}
		for i := old; i < len(t); i++ {
			n := t[i]
			if n.part == nil || i != old && s.trial[n.parent].part != nil {
				continue
			}
			if i >= len(s.factory) || n.part.Properties.PropertiesType == "ItemPropertiesMagazine" || gunOptic(n.part) != "" {
				return
			}
			gain -= s.value(n.part)
			s.trial[i].part = nil
		}
	}
	s.walk(s.trial, parent, slot, 0, 0, gain)
}

func (s *gunSearch) upgrade(t gunTree, group string) gunTree {
	s.group, s.bestScore, s.spend = group, 0, 0
	s.best = s.best[:0]
	for i, n := range t {
		if n.part == nil {
			continue
		}
		if s.sight() && i != 0 {
			switch gunSlot(n.slot) {
			case "mod_handguard", "mod_gas_block", "mod_sight_rear", "mod_muzzle":
				continue // no forward or backup glass as the primary optic
			}
		}
		for j := range n.part.Properties.Slots {
			slot := &n.part.Properties.Slots[j]
			if !s.path(slot, 0) {
				continue
			}
			if group == "mod_gas_block" {
				old := t.occupant(i, slot)
				if old < 0 || t[old].part.ID != gunFrontPost {
					continue
				}
			}
			s.root(t, i, slot)
		}
	}
	if s.spend == 0 {
		return t
	}
	s.allowance -= s.spend
	return append(t[:0], s.best...)
}

func (b *gunBench) tune(factory gunTree, tier, role string) (gunTree, string) {
	base := factory[0].part
	// These factory configurations ship without iron sights.
	needsOptic := base.ID == "5de652c31b7e3716273428be" || base.ID == "5bfea6e90db834001b7347f3"
	if tier == "budget" && !needsOptic {
		return factory, role
	}
	s := gunSearch{gunBench: b, factory: factory, tier: tier, allowance: 85000}
	if tier == "meta" {
		s.allowance = 350000
	}
	t := make(gunTree, len(factory), len(factory)+16)
	copy(t, factory)
	hasOptic := slices.ContainsFunc(t, func(n gunNode) bool { return gunOptic(n.part) != "" })
	if !hasOptic {
		if role == "range" || role == "flex" && b.m.Filter.Style == "range" {
			t = s.upgrade(t, "range")
			if len(t) > len(factory) {
				role = "range"
			}
		}
		if len(t) == len(factory) && role != "range" {
			t = s.upgrade(t, "push")
			if len(t) > len(factory) && b.m.Filter.Style == "push" {
				role = "push"
			}
		}
		hasOptic = len(t) > len(factory)
	}
	if needsOptic && !hasOptic {
		return nil, role
	}
	if tier == "budget" {
		return t, role
	}
	if hasOptic {
		t = s.upgrade(t, "mod_gas_block")
	}
	for _, group := range []string{"mod_muzzle", "mod_foregrip", "mod_stock", "mod_pistol_grip", "mod_charge"} {
		t = s.upgrade(t, group)
	}
	return t, role
}
