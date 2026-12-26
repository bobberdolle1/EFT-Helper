package main

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	armPeacekeeper = "5935c25fb3acc3127c3d8cd9"
	armTherapist   = "54cb57776803fa99248b456e"
)

func armIntersects(a, b []string) bool {
	for _, id := range a {
		if slices.Contains(b, id) {
			return true
		}
	}
	return false
}

func armConflict(a, b *armItem) bool {
	return slices.Contains(a.ConflictingItems, b.ID) || slices.Contains(b.ConflictingItems, a.ID) ||
		armIntersects(a.ConflictingCategories, b.Categories) || armIntersects(b.ConflictingCategories, a.Categories)
}

func (m *armMarket) fits(slot armSlot, part *armItem) bool {
	if part == nil || slices.Contains(part.ConflictingSlotIDs, slot.ID) {
		return false
	}
	f := &slot.Filters
	return (slices.Contains(f.AllowedItems, part.ID) || armIntersects(f.AllowedCategories, part.Categories)) &&
		!slices.Contains(f.ExcludedItems, part.ID) && !armIntersects(f.ExcludedCategories, part.Categories)
}

// A higher-priced eligible offer can still fill a quantity the cheapest one cannot.
func (m *armMarket) offer(id string, q armQuote) {
	if old, ok := m.Prices[id]; ok {
		if old.Unit <= q.Unit {
			if old.Limit != 0 && (q.Limit == 0 || q.Limit > old.Limit) {
				m.backup[id] = append(m.backup[id], q)
			}
			return
		}
		if q.Limit != 0 {
			m.backup[id] = append(m.backup[id], old)
		}
	}
	m.Prices[id] = q
}

func (m *armMarket) line(id, slot string, count int) (armLine, bool) {
	it := m.Items[id]
	if it == nil || count < 1 {
		return armLine{}, false
	}
	q := m.Prices[id]
	if q.Limit > 0 && count > q.Limit {
		q = armQuote{}
		for _, alt := range m.backup[id] {
			if (alt.Limit == 0 || alt.Limit >= count) && (q.Unit == 0 || alt.Unit < q.Unit) {
				q = alt
			}
		}
	}
	return armLine{ID: id, Name: it.Name, Short: it.Short, Count: count, Slot: slot,
		URL: "https://tarkov.dev/item/" + url.PathEscape(it.Slug), armQuote: q}, q.Unit > 0
}

// Do not use handbook valuations or 24h averages as buy offers. An offer is
// eligible only within the selected character's economy and unlocks.
func (s *armShelf) market(key armKey, now time.Time) armMarket {
	m := armMarket{Items: s.items, List: s.list, Filter: key.filter,
		Prices: make(map[string]armQuote, len(s.items)/2), backup: make(map[string][]armQuote)}
	unlocked := make(map[string]bool)
	for done := range strings.SplitSeq(key.done, "\x00") {
		if done != "" {
			unlocked[strings.TrimPrefix(done, "eft:")] = true
		}
	}
	for _, it := range s.list {
		if armFresh(it.UpdatedAt, now) {
			for _, o := range it.Offers {
				if o.Level > key.filter.Level || (o.Unlock != "" && !unlocked[o.Unlock] && !unlocked[s.quests[o.Unlock]]) {
					continue
				}
				if key.filter.Mode == "untar" && o.Currency == "USD" {
					continue
				}
				q := o.armQuote
				if key.markup || (key.discount && o.Trader == armTherapist) {
					percent := 150
					if !key.markup {
						percent = 95
					}
					q.Price = (q.Price*percent + 99) / 100
					q.Unit = (o.Unit*q.Price + o.Price - 1) / o.Price
				}
				m.offer(it.ID, q)
			}
		}
		if key.filter.Flea && it.Flea > 0 && armFresh(it.Scan, now) && !slices.Contains(it.Types, "noFlea") {
			// The feed supplies RUB equivalent even when Peace Market requires EUR.
			m.offer(it.ID, armQuote{Vendor: "Барахолка", Price: it.Flea, Unit: it.Flea, Currency: "RUB", FleaLevel: it.MinLevelForFlea})
		}
	}
	return m
}

func armFresh(ts int64, now time.Time) bool {
	return ts > 0 && ts <= now.Unix()+60 && ts >= now.Unix()-86400
}

