package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestRouteImportProjectsRealZonesAndItems(t *testing.T) {
	// Coordinates from json.tarkov.dev/pvp-season/tasks: the lab office,
	// Delivery from the Past, and Health Care Privacy 6. The two Factory
	// instances report slightly different precision for the same zone.
	const body = `{"data":{"tasks":{"q":{"name":"name","map":"653e6760052c01c1c805532f",
		"neededKeys":[{"map":"653e6760052c01c1c805532f","keys":["key"]}],
		"objectives":[
			{"description":"office","type":"visit","zones":[{"map":"653e6760052c01c1c805532f","position":{"x":-13.48,"y":31.01,"z":51.33}}]},
			{"description":"disk","type":"findQuestItem","possibleLocations":[{"map":"653e6760052c01c1c805532f","positions":[{"x":-12.356882,"y":30.692001,"z":49.026344},{"x":-11.949866,"y":30.2254,"z":49.585052}]}]},
			{"description":"plant","type":"plantQuestItem","zones":[{"map":"55f2d3fd4bdc2d5f408b4567","position":{"x":41.74,"y":5.45,"z":40.82}},{"map":"59fc81d786f774390775787e","position":{"x":41.7418137,"y":5.448181,"z":40.8179}}]},
			{"description":"sample","type":"plantQuestItem","zones":[{"map":"5b0fc42d86f7744a585f9105","position":{"x":-131.95,"y":5.41,"z":-336.87}}]},
			{"description":"absent","type":"mark","zones":[{"map":"55f2d3fd4bdc2d5f408b4567","position":{"x":1}},{"map":"55f2d3fd4bdc2d5f408b4567","position":{"x":1000,"z":2000}}]},
			{"description":"optional","type":"visit","optional":true,"maps":["5704e3c2d2720bac5b8b4567"]}
		]}}}}`
	c := catalogImport{s: &catalogSnapshot{}, itemsRu: map[string]string{"key Name": "Ключ"},
		quests: map[string]string{"name": "Тест", "office": "Офис", "disk": "Диск", "plant": "Груз", "sample": "Проба", "absent": "Без координат", "optional": "Необязательно"}}
	if err := c.tasks(&http.Response{Body: io.NopCloser(strings.NewReader(body))}); err != nil {
		t.Fatal(err)
	}
	row := c.s.rows[0]
	if !slices.Equal(row.QuestMaps, []string{"ground-zero", "factory", "labs"}) || len(row.Stops) != 5 {
		t.Fatalf("lost objective or leaked optional map: %+v", row)
	}
	for _, tc := range []struct {
		index int
		point questPoint
	}{
		{0, questPoint{75.43, 35.93, "2 этаж"}},
		{2, questPoint{20.15, 24.74, "2 этаж"}},
		{3, questPoint{49.34, 74.9, "2 этаж"}},
	} {
		if !slices.Equal(row.Stops[tc.index].Points, []questPoint{tc.point}) {
			t.Errorf("unexpected projection: %+v", row.Stops[tc.index])
		}
	}
	if len(row.Stops[1].Points) != 2 || len(row.Stops[4].Points) != 0 || !slices.Contains(row.Stops[0].Keys, "Ключ") || len(row.Stops[2].Keys) != 0 {
		t.Fatalf("wrong map key, missing alternatives or invented coordinates: %+v", row.Stops)
	}
}

