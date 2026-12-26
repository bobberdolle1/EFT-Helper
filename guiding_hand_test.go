package main

import (
	"slices"
	"strings"
	"testing"
)

func TestGuidingHandPartialCatalogKeepsTrackedCards(t *testing.T) {
	s := &server{idx: &index{}, changed: make(chan struct{})}
	s.state.Players = []Player{{ID: "p", Tasks: []string{"eotl-in-beasts-skin"}, Done: []string{"eotl-failed-retreat"}}}
	s.idx.current.Store(&catalogSnapshot{rows: []catalogEntry{
		{QuestID: "first", Hit: Hit{Title: "Failed Retreat", Text: "Осмотрите казармы"}},
		{QuestID: "trial", Hit: Hit{Title: "In Beast’s Skin", Text: "Пройдите испытания"}},
		{QuestID: "mark", Hit: Hit{Title: "Задание из каталога"}, Names: catalogNames("Задание из каталога", "The Mark"),
			Needs: []GuideNeed{{Item: "Нож убийцы", Count: 3}}},
	}})
	s.loadTasks()
	for _, id := range []string{"first", "trial", "mark"} {
		if g := s.cat.guide("eft:" + id); g != nil {
			t.Errorf("catalog created a second copy: %+v", g)
		}
	}
	p := s.state.Players[0]
	first := s.cat.guide(p.Done[0])
	if first == nil || !strings.Contains(first.Text, "Осмотрите казармы") || first.Map != "reserve" || first.MinLevel != 9 || len(first.Prerequisites) != 2 || !slices.Contains(first.Unlocks, "Trails") {
		t.Errorf("completed card lost its objectives or route: %+v", first)
	}
	trial := s.cat.guide(p.Tasks[0])
	if trial == nil || !strings.Contains(trial.Text, "Пройдите испытания") || !slices.Contains(trial.Prerequisites, "Trails") {
		t.Errorf("tracked card no longer follows the live task: %+v", trial)
	}
	mark := s.cat.guide("eotl-the-mark")
	if mark == nil || len(mark.Needs) != 1 || mark.Needs[0].Item != "Нож убийцы" || mark.Needs[0].Count != 3 {
		t.Errorf("do not request both the knives and their barter ingredients: %+v", mark)
	}
}

func TestGuidingHandBundleKeepsLevelRestrictedTagsSeparate(t *testing.T) {
	c := Catalog{Guides: guides()}
	ordinary := Need{Item: "Армейский жетон", ItemID: "customdogtags12345678910", Count: 5}
	s := State{Players: []Player{{ID: "p", Needs: []Need{ordinary}}}}
	for range 2 {
		if err := s.apply(c, "p", false, Action{Kind: "add_quest_bundle", Value: "eotl-the-mark", On: true}); err != nil {
			t.Fatal(err)
		}
	}
	p := s.Players[0]
	if len(p.Tasks) != 1 || p.Tasks[0] != "eotl-the-mark" || len(p.Needs) != 4 {
		t.Fatalf("expected a single active trial and four distinct needs: %+v", p)
	}
	for item, count := range map[string]int{"Армейский жетон": 5, "15+": 6, "квас": 6, "Аполлон": 12} {
		i := slices.IndexFunc(p.Needs, func(n Need) bool {
			if item == ordinary.Item {
				return n.Item == ordinary.Item
			}
			return strings.Contains(n.Item, item)
		})
		if i < 0 || p.Needs[i].Count != count || p.Needs[i].FIR {
			t.Errorf("missing or incorrect %s ×%d: %+v", item, count, p.Needs)
		}
	}
}
