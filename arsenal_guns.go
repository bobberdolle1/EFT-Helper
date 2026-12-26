package main

import (
	"math"
	"slices"
	"strings"
)

// Classify the feed rather than hardcoding the wipe's weapons. A new rifle
// still needs an obtainable, fully assembled factory preset and matching ammo.
func gunRole(base *armItem) string {
	switch base.ID {
	case "587e02ff24597743df3deaeb", "5c501a4d2e221602b412b540": // OP-SKS, VPO-101
		return "range"
	case "57c44b372459772d2b39b8ce": // AS VAL
		return "push"
	}
	for _, category := range base.Categories {
		switch category {
		case "5447b6254bdc2dc3278b4568", "5447b6194bdc2d67278b4567":
			return "range"
		case "5447b6094bdc2dc3278b4567", "5447b5e04bdc2d62278b4567":
			return "push"
		case "5447b5f14bdc2d61278b4567", "5447b5fc4bdc2d87278b4567", "6ae86460b10c4a459f08632c", "6ae86460b0675a875c08632d":
			return "flex"
		}
	}
	return ""
}

// Parent indexes always precede children. The first len(factory) positions
// preserve the preset's physical parts, including repeated identical rails.
type gunNode struct {
	part   *armItem
	slot   *armSlot
	parent int
}

type gunTree []gunNode

func (t gunTree) occupant(parent int, slot *armSlot) int {
	for i := parent + 1; i < len(t); i++ {
		if t[i].part != nil && t[i].parent == parent && t[i].slot == slot {
			return i
		}
	}
	return -1
}

func (t gunTree) leaf(i int) bool {
	for _, n := range t[i+1:] {
		if n.part != nil && n.parent == i {
			return false
		}
	}
	return true
}

func gunClash(n gunNode, part *armItem, slot *armSlot) bool {
	return armConflict(n.part, part) || slices.Contains(n.part.ConflictingSlotIDs, slot.ID) ||
		n.slot != nil && slices.Contains(part.ConflictingSlotIDs, n.slot.ID)
}

// A flat contents list isn't proof of compatibility. Resolve actual parent
// edges, backtracking over ambiguous slots and requiring all mandatory edges.
func gunAttach(m *armMarket, t gunTree, loose []*armItem) gunTree {
	if len(loose) == 0 {
		for i, n := range t {
			for j, slot := range n.part.Properties.Slots {
				if slot.Required && t.occupant(i, &n.part.Properties.Slots[j]) < 0 {
					return nil
				}
			}
		}
		return t
	}
	for k, part := range loose {
		found := false
		for i, n := range t {
			for j := range n.part.Properties.Slots {
				slot := &n.part.Properties.Slots[j]
				if t.occupant(i, slot) >= 0 || !m.fits(*slot, part) {
					continue
				}
				if slices.ContainsFunc(t, func(other gunNode) bool { return gunClash(other, part, slot) }) {
					continue
				}
				found = true
				loose[0], loose[k] = loose[k], loose[0]
				assembled := gunAttach(m, append(t, gunNode{part, slot, i}), loose[1:])
				loose[0], loose[k] = loose[k], loose[0]
				if assembled != nil {
					return assembled
				}
			}
		}
		if found {
			break
		}
	}
	return nil
}

func gunFactory(m *armMarket, base, preset *armItem) gunTree {
	if !preset.Properties.Default || preset.Properties.BaseItem != base.ID || base.Properties.DefaultPreset != preset.ID {
		return nil
	}
	loose := make([]*armItem, 0, len(preset.ContainsItems))
	var receiver bool
	for _, c := range preset.ContainsItems {
		part := m.Items[c.Item]
		if part == nil || c.Count < 1 || c.Count > 64-len(loose) {
			return nil
		}
		if part.ID == base.ID {
			if receiver || c.Count != 1 {
				return nil
			}
			receiver = true
			continue
		}
		for range c.Count {
			loose = append(loose, part)
		}
	}
	if !receiver {
		return nil
	}
	t := make(gunTree, 1, 1+len(loose))
	t[0] = gunNode{part: base, parent: -1}
	return gunAttach(m, t, loose)
}

func (t gunTree) magazine(m *armMarket) string {
	for _, n := range t {
		if n.part == nil || n.part.Properties.PropertiesType != "ItemPropertiesMagazine" || n.part.Properties.Capacity < 1 {
			continue
		}
		for _, id := range t[0].part.Properties.AllowedAmmo {
			if m.Prices[id].Unit > 0 && slices.Contains(n.part.Properties.AllowedAmmo, id) {
				return n.part.ID
			}
		}
	}
	return ""
}

