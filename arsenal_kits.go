package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

const (
	kitBody = iota
	kitFront
	kitBack
	kitRig
	kitHelmet
	kitHeadset
	kitBag
	kitHeal
	kitLight
	kitHeavy
	kitPain
	kitSplint
	kitSlots
)

var kitLabels = [kitSlots]string{
	"Бронежилет", "Плита · грудь", "Плита · спина", "Разгрузка", "Шлем", "Наушники", "Рюкзак",
	"Аптечка", "Лёгкое кровотечение", "Тяжёлое кровотечение", "Обезболивающее", "Перелом",
}

type kitSet struct {
	items         [kitSlots]*armItem
	price, points int
	front, back   int // actual protection, not the carrier's advertised class
	heals         int
}

// Keep only upgrades: a more expensive combination must also score higher.
// This leaves the actual minimum at index 0 and permits exact budget lookups.
type kitCurve []kitSet

// Don't spend an extra 100k on a marginal upgrade just because there's room.
func (s *kitSet) utility() int { return s.points - s.price/5000 }

func (c *kitCurve) offer(s kitSet) {
	a := *c
	i := sort.Search(len(a), func(i int) bool { return a[i].price >= s.price })
	if i > 0 && a[i-1].utility() >= s.utility() || i < len(a) && a[i].price == s.price && a[i].utility() >= s.utility() {
		return
	}
	j := i
	for j < len(a) && a[j].utility() <= s.utility() {
		j++
	}
	*c = slices.Replace(a, i, j, s)
}

// Compact price/quality curves are built once, not once per weapon or round.
type kitStock struct {
	available [kitSlots][]*armItem
	armor     []kitSet
	common    kitCurve
}

func (m *armMarket) kitStock() kitStock {
	var stock kitStock
	for _, x := range m.List {
		if m.Prices[x.ID].Unit <= 0 {
			continue
		}
		p := &x.Properties
		var slot int
		switch p.PropertiesType {
		case "ItemPropertiesPreset":
			base := m.Items[p.BaseItem]
			if base == nil || base.Properties.Class < 2 || !kitCarrier(base) {
				continue
			}
			slot = kitBody
		case "ItemPropertiesArmor", "ItemPropertiesChestRig":
			switch {
			case p.Class >= 2:
				slot = kitBody
			case p.Class == 0 && p.PropertiesType == "ItemPropertiesChestRig" && len(p.ArmorSlots) == 0:
				slot = kitRig
			default:
				continue
			}
		case "ItemPropertiesHelmet":
			if p.BlocksHeadset || p.Class < 2 || !slices.Contains(x.Types, "helmet") {
				continue
			}
			slot = kitHelmet
		case "ItemPropertiesHeadphone":
			// Rail-mounted RAC and EXFIL models aren't standalone headsets.
			if slices.Contains(x.Categories, "6ae86a506eb374e787058932") {
				continue
			}
			slot = kitHeadset
		case "ItemPropertiesBackpack":
			if p.Capacity < 6 || x.ID == "5e4abc6786f77406812bd572" { // SFMP: medical supplies only
				continue
			}
			slot = kitBag
		case "ItemPropertiesMedKit":
			slot = kitHeal
		case "ItemPropertiesMedicalItem":
			switch {
			case slices.Contains(p.Cures, "LightBleeding"):
				slot = kitLight
			case slices.Contains(p.Cures, "HeavyBleeding"):
				slot = kitHeavy
			case slices.Contains(p.Cures, "Fracture"):
				slot = kitSplint
			default:
				continue
			}
		case "ItemPropertiesPainkiller":
			slot = kitPain
		default:
			continue
		}
		stock.available[slot] = append(stock.available[slot], x)
	}
	for _, body := range stock.available[kitBody] {
		stock.armor = append(stock.armor, m.kitProtection(body)...)
	}
	for _, helmet := range stock.available[kitHelmet] {
		for _, ears := range stock.available[kitHeadset] {
			if armConflict(helmet, ears) {
				continue
			}
			p := &helmet.Properties
			s := kitSet{price: m.Prices[helmet.ID].Unit + m.Prices[ears.ID].Unit}
			s.items[kitHelmet], s.items[kitHeadset] = helmet, ears
			s.points = 16*p.Class + 3*len(p.Zones) + int(100*(p.ErgoPenalty+p.TurnPenalty+ears.Properties.DistanceModifier))
			stock.common.offer(s)
		}
	}
	for slot := kitBag; slot < kitSlots; slot++ {
		var next kitCurve
		for _, s := range stock.common {
			if slot == kitSplint { // useful on long routes, but not a prerequisite
				next.offer(s)
			}
			for _, x := range stock.available[slot] {
				q := m.Prices[x.ID]
				v := s
				v.items[slot] = x
				v.price += q.Unit
				switch slot {
				case kitBag:
					capacity := x.Properties.Capacity
					v.points += min(20, capacity)
					if m.Filter.Task == "loot" {
						v.points += 3 * capacity
					}
				case kitHeal:
					v.heals = 1
					v.points += min(x.Properties.Hitpoints, 400) / 20
					if x.Properties.Hitpoints == 100 {
						if pair, ok := m.line(x.ID, "", 2); ok {
							next.offer(v)
							v.heals = 2
							v.price = s.price + 2*pair.Unit
							v.points += 5
						}
					}
				case kitSplint:
					v.points += 4
				case kitLight, kitHeavy:
					if x.ID == "5751a25924597722c463c472" || x.ID == "5e8488fa988a8701445df1e4" { // army bandage, CALOK-B
						v.points += 3
					}
				}
				next.offer(v)
			}
		}
		stock.common = next
	}
	return stock
}

