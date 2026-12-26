package main

import (
	"slices"
	"strings"
	"time"
)

// Different instances of a location share the same overview, not their rules.
// Dynamic ObjectIDs fetched from json.tarkov.dev/{mode}/maps override/extend this table!
var locationIDs = map[string]string{
	"55f2d3fd4bdc2d5f408b4567": "factory", "59fc81d786f774390775787e": "factory",
	"56f40101d2720b2a4d8b45d6": "customs", "5704e3c2d2720bac5b8b4567": "woods",
	"5704e4dad2720bb55b8b4567": "lighthouse", "5704e554d2720bac5b8b456e": "shoreline",
	"5704e5fad2720bc05b8b4567": "reserve", "5714dbc024597771384a510d": "interchange",
	"5714dc692459777137212e12": "streets-of-tarkov", "5b0fc42d86f7744a585f9105": "labs",
	"6a294a5b5eb5f9a1700417b7": "labs", "65cc8f81a9aac3e77d0cfd3e": "terminal",
	"653e6760052c01c1c805532f": "ground-zero", "65b8d6f5cdde2479cb2a3125": "ground-zero",
	"6abfb97d7cf98258c40ebf11": "end-of-the-line",
}

// curatedQuestAliases maps normalized RU/EN task names from tarkov.dev onto the curated
// guide IDs in catalog_guides.go so live UNTAR task objectives enrich & replace stale guides
// without creating duplicates (e.g., "Оружейник. Часть 1" <-> "gunsmith").
var curatedQuestAliases = map[string]string{
	"спасениекрота":           "mole",
	"savingthemole":           "mole",
	"первыйвочереди":          "first-in-line",
	"firstinline":             "first-in-line",
	"стрельбапобаночкам":      "shooting-cans",
	"shootingcans":            "shooting-cans",
	"поконям":                 "burning-rubber",
	"burningrubber":           "burning-rubber",
	"роскошнаяжизнь":          "wine",
	"luxuriouslife":           "wine",
	"пробапера":               "debut",
	"debut":                   "debut",
	"дефицит":                 "shortage",
	"shortage":                "shortage",
	"проверканавшивость":      "watch",
	"backgroundcheck":         "watch",
	"операцияводолей":         "aquarius",
	"операцияводолейчасть1":   "aquarius",
	"операция«водолей»":       "aquarius",
	"операция«водолей»часть1": "aquarius",
	"operationaquarius":       "aquarius",
	"operationaquariuspart1":  "aquarius",
	"вымогатель":              "extortionist",
	"theextortionist":         "extortionist",
	"посылкаизпрошлого":       "delivery",
	"deliveryfromthepast":     "delivery",
	"нефтянка":                "tanker",
	"bpdepot":                 "tanker",
	"oilrun":                  "tanker",
	"санэпидемнадзор":         "gas-analyzer",
	"санэпидемнадзорчасть1":   "gas-analyzer",
	"санэпиднадзорчасть1":     "gas-analyzer",
	"sanitarystandards":       "gas-analyzer",
	"sanitarystandardspart1":  "gas-analyzer",
	"поручение":               "jaeger",
	"introduction":            "jaeger",
	"поисковаямиссия":         "convoy",
	"searchmission":           "convoy",
	"распродажа":              "sale",
	"bigsale":                 "sale",
	"рыболовныеснасти":        "fishing",
	"fishinggear":             "fishing",
	"отдыхуморя":              "vacation",
	"seasidevacation":         "vacation",
	"бункер":                  "bunker",
	"бункерчасть1":            "bunker",
	"thebunker":               "bunker",
	"thebunkerpart1":          "bunker",
	"переписьнаселения":       "census",
	"populationcensus":        "census",
	"оружейникчасть1":         "gunsmith",
	"оружейник1":              "gunsmith",
	"оружейникмр133":          "gunsmith",
	"gunsmithpart1":           "gunsmith",
	"gunsmithmp133":           "gunsmith",
	"failedretreat":           "eotl-failed-retreat",
	"trails":                  "eotl-trails",
	"inbeastsskin":            "eotl-in-beasts-skin",
	"themark":                 "eotl-the-mark",
	"blindones":               "eotl-blind-ones",
	"masterofthedark":         "eotl-master-of-the-dark",
}