// The feed's recoilModifier is a signed fraction of receiver recoil, not
// of the previous attachment's result. Round only the final two axes.
func (t gunTree) stats() (int, int, float64) {
	base := t[0].part.Properties
	ergo, factor := base.Ergonomics, 1.0
	for _, n := range t[1:] {
		if n.part != nil {
			ergo += n.part.Properties.Ergonomics
			factor += n.part.Properties.RecoilModifier
		}
	}
	factor = math.Round(factor*1e6) / 1e6
	return int(math.Round(base.RecoilVertical * factor)), int(math.Round(base.RecoilHorizontal * factor)), math.Round(ergo*100) / 100
}

func gunSlot(slot *armSlot) string {
	return strings.TrimRight(slot.NameID, "_0123456789")
}

func gunLabel(n gunNode) string {
	if gunOptic(n.part) != "" {
		return "Прицел"
	}
	switch gunSlot(n.slot) {
	case "mod_pistol_grip":
		return "Рукоятка"
	case "mod_foregrip":
		return "Передняя рукоятка"
	case "mod_stock":
		return "Приклад"
	case "mod_handguard":
		return "Цевьё"
	case "mod_muzzle":
		return "Дульное устройство"
	case "mod_gas_block":
		return "Газблок"
	case "mod_charge":
		return "Рукоятка взведения"
	case "mod_reciever":
		return "Крышка"
	}
	return "Крепление"
}

func (b *gunBench) build(factory, t gunTree, preset armLine, tier, style string) (armGun, bool) {
	base := t[0].part
	g := armGun{
		ID: preset.ID + "-" + tier, Title: base.Short, Tier: tier, Style: style,
		BaseID: base.ID, MagazineID: t.magazine(b.m), Caliber: armCaliber(base.Properties.Caliber), RPM: base.Properties.FireRate,
		Image: "/api/arsenal/image/" + preset.ID, Source: preset.URL, Guide: base.Guide,
		Total: preset.Unit, Level: preset.Level, Lines: make([]armLine, 1, 1+len(t)-len(factory)),
	}
	if g.MagazineID == "" {
		return armGun{}, false
	}
	g.Lines[0] = preset
	g.Vertical, g.Horizontal, g.Ergo = t.stats()
	for i := 1; i < len(factory); i++ {
		if t[i].part == nil {
			g.Remove = append(g.Remove, factory[i].part.Name)
		} else {
			g.Included = append(g.Included, factory[i].part.Name)
		}
	}
	for i := len(factory); i < len(t); i++ {
		n := t[i]
		line, ok := b.m.line(n.part.ID, gunLabel(n), 1)
		if !ok {
			return armGun{}, false
		}
		if alt, ok := b.alternative(factory, t, i, line.Slot); ok {
			line.Alternatives = []armLine{alt}
		}
		g.Lines = append(g.Lines, line)
		g.Total += line.Unit
		g.Level = max(g.Level, line.Level)
	}
	return g, true
}

func armGuns(m *armMarket) []armGun {
	b := gunBench{m: m, options: make(map[*armSlot][]*armItem)}
	var guns []armGun
	for _, base := range m.List {
		if base.Properties.DefaultPreset == "" {
			continue
		}
		role := gunRole(base)
		if role == "" {
			continue
		}
		preset := m.Items[base.Properties.DefaultPreset]
		if preset == nil {
			continue
		}
		line, ok := m.line(preset.ID, "Оружие в сборе", 1)
		if !ok {
			continue
		}
		factory := gunFactory(m, base, preset)
		if factory == nil || factory.magazine(m) == "" {
			continue
		}
		var previous gunTree
		for _, tier := range []string{"budget", "balanced", "meta"} {
			if tier == "meta" && m.Filter.Level < 3 && !m.Filter.Flea {
				continue
			}
			t, style := b.tune(factory, tier, role)
			if t == nil || slices.Equal(t, previous) || tier != "budget" && len(t) == len(factory) {
				continue
			}
			if tier == "meta" {
				// A pricier optic or a cosmetic replacement alone isn't meta.
				if len(t)-len(factory) < 3 || previous == nil {
					continue
				}
				v, h, e := t.stats()
				last := guns[len(guns)-1]
				if v >= last.Vertical && h >= last.Horizontal && e <= last.Ergo {
					continue
				}
			}
			if g, ok := b.build(factory, t, line, tier, style); ok {
				guns = append(guns, g)
				previous = t
			}
		}
	}
	return guns
}
