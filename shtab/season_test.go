package main

import (
	"strings"
	"testing"
	"time"
)

func TestSeasonRolloverAndCache(t *testing.T) {
	s, lead, _ := squad(t)
	now := time.Now().UTC()
	season := catalogSeason{ID: "old-season", Name: "Kord Breach", Start: now.Add(-time.Hour).UnixMilli(), End: now.Add(time.Hour).UnixMilli()}
	if season.active(now) {
		t.Fatal("wrong season under current dates")
	}
	season.Name = "UNTAR Control"
	season.ID = "season-two"
	if !season.active(now) || season.active(now.Add(time.Hour)) {
		t.Fatal("invalid season boundary")
	}
	row := catalogEntry{Hit: Hit{Title: "Проверка условий", URL: catalogWiki + "Check"}, QuestID: "check", MapID: "56f40101d2720b2a4d8b45d6", Names: catalogNames("Проверка условий", "Check"), Prices: "150 EUR", Updated: now.Add(-7 * time.Hour).Unix()}
	snap := &catalogSnapshot{catalogHeader: catalogHeader{Season: season, Fetched: now, Count: 1}, rows: []catalogEntry{row}}
	if err := s.idx.save(snap); err != nil {
		t.Fatal(err)
	}
	s.idx = loadIndex(s.dir)
	s.loadTasks()
	hits := s.idx.Search("check")
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "UNTAR") || strings.Contains(hits[0].Text, "EUR") {
		t.Fatal(hits)
	}
	move(t, s, lead, Action{Kind: "join", On: true})
	v := move(t, s, lead, Action{Kind: "task", Value: "eft:check", On: true})
	if !strings.Contains(v.Plan[0], "Таможня") {
		t.Fatal(v.Plan)
	}
	s.idx.current.Store(nil)
	s.loadTasks()
	v = move(t, s, lead, Action{Kind: "task", Value: "eft:check", On: false})
	if len(player(v, lead).Tasks) != 0 || len(s.idx.Search("check")) != 0 {
		t.Fatal("stale task cannot be removed")
	}
}