var questPunct = strings.NewReplacer("«", "", "»", "", "\"", "", "'", "", "’", "", "·", "", ":", "", ",", "")

func stripQuestPunct(s string) string {
	return questPunct.Replace(norm(s))
}

func matchCuratedQuestID(entry *catalogEntry) string {
	if entry == nil {
		return ""
	}
	if id, ok := curatedQuestAliases[stripQuestPunct(entry.Title)]; ok {
		return id
	}
	for line := range strings.SplitSeq(entry.Names, "\n") {
		if id, ok := curatedQuestAliases[stripQuestPunct(line)]; ok {
			return id
		}
	}
	return ""
}

func resolveSnapshotMap(snapshot *catalogSnapshot, mapID string) string {
	if mapID == "" {
		return ""
	}
	if snapshot != nil && len(snapshot.MapIDs) > 0 {
		if slug, ok := snapshot.MapIDs[mapID]; ok {
			return slug
		}
	}
	if slug, ok := locationIDs[mapID]; ok {
		return slug
	}
	return normalizeCatalogMap(mapID)
}

func enrichLocationsFromSnapshot(base []Location, snapshot *catalogSnapshot) []Location {
	if snapshot == nil || len(snapshot.MapExtracts) == 0 {
		return base
	}
	out := slices.Clone(base)
	for i := range out {
		live := snapshot.MapExtracts[out[i].ID]
		if len(live) == 0 {
			continue
		}
		exits := seasonalExits(out[i], snapshot, live)
		for _, lex := range live {
			idx := slices.IndexFunc(exits, func(e Exit) bool { return norm(e.Name) == norm(lex.Name) })
			if idx >= 0 {
				if out[i].Bounds != nil && lex.HasPos && lex.X > 0 && lex.X < 100 && lex.Y > 0 && lex.Y < 100 {
					exits[idx].X = lex.X
					exits[idx].Y = lex.Y
					exits[idx].HasPos = true
					if exits[idx].Side == "" && lex.Side != "" {
						exits[idx].Side = lex.Side
					}
				}
			} else if out[i].ID == "end-of-the-line" {
				// The dump may include world positions before we have a calibrated map.
				exits = append(exits, Exit{Name: lex.Name, Kind: lex.Kind})
			}
		}
		out[i].Exits = exits
	}
	return out
}

// A live refresh may change the requirements of exits already copied into
// a raid. Apply it like a radio update, without creating an undo for a player.
func (s *server) reloadTasks() error {
	s.loadTasks()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	next.Players = slices.Clone(next.Players)
	for i := range next.Players {
		next.Players[i].Exits = slices.Clone(next.Players[i].Exits)
	}
	next.syncMapExits(s.cat.location(next.Raid.Map))
	if slices.Equal(next.Raid.Exits, s.state.Raid.Exits) {
		return nil
	}
	return s.saveRaidLocked(next, "")
}

