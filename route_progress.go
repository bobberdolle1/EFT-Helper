package main

import (
	"encoding/hex"
	"fmt"
	"slices"
)

// A stop is a location, not a row number: order and key holders may change
// during the raid. Exits and unlocated checklists are never marked complete.
func routeProgress(r Raid, stops []RouteStop) []RouteStop {
	for i := range stops {
		p := &stops[i]
		if !p.HasPos || p.Kind == "exit" || p.Kind == "backup" {
			continue
		}
		key := fmt.Sprintf("%s:%s:%s:%.5f:%.5f:%s", r.Map, p.Kind, p.Floor, p.X, p.Y, p.Title)
		p.ID = hex.EncodeToString(digest(key)[:8])
		p.Visited = slices.Contains(r.Visited, p.ID)
	}
	return stops
}

func nextStop(stops []RouteStop) int {
	return slices.IndexFunc(stops, func(stop RouteStop) bool { return stop.ID != "" && !stop.Visited })
}
