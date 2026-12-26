package main

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
)

type catalogIngredient struct {
	Item       string
	Count      float64 // Some recipes consume a fraction of a resource.
	Attributes struct {
		Tool, FoundInRaid, Functional bool
		MinLevel                      int
	}
}

func (c *catalogImport) ingredients(list []catalogIngredient) string {
	var b strings.Builder
	for _, part := range list {
		n, ok := c.itemIndex[part.Item]
		if !ok || part.Count <= 0 {
			return ""
		} // never publish a partial shopping list
		if b.Len() > 0 {
			b.WriteString("; ")
		}
		b.WriteString(c.s.rows[n].Title)
		b.WriteString(" ×")
		b.WriteString(strconv.FormatFloat(part.Count, 'f', -1, 64))
		if part.Attributes.MinLevel > 0 {
			fmt.Fprintf(&b, " (от ур. %d)", part.Attributes.MinLevel)
		}
		if part.Attributes.Tool {
			b.WriteString(" (инструмент)")
		}
		if part.Attributes.FoundInRaid {
			b.WriteString(" (FIR)")
		}
		if part.Attributes.Functional {
			b.WriteString(" (исправное)")
		}
	}
	return b.String()
}

type catalogStation struct {
	Name, NormalizedName string
	Levels               []struct {
		Level                    int
		ItemRequirements         []catalogIngredient
		StationLevelRequirements []struct {
			Station string
			Level   int
		}
		TraderRequirements []struct {
			Trader string
			Value  int
		}
		SkillRequirements []struct {
			Skill string
			Level int
		}
	}
}

func (c *catalogImport) economy() error {
	ru, en, err := c.dictionaryPair("hideout")
	if err != nil {
		return err
	}
	var stations map[string]catalogStation
	if _, _, err := c.data("hideout", func(d *json.Decoder) error { return d.Decode(&stations) }); err != nil {
		return err
	}
	if len(stations) == 0 {
		return fmt.Errorf("empty hideout index")
	}

	stationName := func(st catalogStation) string {
		if name := ru[st.Name]; name != "" {
			return name
		}
		if name := en[st.Name]; name != "" {
			return name
		}
		return strings.TrimSpace(st.NormalizedName)
	}

	// Sort station keys deterministically so JSONL output never shuffles between refreshes.
	stationIDs := make([]string, 0, len(stations))
	for id := range stations {
		stationIDs = append(stationIDs, id)
	}
	slices.Sort(stationIDs)

	for _, sid := range stationIDs {
		station := stations[sid]
		name := stationName(station)
		if name == "" {
			continue
		}
		levels := slices.Clone(station.Levels)
		slices.SortStableFunc(levels, func(a, b struct {
			Level                    int
			ItemRequirements         []catalogIngredient
			StationLevelRequirements []struct {
				Station string
				Level   int
			}
			TraderRequirements []struct {
				Trader string
				Value  int
			}
			SkillRequirements []struct {
				Skill string
				Level int
			}
		}) int {
			return a.Level - b.Level
		})
		for _, level := range levels {
			list := c.ingredients(level.ItemRequirements)
			if list == "" {
				continue
			}
			for _, req := range level.StationLevelRequirements {
				if reqName := stationName(stations[req.Station]); reqName != "" && req.Level > 0 {
					list += fmt.Sprintf("; %s ур. %d", reqName, req.Level)
				}
			}
			for _, req := range level.TraderRequirements {
				if vendor := c.trader(req.Trader, req.Value, ""); vendor != "" {
					list += "; " + vendor
				}
			}
			for _, req := range level.SkillRequirements {
				if skill := strings.TrimSpace(req.Skill); skill != "" && req.Level > 0 {
					list += fmt.Sprintf("; %s ур. %d", skill, req.Level)
				}
			}
			title := fmt.Sprintf("%s · ур. %d", name, level.Level)
			c.s.rows = append(c.s.rows, catalogEntry{
				Hit:     Hit{Title: title, Text: "Убежище: " + list, URL: catalogHelp + "hideout-areas"},
				Names:   catalogNames(name, title, station.NormalizedName, "убежище", "hideout"),
				Details: catalogKey(list),
			})
		}
	}

	for _, set := range []string{"crafts", "barters"} {
		before := len(c.s.rows)
		_, _, err := c.data(set, func(d *json.Decoder) error {
			return catalogEach(d, func(key string, d *json.Decoder) error {
				var raw json.RawMessage
				if err := d.Decode(&raw); err != nil {
					return err
				}
				var offer struct {
					Station, Trader, TaskUnlock      string
					Level, MinTraderLevel            int
					RequiredItems                    []catalogIngredient
					RequiredQuestItems, GameEditions []json.RawMessage
					ProductItem, OfferedItem         catalogIngredient
				}
				if err := json.Unmarshal(raw, &offer); err != nil {
					log.Printf("catalog: skipping malformed %s offer %s: %v", set, key, err)
					return nil
				}
				if len(offer.RequiredQuestItems) > 0 || len(offer.GameEditions) > 0 {
					return nil
				}
				product, kind, enKind := offer.OfferedItem, "Бартер", "barter"
				var source string
				if set == "crafts" {
					product, kind, enKind = offer.ProductItem, "Крафт", "craft"
					name := stationName(stations[offer.Station])
					if name == "" {
						return nil
					}
					source = fmt.Sprintf("%s ур. %d", name, offer.Level)
					if offer.TaskUnlock != "" {
						quest := c.quests[offer.TaskUnlock+" name"]
						if quest == "" {
							quest = c.questsEn[offer.TaskUnlock+" name"]
						}
						if quest == "" {
							return nil
						}
						source += " после «" + quest + "»"
					}
				} else {
					// The API reports fractional GP coins for some offers. There
					// is no reliable way to recover the payable integer amount.
					for _, part := range offer.RequiredItems {
						if part.Count != float64(int(part.Count)) {
							return nil
						}
					}
					source = c.trader(offer.Trader, offer.MinTraderLevel, offer.TaskUnlock)
				}
				n, ok := c.itemIndex[product.Item]
				if !ok || product.Count <= 0 || source == "" {
					return nil
				}
				list := c.ingredients(offer.RequiredItems)
				if list == "" {
					return nil
				}
				item := &c.s.rows[n]
				title := fmt.Sprintf("%s: %s ×%g", kind, item.Title, product.Count)
				c.s.rows = append(c.s.rows, catalogEntry{
					Hit:     Hit{Title: title, Text: source + ": " + list, URL: item.URL},
					Names:   catalogNames(kind, enKind) + item.Names,
					Details: catalogKey(source + " " + list),
				})
				return nil
			})
		})
		if err != nil {
			log.Printf("catalog: %s skipped (%v)", set, err)
			continue
		}
		if len(c.s.rows) == before {
			log.Printf("catalog: empty %s index", set)
		}
	}
	return nil
}