func kitCarrier(x *armItem) bool {
	return x.Properties.PropertiesType == "ItemPropertiesArmor" || x.Properties.PropertiesType == "ItemPropertiesChestRig"
}

func (m *armMarket) kitBase(x *armItem) *armItem {
	if x.Properties.PropertiesType == "ItemPropertiesPreset" {
		return m.Items[x.Properties.BaseItem]
	}
	return x
}

// A preset sells the listed plates with the carrier; a loose carrier does not.
// Check both positions, including quantity when one plate fits both sides.
func (m *armMarket) kitProtection(body *armItem) kitCurve {
	base := m.kitBase(body)
	var front, back []string
	var plated bool
	s := kitSet{price: m.Prices[body.ID].Unit, front: base.Properties.Class, back: base.Properties.Class}
	s.items[kitBody] = body
	for _, slot := range base.Properties.ArmorSlots {
		switch strings.ToLower(slot.NameID) {
		case "front_plate":
			front, plated = slot.AllowedPlates, true
		case "back_plate":
			back, plated = slot.AllowedPlates, true
		case "soft_armor_front":
			s.front = slot.Class
		case "soft_armor_back":
			s.back = slot.Class
		}
	}
	weight := 26
	if m.Filter.Task == "pvp" || m.Filter.Style == "push" {
		weight = 30
	}
	s.points = int(100*(base.Properties.SpeedPenalty+base.Properties.ErgoPenalty) - base.Weight)
	if !plated {
		s.points += weight*s.front + 8*s.back
		return kitCurve{s}
	}
	includedPlates := 0
	for _, item := range body.ContainsItems {
		if slices.Contains(front, item.Item) || slices.Contains(back, item.Item) {
			includedPlates += item.Count
		}
	}
	var choices kitCurve
	for _, f := range front {
		for _, b := range back {
			fp, bp := m.Items[f], m.Items[b]
			if fp == nil || bp == nil || fp.Properties.Class < 2 || bp.Properties.Class < 2 {
				continue
			}
			v := s
			needF, needB := true, true
			for _, included := range body.ContainsItems {
				n := included.Count
				if included.Item == f && n > 0 {
					needF = false
					n--
				}
				if included.Item == b && n > 0 {
					needB = false
				}
			}
			used := 2
			if needF {
				v.items[kitFront] = fp
				used--
			}
			if needB {
				v.items[kitBack] = bp
				used--
			}
			if used != includedPlates {
				continue
			}
			if needF && needB && f == b {
				pair, ok := m.line(f, "", 2)
				if !ok {
					continue
				}
				v.price += pair.Unit * 2
			} else {
				fq, bq := m.Prices[f], m.Prices[b]
				if needF && fq.Unit <= 0 || needB && bq.Unit <= 0 {
					continue
				}
				if needF {
					v.price += fq.Unit
				}
				if needB {
					v.price += bq.Unit
				}
			}
			v.front, v.back = fp.Properties.Class, bp.Properties.Class
			v.points += weight*v.front + 8*v.back - int(fp.Weight+bp.Weight)
			choices.offer(v)
		}
	}
	return choices
}