func (s *server) loadTasks() {
	snapshot := s.idx.current.Load()
	baseGuides := guides()
	curatedByID := make(map[string]Guide, len(baseGuides))
	curatedIdx := make(map[string]int, len(baseGuides))
	cards := make([]Guide, 0, len(baseGuides)+512)
	for _, g := range baseGuides {
		curatedByID[g.ID] = g
		curatedIdx[g.ID] = len(cards)
		cards = append(cards, g)
	}

	mapsList := locations()
	if snapshot.usable(time.Now()) {
		mapsList = enrichLocationsFromSnapshot(mapsList, snapshot)
		mode := "Справка обычного PvP, не UNTAR. "
		if snapshot.Season.ID != "" {
			mode = snapshot.Season.label() + " · "
		}
		consumedDeliveryPlant := false
		for i := range snapshot.rows {
			entry := &snapshot.rows[i]
			if entry.QuestID == "" {
				continue
			}
			mapSlug := resolveSnapshotMap(snapshot, entry.MapID)
			liveText := mode + entry.Text
			liveTags := strings.TrimSpace(strings.ReplaceAll(entry.Names, "\n", " "))

			curatedID := matchCuratedQuestID(entry)
			if curatedID != "" {
				if idx, ok := curatedIdx[curatedID]; ok {
					curated := curatedByID[curatedID]
					mergedText := liveText + "\n\nСовет: " + curated.Text
					if curatedID == "delivery" {
						if plant, hasPlant := curatedByID["delivery-plant"]; hasPlant {
							mergedText += "\n\nЗавод (закладка): " + plant.Text
							consumedDeliveryPlant = true
						}
					}
					maps := entry.QuestMaps
					if mapSlug == "" && len(maps) == 0 {
						mapSlug, maps = curated.Map, curated.Maps
					}
					trader := entry.Trader
					if trader == "" {
						trader = curated.Trader
					}
					level := entry.MinLevel
					if level == 0 {
						level = curated.MinLevel
					}
					prerequisites := entry.Prerequisites
					if len(prerequisites) == 0 {
						prerequisites = curated.Prerequisites
					}
					unlocks := entry.Unlocks
					if len(unlocks) == 0 {
						unlocks = curated.Unlocks
					}
					needs := slices.Clone(entry.Needs)
					if len(needs) == 0 {
						needs = slices.Clone(curated.Needs)
					}
					keys := slices.Clone(entry.Keys)
					if len(keys) == 0 {
						keys = slices.Clone(curated.Keys)
					}
					url := entry.URL
					if url == "" {
						url = curated.URL
					}
					// Replace stale hardcoded card in-place with live objectives + curated Russian tip!
					cards[idx] = Guide{
						ID:            curated.ID,
						Kind:          "quest",
						Map:           mapSlug,
						Maps:          maps,
						Title:         entry.Title,
						Text:          mergedText,
						URL:           url,
						Tags:          strings.TrimSpace(liveTags + " " + curated.Tags),
						Trader:        trader,
						MinLevel:      level,
						Needs:         needs,
						Keys:          keys,
						Stops:         entry.Stops,
						Prerequisites: slices.Clone(prerequisites),
						Unlocks:       slices.Clone(unlocks),
					}
					continue
				}
			}

			cards = append(cards, Guide{
				ID:            "eft:" + entry.QuestID,
				Kind:          "quest",
				Map:           mapSlug,
				Maps:          entry.QuestMaps,
				Title:         entry.Title,
				Text:          liveText,
				URL:           entry.URL,
				Tags:          liveTags,
				Trader:        entry.Trader,
				MinLevel:      entry.MinLevel,
				Needs:         slices.Clone(entry.Needs),
				Keys:          slices.Clone(entry.Keys),
				Stops:         entry.Stops,
				Prerequisites: slices.Clone(entry.Prerequisites),
				Unlocks:       slices.Clone(entry.Unlocks),
			})
		}
		if consumedDeliveryPlant {
			cards = slices.DeleteFunc(cards, func(g Guide) bool { return g.ID == "delivery-plant" })
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cat.Maps = mapsList
	// Keep already selected objectives visible and removable during patch transitions.
	for _, p := range s.state.Players {
		for _, set := range [][]string{p.Tasks, p.Done} {
			for _, id := range set {
				if slices.ContainsFunc(cards, func(g Guide) bool { return g.ID == id }) {
					continue
				}
				title := "Задание " + id
				if old := s.cat.guide(id); old != nil {
					title = old.Title
				}
				cards = append(cards, Guide{ID: id, Kind: "quest", Title: title, Text: "В текущем справочнике задания нет. Сверьте его в игре.", URL: "https://tarkov.dev/tasks/"})
			}
		}
	}
	s.cat.Guides = cards
	s.notifyLocked()
}
