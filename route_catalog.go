package main

import (
	"math"
	"slices"
)

// One objective per overview. Points are alternatives, not a list of mandatory
// visits. Keep them separate from the player's manually placed pins.
type QuestStop struct {
	Map      string       `json:"map"`
	Title    string       `json:"title"`
	Keys     []string     `json:"keys,omitempty"`
	Points   []questPoint `json:"points,omitempty"`
	Extract  bool         `json:"extract,omitempty"`
	ExitName string       `json:"exitName,omitempty"`
}

type questPoint struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Floor string  `json:"floor,omitempty"`
}

func (c *catalogImport) appendObjective(stops []QuestStop, taskMap string, o *apiObjective, title string, keys []string) []QuestStop {
	// Hand-ins, skill levels and similar menu actions are not raid stops.
	// Some hand-ins do name a destination (e.g. a trader on Lighthouse).
	if len(o.Maps)+len(o.Zones)+len(o.PossibleLocations) == 0 {
		switch o.Type {
		case "visit", "findItem", "findQuestItem", "shoot", "mark", "plantItem", "plantQuestItem", "useItem", "extract":
		default:
			return stops
		}
	}
	start := len(stops)
	if len(o.Maps) == 1 {
		taskMap = o.Maps[0]
	}
	ensure := func(raw string) *QuestStop {
		if raw == "" {
			raw = taskMap
		}
		slug := resolveSnapshotMap(c.s, raw)
		if slug == "" {
			// An unsupported map ID must not turn into an any-map objective.
			slug = raw
		}
		for i := start; i < len(stops); i++ {
			if stops[i].Map == slug {
				return &stops[i]
			}
		}
		stops = append(stops, QuestStop{Map: slug, Title: title, Keys: keys, Extract: o.Type == "extract"})
		return &stops[len(stops)-1]
	}
	for _, m := range o.Maps {
		ensure(m)
	}
	// Day/night and level variants often repeat the same positions with
	// different precision. Use one complete instance per overview.
	source := make(map[string]string)
	add := func(raw string, p apiPosition) {
		if raw == "" {
			raw = taskMap
		}
		s := ensure(raw)
		if p.X == nil || p.Z == nil || (locationIDs[raw] != s.Map && raw != s.Map) {
			return
		}
		if prev := source[s.Map]; prev != "" && raw != prev {
			return
		}
		b := defaultMapBounds(s.Map)
		if b == nil {
			return
		}
		x, y, ok := worldToMapPercent(*p.X, *p.Z, *b)
		if !ok {
			return
		}
		point := questPoint{X: math.Round(x*100) / 100, Y: math.Round(y*100) / 100}
		if p.Y != nil {
			point.Floor = radioFloor(s.Map, *p.X, *p.Y, *p.Z)
		}
		if !slices.Contains(s.Points, point) {
			s.Points = append(s.Points, point)
		}
		source[s.Map] = raw
	}
	for _, z := range o.Zones {
		add(z.Map, z.Position)
	}
	for _, loc := range o.PossibleLocations {
		ensure(loc.Map)
		for _, p := range loc.Positions {
			add(loc.Map, p)
		}
	}
	if len(stops) == start {
		ensure(taskMap)
	}
	if o.ExitName != "" {
		for i := start; i < len(stops); i++ {
			s := &stops[i]
			for _, ex := range c.s.MapExtracts[s.Map] {
				if ex.Code == o.ExitName {
					s.ExitName = ex.Name
					if ex.HasPos {
						s.Points = []questPoint{{X: ex.X, Y: ex.Y}}
					}
					break
				}
			}
		}
	}
	return stops
}

// neededKeys is scoped to a map; requiredKeys is scoped to an objective.
// Don't send someone for the Customs key on the Factory leg of a delivery.
func (c *catalogImport) scopeQuestKeys(stops []QuestStop, q *apiTask) {
	for _, group := range q.NeededKeys {
		slug := resolveSnapshotMap(c.s, group.Map)
		if group.Map != "" && slug == "" {
			continue
		}
		for _, id := range group.Keys {
			key := truncateRunes(c.itemTitle(id), 64)
			if key == "" {
				continue
			}
			var first *QuestStop
			assigned := false
			for i := range stops {
				s := &stops[i]
				n := slices.Index(s.Keys, key)
				if slug != "" && s.Map != slug {
					// A single objective can span several maps while only
					// one instance needs this key. Don't edit shared slices.
					if n >= 0 {
						applies := false
						for _, other := range q.NeededKeys {
							if resolveSnapshotMap(c.s, other.Map) == s.Map && slices.Contains(other.Keys, id) {
								applies = true
								break
							}
						}
						if !applies {
							s.Keys = append(s.Keys[:n:n], s.Keys[n+1:]...)
						}
					}
					continue
				}
				assigned = assigned || n >= 0
				if first == nil {
					first = s
				}
			}
			if !assigned && first != nil {
				first.Keys = append(slices.Clip(first.Keys), key)
			}
		}
	}
}