func TestSquadRouteLivePlayersShareTargets(t *testing.T) {
	c := Catalog{Maps: locations(), Guides: []Guide{{ID: "q", Title: "Задание", Maps: []string{"woods", "factory"}, Stops: []QuestStop{
		{Map: "woods", Title: "Предмет", Points: []questPoint{{X: 90, Y: 90}, {X: 21, Y: 22}}, Keys: []string{"Ключ-2"}},
		{Map: "woods", Title: "Без точки"}, {Map: "factory", Title: "Другой рейд"},
	}}}}
	s := State{Raid: Raid{Map: "woods", Active: true, Group: true, Pins: []Pin{
		{Owner: "a", Kind: "loot", Label: "Ящик", X: 40, Y: 50}, {Owner: "b", Kind: "rally", Label: "Сбор", X: 20, Y: 20},
		{Owner: "a", Kind: "enemy", Label: "Враг"}, {Owner: "d", Kind: "quest", Label: "Чужая"},
	}, Exits: []Exit{{Name: "Закрыт", Closed: true}, {Name: "Соло", Kind: "solo"}, {Name: "А", Kind: "un"}, {Name: "Б", Kind: "normal"}, {Name: "В", Kind: "normal"}}}, Players: []Player{
		{ID: "a", Name: "Аня", Joined: true, Status: "alive", Tasks: []string{"q"}, Exits: []string{"Б", "В"}, Needs: []Need{{Item: "Бинт", FIR: true, Count: 3, Found: 2}}},
		{ID: "b", Name: "Ира", Joined: true, Status: "alive", Tasks: []string{"q"}, KeyList: []string{"ключ 2"}, Hostile: true, Exits: []string{"Б", "В"}, Needs: []Need{{Item: "Бинт", FIR: true, Count: 2}, {Item: "Готово", Count: 1, Found: 1}}},
		{ID: "d", Name: "Дэн", Joined: true, Status: "dead", KeyList: []string{"Ключ-2"}, Goal: "Чужая"},
		{ID: "o", Name: "Лев", Joined: true, Status: "out", Tasks: []string{"q"}},
	}}
	s.brief(c)
	got := squadRoute(s, c)
	var titles []string
	for _, stop := range got {
		titles = append(titles, stop.Title)
	}
	if !slices.Equal(titles, []string{"Сбор", "Предмет", "Ящик", "Без точки", "Бинт · FIR", "Б", "В"}) || got[6].Kind != "backup" {
		t.Fatalf("wrong visit order or passengers: %+v", got)
	}
	if got[1].X != 21 || got[1].Y != 22 || !got[1].HasPos || !strings.Contains(got[1].Detail, "Аня, Ира") || !strings.Contains(got[1].Detail, "Ключ-2 — Ира") || strings.Contains(got[1].Detail, "Дэн") || strings.Contains(got[1].Detail, "Лев") {
		t.Fatalf("wrong point or key holder: %+v", got[1])
	}
	if got[3].HasPos || got[4].HasPos || got[4].Detail != "Аня ×1, Ира ×2" {
		t.Fatalf("wrong unlocated objectives: %+v", got[3:5])
	}
}

func TestSquadRouteClosedQuestExit(t *testing.T) {
	c := Catalog{Maps: locations(), Guides: []Guide{{ID: "q", Title: "По коням", Map: "ground-zero", Stops: []QuestStop{{
		Map: "ground-zero", Title: "Выйти на машине", Extract: true, ExitName: "Кордон", Points: []questPoint{{X: 77.16, Y: 48.96}},
	}}}}}
	s := State{Raid: Raid{Map: "ground-zero", Active: true, Exits: []Exit{{Name: "Кордон", Kind: "car", Closed: true}}},
		Players: []Player{{ID: "a", Name: "Я", Joined: true, Status: "alive", Tasks: []string{"q"}}}}
	s.brief(c)
	got := squadRoute(s, c)
	if len(got) != 1 || got[0].HasPos || !strings.Contains(got[0].Detail, "недоступен") {
		t.Fatalf("quest drew a leg to a blocked exit: %+v", got)
	}
}

func TestSquadRouteUncalibratedAndNoCommonExit(t *testing.T) {
	c := Catalog{Maps: locations(), Guides: []Guide{{ID: "q", Title: "Цель", Map: "end-of-the-line", Keys: []string{"Ключ"}}}}
	s := State{Raid: Raid{Map: "end-of-the-line", Active: true, Exits: []Exit{{Name: "Нет", Closed: true}, {Name: "Проверить", X: 20, Y: 30, HasPos: true}}},
		Players: []Player{{ID: "a", Name: "Я", Joined: true, Status: "alive", Tasks: []string{"q"}}}}
	s.brief(c)
	got := squadRoute(s, c)
	if len(got) != 2 || got[0].HasPos || !strings.Contains(got[0].Detail, "не отмечен") || got[1].HasPos || got[1].Title != "Проверить" || !strings.Contains(got[1].Detail, "Не подтверждён") {
		t.Fatalf("unsupported calibration or exit marked confirmed: %+v", got)
	}
	s.Players[0].Status = "out"
	s.brief(c)
	if got := squadRoute(s, c); len(got) != 0 {
		t.Fatalf("nobody left: %+v", got)
	}
}