// Reserve another magazine-shaped space for the one coming out of the weapon.
type kitSpace struct{ width, height, count int }

func (need kitSpace) fits(rig *armItem) bool {
	if rig.Properties.Capacity < 6 {
		return false
	}
	if need.count == 0 {
		return true
	}
	for _, g := range rig.Properties.Grids {
		need.count -= max((g.Width/need.width)*(g.Height/need.height), (g.Width/need.height)*(g.Height/need.width))
		if need.count <= 0 {
			return true
		}
	}
	return false
}

func (stock *kitStock) vests(m *armMarket, need kitSpace) kitCurve {
	var out kitCurve
	for _, s := range stock.armor {
		base := m.kitBase(s.items[kitBody])
		if base.Properties.PropertiesType == "ItemPropertiesChestRig" {
			if need.fits(base) {
				s.points += min(18, base.Properties.Capacity)
				out.offer(s)
			}
			continue
		}
		for _, rig := range stock.available[kitRig] {
			if !need.fits(rig) || armConflict(base, rig) {
				continue
			}
			v := s
			v.items[kitRig] = rig
			v.price += m.Prices[rig.ID].Unit
			v.points += min(18, rig.Properties.Capacity)
			out.offer(v)
		}
	}
	return out
}

func kitFixedFeed(base, mag *armItem) bool {
	switch base.ID {
	case "54491c4f4bdc2db1078b4568", "56dee2bdd2720bc8328b4567", "606dae0ab0e443224b421bb7", // MP-133/153/155
		"5a7828548dc32e5a9c28b516", "5e848cc2988a8701445df1e8", "5e870397991fd70db46995c8", // M870, KS-23, 590A1
		"6259b864ebedf17603599e88", "67c6de3ce39861860909e8e5": // M3, MXLR
		return true
	}
	return mag.ID == "587df3a12459772c28142567" || mag.ID == "5ae0973a5acfc4001562206c" || // SKS, Mosin internal boxes
		slices.Contains(mag.Categories, "610720f290b75a49ff2e5e25") // cylinders
}

func kitTerrain(area string) (string, string) {
	switch area {
	case "factory", "labs", "end-of-the-line":
		return "push", "Для тесных проходов"
	case "woods", "lighthouse", "shoreline":
		return "range", "Для открытых участков"
	case "streets-of-tarkov", "ground-zero", "interchange":
		return "flex", "Для переходов от зданий к открытым прострелам"
	default:
		return "flex", "Для смены дистанции"
	}
}

type kitPick struct {
	gun                          *armGun
	armor, common                *kitSet
	ammo                         *armItem
	space                        kitSpace
	rounds, spares, total, score int
}

func kitGunScore(g *armGun, f armFilter) int {
	terrain, _ := kitTerrain(f.Map)
	score := int(g.Ergo)/4 + max(0, 100-g.Vertical)/5
	if g.Style == f.Style {
		score += 45
	}
	if g.Style == terrain {
		score += 25
	}
	if f.Task == "pvp" {
		score += min(g.RPM, 950) / 50
	}
	return score
}

