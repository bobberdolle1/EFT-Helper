package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

type RouteStop struct {
	ID      string  `json:"id,omitempty"`
	Visited bool    `json:"visited,omitempty"`
	Title   string  `json:"title"`
	Detail  string  `json:"detail"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	HasPos  bool    `json:"hasPos"`
	Kind    string  `json:"kind"`
	Floor   string  `json:"floor"`
}

type routeTarget struct {
	stop    RouteStop
	options []questPoint
}

// Called after brief: the raid's exit verdicts already reflect the remaining
// squad, solo restrictions and confirmations. Never personalize the order.
func squadRoute(s State, c Catalog) []RouteStop {
	r := &s.Raid
	live := make(map[string]string)
	holders := make(map[string][]string)
	owners := make(map[string][]string)
	var tasks []string
	var hostile bool
	for i := range s.Players {
		p := &s.Players[i]
		if !p.Joined || p.Status != "alive" {
			continue
		}
		live[p.ID] = p.Name
		hostile = hostile || p.Hostile
		keys := p.KeyList
		if len(keys) == 0 && p.Keys != "" {
			keys = splitKeyString(p.Keys)
		}
		for _, key := range keys {
			k := norm(key)
			holders[k] = append(holders[k], p.Name)
		}
		for _, id := range p.Tasks {
			if len(owners[id]) == 0 {
				tasks = append(tasks, id)
			}
			owners[id] = append(owners[id], p.Name)
		}
	}
	if len(live) == 0 {
		return nil
	}
	loc := c.location(r.Map)
	calibrated := loc != nil && loc.Bounds != nil && loc.Image != ""
	allowedExit := func(e *Exit) bool {
		return e.Verdict != "no" && !e.Closed && !(e.needsUN() && hostile) &&
			!(e.Kind == "car" && len(live) > 4) && !(e.Kind == "solo" && (r.Group || len(live) > 1))
	}
	var route, reminders, extracts []RouteStop
	var targets []routeTarget
	for _, pin := range r.Pins {
		name, present := live[pin.Owner]
		if !present {
			continue
		}
		switch pin.Kind {
		case "rally", "quest", "loot":
		default:
			continue
		}
		stop := RouteStop{Title: pin.Label, Kind: pin.Kind, Detail: "Метка · " + name, Floor: pin.Floor}
		if calibrated {
			stop.X, stop.Y, stop.HasPos = pin.X, pin.Y, true
		}
		if pin.Kind == "rally" {
			stop.Detail = "Сбор · " + name
			route = append(route, stop)
		} else if stop.HasPos {
			targets = append(targets, routeTarget{stop: stop})
		} else {
			reminders = append(reminders, stop)
		}
	}
	for _, id := range tasks {
		g := c.guide(id)
		if g == nil || (!g.onMap(r.Map) && (g.Map != "" || len(g.Maps) != 0)) {
			continue
		}
		who := strings.Join(owners[id], ", ")
		if len(g.Stops) == 0 {
			reminders = append(reminders, RouteStop{Kind: "quest", Title: g.Title, Detail: who + routeKeys(g.Keys, holders)})
			continue
		}
		// Curated guides can add a key not present in the API. Only attach
		// an unscoped key if this is a single-map guide.
		var extra []string
		if len(g.Keys) > 0 && len(g.Maps) == 0 && !slices.ContainsFunc(g.Stops, func(q QuestStop) bool { return len(q.Keys) > 0 }) {
			extra = g.Keys
		}
		for _, q := range g.Stops {
			if q.Map != "" && q.Map != r.Map {
				continue
			}
			keys := q.Keys
			if len(extra) > 0 {
				keys, extra = extra, nil
			}
			stop := RouteStop{Kind: "quest", Title: q.Title, Detail: g.Title + " · " + who + routeKeys(keys, holders)}
			if calibrated && len(q.Points) > 0 {
				point := q.Points[0]
				stop.X, stop.Y, stop.Floor, stop.HasPos = point.X, point.Y, point.Floor, true
				if len(q.Points) > 1 {
					stop.Detail += fmt.Sprintf(" · одна из %d точек", len(q.Points))
				}
			}
			switch {
			case q.Extract:
				// The objective remains in the list even when the squad has
				// ruled out its exit. Do not draw a leg toward a blocked one.
				n := -1
				if name := norm(q.ExitName); name != "" {
					n = slices.IndexFunc(r.Exits, func(e Exit) bool { return norm(e.Name) == name })
				}
				if n >= 0 && !allowedExit(&r.Exits[n]) {
					stop.Detail += " · выход недоступен отряду"
					stop.X, stop.Y, stop.HasPos, stop.Floor = 0, 0, false, ""
				} else {
					stop.Detail += " · сверь условия выхода"
				}
				extracts = append(extracts, stop)
			case stop.HasPos:
				targets = append(targets, routeTarget{stop: stop, options: q.Points})
			default:
				reminders = append(reminders, stop)
			}
		}
	}
	if len(targets) > 0 {
		route = orderTargets(route, targets, *loc.Bounds)
	}
	route = append(route, reminders...)
	// The shopping list says what is missing, never where it will spawn.
	type lootKey struct {
		item string
		fir  bool
	}
	loot := make(map[lootKey]int)
	for i := range s.Players {
		p := &s.Players[i]
		if _, present := live[p.ID]; !present {
			continue
		}
		if p.Goal != "" {
			route = append(route, RouteStop{Kind: "goal", Title: p.Goal, Detail: p.Name})
		}
		for _, need := range p.Needs {
			if need.Found >= need.Count {
				continue
			}
			k := lootKey{item: need.ItemID, fir: need.FIR}
			if k.item == "" {
				k.item = norm(need.Item)
			}
			detail := fmt.Sprintf("%s ×%d", p.Name, need.Count-need.Found)
			if index, ok := loot[k]; ok {
				route[index].Detail += ", " + detail
				continue
			}
			title := need.Item
			if k.fir {
				title += " · FIR"
			}
			loot[k] = len(route)
			route = append(route, RouteStop{Kind: "loot", Title: title, Detail: detail})
		}
	}
	route = append(route, extracts...)
	return routeExits(route, r, allowedExit, calibrated)
}

func routeKeys(keys []string, holders map[string][]string) string {
	if len(keys) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(" · Сверить ключи: ")
	for i, key := range keys {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(key)
		b.WriteString(" — ")
		if names := holders[norm(key)]; len(names) != 0 {
			b.WriteString(strings.Join(names, ", "))
		} else {
			b.WriteString("не отмечен")
		}
	}
	return b.String()
}

// Prefer the next nearby objective from the rally point (or the first
// selected target). This is an order of visits, not a walkable path.
func orderTargets(route []RouteStop, targets []routeTarget, b MapBounds) []RouteStop {
	w := math.Abs(b.Bounds[0][0] - b.Bounds[1][0])
	h := math.Abs(b.Bounds[0][1] - b.Bounds[1][1])
	if math.Mod(b.Rotation, 180) != 0 {
		w, h = h, w
	}
	for len(targets) > 0 {
		best := 0
		next := targets[0].stop
		if len(route) > 0 {
			from := &route[len(route)-1]
			distance := math.Inf(1)
			for i := range targets {
				t := &targets[i]
				consider := func(x, y float64, floor string) {
					dx, dy := (x-from.X)*w, (y-from.Y)*h
					if d := dx*dx + dy*dy; d < distance {
						distance, best, next = d, i, t.stop
						next.X, next.Y, next.Floor = x, y, floor
					}
				}
				if len(t.options) == 0 {
					consider(t.stop.X, t.stop.Y, t.stop.Floor)
				}
				for _, p := range t.options {
					consider(p.X, p.Y, p.Floor)
				}
			}
		}
		route = append(route, next)
		targets = slices.Delete(targets, best, best+1)
	}
	return route
}

func routeExits(route []RouteStop, r *Raid, allowed func(*Exit) bool, calibrated bool) []RouteStop {
	// Match brief's primary and alternate. Provisional candidates are only
	// useful when nobody has confirmed a common exit yet.
	for _, verdict := range []string{"yes", "check"} {
		var primary, backup *Exit
		for i := range r.Exits {
			e := &r.Exits[i]
			if e.Verdict != verdict || !allowed(e) {
				continue
			}
			if primary == nil {
				primary = e
				continue
			}
			if backup == nil {
				backup = e
			}
			if !(primary.needsUN() && e.needsUN()) && (e.Kind == "normal" || e.Kind != primary.Kind) {
				backup = e
				break
			}
		}
		if primary == nil {
			continue
		}
		for _, e := range []*Exit{primary, backup} {
			if e == nil {
				continue
			}
			stop := RouteStop{Title: e.Name, Detail: e.Reason, Kind: "exit"}
			if e == backup {
				stop.Kind = "backup"
			}
			if verdict == "check" {
				stop.Detail = "Не подтверждён · " + stop.Detail
			}
			if e.Note != "" {
				stop.Detail += " · " + e.Note
			}
			if calibrated && e.HasPos {
				stop.X, stop.Y, stop.HasPos = e.X, e.Y, true
			}
			route = append(route, stop)
		}
		return route
	}
	return route
}