func (m *armMarket) comparison() (ammo, plates []armStat) {
	for _, it := range m.List {
		p := &it.Properties
		switch {
		case p.PropertiesType == "ItemPropertiesAmmo" && p.Damage > 0:
			row, _ := m.line(it.ID, "Патрон", 1)
			ammo = append(ammo, armStat{armLine: row, Caliber: armCaliber(p.Caliber), Damage: p.Damage,
				Pen: p.PenetrationPower, ArmorDamage: p.ArmorDamage, Projectiles: max(1, p.ProjectileCount)})
		case slices.Contains(it.Types, "armorPlate") && p.Class > 0:
			row, _ := m.line(it.ID, "Плита", 1)
			plates = append(plates, armStat{armLine: row, Class: p.Class, Durability: p.Durability, Material: armMaterial(p.Material), Weight: it.Weight})
		}
	}
	return ammo, plates
}

var armCalibers = map[string]string{
	"556x45NATO": "5,56×45", "12g": "12/70", "762x54R": "7,62×54R", "762x39": "7,62×39", "40mmRU": "40 мм ВОГ",
	"9x19PARA": "9×19", "545x39": "5,45×39", "762x25TT": "7,62×25 ТТ", "9x18PM": "9×18 ПМ", "9x18PMM": "9×18 ПММ", "9x39": "9×39",
	"762x51": "7,62×51", "366TKM": ".366 ТКМ", "9x21": "9×21", "20g": "20/70", "46x30": "4,6×30", "127x55": "12,7×55",
	"57x28": "5,7×28", "1143x23ACP": ".45 ACP", "23x75": "23×75", "40x46": "40×46", "762x35": ".300 BLK",
	"86x70": ".338 LM", "9x33R": ".357 Magnum", "26x75": "26×75", "68x51": "6,8×51", "127x33": ".50 AE",
	"784x49": "7,84×49", "127x99": "12,7×99", "93x64": "9,3×64", "58x42": "5,8×42",
}

func armCaliber(raw string) string {
	code := strings.TrimPrefix(raw, "Caliber")
	if text := armCalibers[code]; text != "" {
		return text
	}
	return code
}
func armMaterial(raw string) string {
	switch raw {
	case "UHMWPE":
		return "Полиэтилен"
	case "Titan":
		return "Титан"
	case "ArmoredSteel":
		return "Бронесталь"
	case "Ceramic":
		return "Керамика"
	case "Combined":
		return "Композит"
	case "Aluminium":
		return "Алюминий"
	case "Aramid":
		return "Арамид"
	}
	return raw
}

// This is an external comparison, not the source of the computed configuration.
// Only link models present in TarkovKit's index; pistols and new weapons may have none.
func armGuide(short, caliber string) string {
	const known = " m4a1 ak-74n aks-74u aks-74un aks-74ub akm vpo-136 vpo-209 akms akmn aks-74n akmsn ak-74m ak-101 ak-102 ak-103 ak-104 ak-105 sa58 hk-416a5 ak-74 aks-74 adar-2-15 ash-12 tx-15-dml mcx mk47 mk-17 mk-16 g36 rd-704 ak-545 ak-545-short aug-a1 aug-a3 ak-12 velociraptor x-17 ak-308 model-1 m16a1 m16a2 nl545-di nl545-gp qbz-191 type-20 sks as-val op-sks vpo-101 avt-40 svt-40 9a-91 vsk-94 sr-3m as-val-mod-4 pp-91-kedr pp-91-01-kedr-b pp-9-klin mpx mp5 pp-19-01 saiga-9 mp7a1 mp7a2 p90 mp5k-n mp9-n mp9 ppsh41 vector-45acp ump-45 vector-9x19 stm-9 sr-2m uzi-pro-pistol uzi-pro-smg uzi vss-vintorez rsass m1a svds sr-25 rfb mk-18-mjolnir g28 ak-50 tkpd sv-98 dvl-10 mosin-sniper mosin-infantry m700 vpo-215-gornostay t-5000m axmc trg-m10 mxlr mp-133 mp-43-1c mp-153 saiga-12k toz-106 m870 ks-23m 590a1 mp-155 mp-18 m3-super-90 sawed-off aa-12-gen-1 aa-12-gen-2 saiga-12k-fa rpk-16 pkm pkp rpd rpdn mk-43-mod-1 m60e6 "
	slug := strings.ReplaceAll(strings.ToLower(short), " ", "-")
	switch slug {
	case "mdr":
		switch caliber {
		case "Caliber556x45NATO":
			slug = "desert-tech-mdr-5-56x45-assault-rifle"
		case "Caliber762x51":
			slug = "desert-tech-mdr-7-62x51-assault-rifle"
		default:
			return ""
		}
	case "spear-6.8":
		slug = "spear-6-8"
	case "vector-.45acp":
		slug = "vector-45acp"
	case "as-val-mod.4":
		slug = "as-val-mod-4"
	case "mk-18-mjölnir":
		slug = "mk-18-mjolnir"
	default:
		if !strings.Contains(known, " "+slug+" ") {
			return ""
		}
	}
	return "https://tarkovkit.com/en/builds/best/" + slug
}