func (m *armMarket) kitPicks(g *armGun, stock *kitStock, cache map[kitSpace]kitCurve) (floor int, value, best kitPick) {
	base, mag := m.Items[g.BaseID], m.Items[g.MagazineID]
	if base == nil || mag == nil || mag.Properties.Capacity <= 0 {
		return
	}
	fixed := kitFixedFeed(base, mag)
	bolt := slices.Contains(base.Categories, "5447b6254bdc2dc3278b4568")
	shell := slices.Contains(base.Categories, "5447b6094bdc2dc3278b4567") || base.Properties.Caliber == "Caliber12g"
	minAmmo, minMags, maxMags := 60, 1, 2
	if m.Filter.Style == "push" || m.Filter.Task == "pvp" {
		maxMags = 3
	}
	if fixed {
		minAmmo, minMags, maxMags = 30, 0, 0
	} else if mag.Width <= 0 || mag.Height <= 0 || m.Prices[mag.ID].Unit <= 0 {
		return
	}
	if bolt || shell {
		minAmmo = 20
	}
	gunScore := kitGunScore(g, m.Filter)
	// A two-round magazine forces a reload mid-fight. A stack of tiny
	// spares shouldn't outrank a usable primary just to afford better armor.
	if m.Filter.Style == "push" || m.Filter.Task == "pvp" && m.Filter.Style != "range" {
		gunScore -= 16 * max(0, 5-mag.Properties.Capacity)
	}
	for spares := minMags; spares <= maxMags; spares++ {
		need := kitSpace{}
		magCost := 0
		if !fixed {
			spare, ok := m.line(mag.ID, "", spares)
			if !ok {
				break
			}
			bought := spares
			for _, l := range g.Lines {
				if l.ID == mag.ID && l.Vendor == spare.Vendor {
					bought += l.Count
				}
			}
			if spare.Limit > 0 && bought > spare.Limit {
				continue
			}
			magCost = spares * spare.Unit
			need = kitSpace{mag.Width, mag.Height, spares + 1}
		}
		armor, ok := cache[need]
		if !ok {
			armor = stock.vests(m, need)
			cache[need] = armor
		}
		if len(armor) == 0 {
			continue
		}
		rounds := max(minAmmo, mag.Properties.Capacity*(spares+1))
		reserve := spares * min(8, mag.Properties.Capacity)
		for _, id := range base.Properties.AllowedAmmo {
			if m.Prices[id].Unit <= 0 || !slices.Contains(mag.Properties.AllowedAmmo, id) {
				continue
			}
			aq, ok := m.line(id, "", rounds)
			if !ok {
				continue
			}
			ammo := m.Items[id]
			if ammo.Properties.Damage <= 0 {
				continue // flash rounds are not a primary load
			}
			price := g.Total + aq.Unit*rounds + magCost
			p := kitPick{gun: g, armor: &armor[0], common: &stock.common[0], ammo: ammo, space: need, rounds: rounds, spares: spares}
			p.total = price + p.armor.price + p.common.price
			if floor == 0 || p.total < floor {
				floor = p.total
			}
			if m.Filter.Budget > 0 && p.total > m.Filter.Budget {
				continue
			}
			a := &ammo.Properties
			power := 2*a.PenetrationPower + min(160, a.Damage*max(1, a.ProjectileCount))/4
			if m.Filter.Task == "pvp" {
				power += a.PenetrationPower
			}
			// Economise on spare magazines and gear, not on ammunition that
			// makes the weapon useful for this raid.
			if spares == minMags {
				p.score = gunScore + power - p.total/1000
				if value.gun == nil || p.score > value.score || p.score == value.score && p.total < value.total {
					value = p
				}
			}
			for i := range armor {
				j := len(stock.common) - 1
				if m.Filter.Budget > 0 {
					left := m.Filter.Budget - price - armor[i].price
					j = sort.Search(len(stock.common), func(k int) bool { return stock.common[k].price > left }) - 1
					if j < 0 {
						break
					}
				}
				p.armor, p.common = &armor[i], &stock.common[j]
				p.total = price + p.armor.price + p.common.price
				p.score = gunScore + power + reserve + p.armor.utility() + p.common.utility() - price/10000
				if best.gun == nil || p.score > best.score || p.score == best.score && p.total < best.total {
					best = p
				}
			}
		}
	}
	return
}

