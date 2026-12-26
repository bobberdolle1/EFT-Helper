package main

import (
	"slices"
	"strings"
	"time"
)

// Different instances of a location share the same overview, not their rules.
var locationIDs = map[string]string{
	"55f2d3fd4bdc2d5f408b4567": "factory", "59fc81d786f774390775787e": "factory",
	"56f40101d2720b2a4d8b45d6": "customs", "5704e3c2d2720bac5b8b4567": "woods",
	"5704e4dad2720bb55b8b4567": "lighthouse", "5704e554d2720bac5b8b456e": "shoreline",
	"5704e5fad2720bc05b8b4567": "reserve", "5714dbc024597771384a510d": "interchange",
	"5714dc692459777137212e12": "streets-of-tarkov", "5b0fc42d86f7744a585f9105": "labs",
	"6a294a5b5eb5f9a1700417b7": "labs", "65cc8f81a9aac3e77d0cfd3e": "terminal",
	"653e6760052c01c1c805532f": "ground-zero", "65b8d6f5cdde2479cb2a3125": "ground-zero",
}

func (s *server) loadTasks() {
	snapshot := s.idx.current.Load()
	cards := guides()
	known := map[string]bool{}
	for _, g := range cards {
		if g.Kind == "quest" {
			known[norm(g.Title)] = true
		}
	}
	if snapshot.usable(time.Now()) {
		mode := "Справка обычного PvP, не UNTAR. "
		if snapshot.Season.ID != "" {
			mode = "UNTAR Control · "
		}
		for i := range snapshot.rows {
			entry := &snapshot.rows[i]
			if entry.QuestID == "" || known[norm(entry.Title)] {
				continue
			}
			cards = append(cards, Guide{ID: "eft:" + entry.QuestID, Kind: "quest", Map: locationIDs[entry.MapID], Title: entry.Title, Text: mode + entry.Text, URL: entry.URL, Tags: strings.ReplaceAll(entry.Names, "\n", " ")})
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