func armKits(m *armMarket, guns []armGun) ([]armKit, int) {
	out := make([]armKit, 0, 3)
	if len(guns) == 0 {
		return out, 0
	}
	stock := m.kitStock()
	if len(stock.common) == 0 || len(stock.armor) == 0 {
		return out, 0
	}
	cache := make(map[kitSpace]kitCurve)
	type candidate struct{ value, best kitPick }
	picks := make([]candidate, 0, len(guns))
	floor := 0
	for i := range guns {
		minimum, value, best := m.kitPicks(&guns[i], &stock, cache)
		if minimum > 0 && (floor == 0 || minimum < floor) {
			floor = minimum
		}
		if best.gun != nil {
			picks = append(picks, candidate{value, best})
		}
	}
	// Prefer distinct platforms, then different builds. The economy option
	// must actually save money compared with the recommended pair.
	var selected [3]kitPick
	for i := range min(3, len(picks)) {
		var choice kitPick
		economy := false
		for _, distinct := range []bool{true, false} {
			for _, c := range picks {
				if slices.ContainsFunc(selected[:i], func(p kitPick) bool {
					return p.gun.ID == c.best.gun.ID || distinct && p.gun.BaseID == c.best.gun.BaseID
				}) {
					continue
				}
				p := c.best
				save := i == 2 && c.value.gun != nil && c.value.total*10 <= min(selected[0].total, selected[1].total)*9
				if save {
					p = c.value
				}
				if choice.gun == nil || save && !economy || save == economy && (p.score > choice.score || p.score == choice.score && p.total < choice.total) {
					choice, economy = p, save
				}
			}
			if choice.gun != nil {
				break
			}
		}
		selected[i] = choice
		out = append(out, stock.kit(m, choice, economy))
	}
	return out, floor
}

func (s *kitSet) bodyLabel() string {
	label := kitLabels[kitBody]
	if s.items[kitRig] == nil {
		label = "Бронеразгрузка"
	}
	if s.items[kitBody].Properties.PropertiesType == "ItemPropertiesPreset" {
		label += " с плитами"
	}
	return fmt.Sprintf("%s · грудь %d, спина %d", label, s.front, s.back)
}

// Each alternative is a single-line substitution, priced for the same quantity
// and checked against the other items left in the shopping list.
func (m *armMarket) kitAlternative(line *armLine, total int, x *armItem, slot string, n int) {
	if x.ID == line.ID || slices.ContainsFunc(line.Alternatives, func(a armLine) bool { return a.ID == x.ID }) {
		return
	}
	alt, ok := m.line(x.ID, slot, n)
	if !ok || m.Filter.Budget > 0 && total-line.Unit*line.Count+alt.Unit*n > m.Filter.Budget {
		return
	}
	i := sort.Search(len(line.Alternatives), func(i int) bool {
		a := line.Alternatives[i]
		return a.Unit*a.Count > alt.Unit*n
	})
	if i < 2 {
		line.Alternatives = slices.Insert(line.Alternatives, i, alt)
		if len(line.Alternatives) > 2 {
			line.Alternatives = line.Alternatives[:2]
		}
	}
}

func (stock *kitStock) alternatives(m *armMarket, p kitPick, slot int, line *armLine) {
	armor, common := &p.armor.items, &p.common.items
	if slot == kitBody {
		if armor[kitFront] != nil || armor[kitBack] != nil {
			return
		}
		for _, v := range stock.armor {
			if v.items[kitFront] != nil || v.items[kitBack] != nil {
				continue
			}
			x := v.items[kitBody]
			base := m.kitBase(x)
			v.items[kitRig] = armor[kitRig]
			if armor[kitRig] == nil {
				if base.Properties.PropertiesType != "ItemPropertiesChestRig" || !p.space.fits(base) {
					continue
				}
			} else if base.Properties.PropertiesType != "ItemPropertiesArmor" || armConflict(base, armor[kitRig]) {
				continue
			}
			m.kitAlternative(line, p.total, x, v.bodyLabel(), 1)
		}
		return
	}
	for _, x := range stock.available[slot] {
		count := 1
		switch slot {
		case kitHelmet:
			if armConflict(x, common[kitHeadset]) {
				continue
			}
		case kitHeadset:
			if armConflict(common[kitHelmet], x) {
				continue
			}
		case kitRig:
			if !p.space.fits(x) || armConflict(m.kitBase(armor[kitBody]), x) {
				continue
			}
		case kitHeal:
			if x.Properties.Hitpoints == 100 && p.common.heals*common[kitHeal].Properties.Hitpoints > 100 {
				count = 2
			}
		}
		m.kitAlternative(line, p.total, x, line.Slot, count)
	}
}

func (stock *kitStock) kit(m *armMarket, p kitPick, economy bool) armKit {
	g := p.gun
	mag := m.Items[g.MagazineID]
	k := armKit{Gun: *g, Total: p.total, Gear: make([]armLine, 0, kitSlots+2)}
	ammo, _ := m.line(p.ammo.ID, "Патроны", p.rounds)
	for _, id := range m.Items[g.BaseID].Properties.AllowedAmmo {
		if x := m.Items[id]; x != nil && x.Properties.Damage > 0 && slices.Contains(mag.Properties.AllowedAmmo, id) {
			m.kitAlternative(&ammo, p.total, x, ammo.Slot, p.rounds)
		}
	}
	k.Gear = append(k.Gear, ammo)
	if p.spares > 0 {
		spare, _ := m.line(mag.ID, fmt.Sprintf("Запасной магазин · %d мест", mag.Properties.Capacity), p.spares)
		k.Gear = append(k.Gear, spare)
	}
	for slot, label := range kitLabels {
		x := p.common.items[slot]
		if slot <= kitRig {
			x = p.armor.items[slot]
		}
		if x == nil {
			continue
		}
		count := 1
		switch slot {
		case kitBody:
			label = p.armor.bodyLabel()
		case kitFront:
			if x == p.armor.items[kitBack] {
				count, label = 2, "Плиты · грудь и спина"
			}
		case kitBack:
			if x == p.armor.items[kitFront] {
				continue
			}
		case kitHeal:
			count = p.common.heals
		}
		line, _ := m.line(x.ID, label, count)
		stock.alternatives(m, p, slot, &line)
		k.Gear = append(k.Gear, line)
	}
	terrain, lead := kitTerrain(m.Filter.Map)
	if economy {
		lead = "Экономный вариант"
	} else if terrain != g.Style {
		switch g.Style {
		case "push":
			lead = "Для ближнего боя"
		case "range":
			lead = "Для стрельбы издалека"
		default:
			lead = "Для смены дистанции"
		}
	}
	reserve := fmt.Sprintf("магазин на %d, запасных — %d", mag.Properties.Capacity, p.spares)
	if p.spares == 0 {
		reserve = fmt.Sprintf("заряжай по одному, ёмкость — %d", mag.Properties.Capacity)
	}
	detail := fmt.Sprintf("защита груди %d-го класса", p.armor.front)
	switch m.Filter.Task {
	case "loot":
		detail = fmt.Sprintf("рюкзак на %d яч.", p.common.items[kitBag].Properties.Capacity)
	case "pvp":
		detail += fmt.Sprintf(", пробитие %d", p.ammo.Properties.PenetrationPower)
	}
	k.Reason = fmt.Sprintf("%s: %s. Боезапас — %d шт., %s.", lead, detail, p.rounds, reserve)
	return k
}
