package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUNTARPriceRollover(t *testing.T) {
	s, lead, _ := squad(t)
	now := time.Now().UTC()
	season := catalogSeason{ID: "current", Name: "UNTAR", Start: now.Add(-time.Hour).UnixMilli()}
	catalog := func(low int) *catalogSnapshot {
		snap := &catalogSnapshot{catalogHeader: catalogHeader{Fetched: now, Season: season, HasArmory: true}}
		for i := range 60 {
			price := 26638
			if i < low {
				price = 265
			}
			id := fmt.Sprintf("ammo%d", i)
			it := &armItem{ID: id, Name: id, UpdatedAt: now.Unix(),
				Properties: armProps{PropertiesType: "ItemPropertiesAmmo", Damage: 45, Caliber: "Caliber9x18PMM"},
				Offers:     []armOffer{{armQuote: armQuote{Level: 1, Price: price, Unit: price, Currency: "RUB"}}}}
			snap.rows = append(snap.rows, catalogEntry{Hit: Hit{Title: id, URL: "https://tarkov.dev/item/" + id}, ItemID: id, Names: catalogNames(id),
				BasePrice: 23043, Equipment: it, Updated: now.Unix(), Prices: fmt.Sprintf("%d RUB", price)})
		}
		return snap
	}
	// Loading a cache from the previous release must not bypass screening.
	if err := s.idx.save(catalog(59)); err != nil {
		t.Fatal(err)
	}
	s.idx = loadIndex(filepath.Dir(s.idx.path))
	regular := catalog(0)
	regular.Season = catalogSeason{}
	regular.rows[0].Equipment.Flea, regular.rows[0].Equipment.Scan = 1200, now.Unix()
	s.idx.regular.Store(newArmShelf(regular))
	if hits := s.idx.Search("ammo0"); len(hits) == 0 || !strings.Contains(hits[0].Text, "UNTAR") || strings.Contains(hits[0].Text, "265 RUB") {
		t.Fatalf("bad seasonal offer in search: %+v", hits)
	}
	for _, mode := range []string{"", "untar", "regular"} {
		r, err := s.arsenal(lead, armFilter{Mode: mode, Flea: true})
		if err != nil || len(r.Ammo) == 0 || r.Filter.Mode != mode || r.Mode != "regular" {
			t.Fatalf("lost selected economy %q: %v", mode, err)
		}
		if mode == "regular" {
			if !r.Filter.Flea || r.Ammo[0].Unit != 1200 {
				t.Fatal("regular flea lost")
			}
		} else if r.Filter.Flea || !r.NoFlea || r.Ammo[0].Unit != 26638 || !strings.Contains(r.Notice, "занижены") {
			t.Fatal("preview silently mixed markets", r.Notice, r.Ammo[0])
		}
	}
	recovered := catalog(1)
	recovered.indexTasks()
	s.idx.current.Store(recovered)
	r, err := s.arsenal(lead, armFilter{Flea: true})
	if err != nil || r.Mode != "untar" || !r.NoFlea || len(r.Ammo) == 0 || r.Ammo[0].Unit != 265 || r.Ammo[0].Caliber != "9×18 ПММ" {
		t.Fatalf("isolated bargain lost or unobserved market offered after recovery: %s %v", r.Notice, err)
	}
}

func TestUNTARExitUpdateAndBackup(t *testing.T) {
	for _, id := range []string{"customs", "interchange"} {
		t.Run(id, func(t *testing.T) {
			s, lead, _ := squad(t)
			move(t, s, lead, Action{Kind: "map", Value: id})
			move(t, s, lead, Action{Kind: "join", On: true})
			before := move(t, s, lead, Action{Kind: "launch"})
			idx := slices.IndexFunc(before.Raid.Exits, func(e Exit) bool { return e.Kind == "car" })
			car := before.Raid.Exits[idx].Name
			move(t, s, lead, Action{Kind: "confirm", Value: car, On: true})
			now := time.Now()
			s.idx.current.Store(&catalogSnapshot{catalogHeader: catalogHeader{Fetched: now, Season: catalogSeason{ID: "s2", Name: "UNTAR Control", Start: now.Add(-time.Hour).UnixMilli()},
				MapExtracts: map[string][]catalogMapExtract{id: {{Name: "Блокпост ООН"}}}}})
			if err := s.reloadTasks(); err != nil {
				t.Fatal(err)
			}
			v := s.View(lead)
			if !v.Raid.Active || v.Raid.Number != before.Raid.Number || len(player(v, lead).Exits) != 0 || len(v.Raid.Exits) != len(before.Raid.Exits) {
				t.Fatal("refresh reset raid, duplicated exit or retained confirmation under different conditions")
			}
			move(t, s, lead, Action{Kind: "confirm", Value: car, On: true})
			v = move(t, s, lead, Action{Kind: "confirm", Value: "Блокпост ООН", On: true})
			if !strings.Contains(strings.Join(v.Plan, " "), "Оба выхода зависят от ООН") {
				t.Fatal(v.Plan)
			}
			v = move(t, s, lead, Action{Kind: "hostile", On: true})
			for _, e := range v.Raid.Exits {
				if (e.Name == car || e.Name == "Блокпост ООН") && (e.Verdict != "no" || !e.HasPos) {
					t.Fatalf("unsafe exit: %+v", e)
				}
			}
			if result, _ := verdict(v.Raid.Exits[idx], true, true, []Player{{Exits: []string{car}}}); result != "yes" {
				t.Fatal("survivor still blocked")
			}
		})
	}
}

func TestUNTARHandInQuestion(t *testing.T) {
	s, lead, _ := squad(t)
	answer, err := s.Ask(t.Context(), lead, "Сколько аптечек Salewa сдать по «Дефициту»?")
	if err != nil || !strings.Contains(answer, "Salewa ×3 ·") || !strings.Contains(answer, "FIR") || !strings.Contains(answer, "https://") {
		t.Fatal(answer, err)
	}
	for _, q := range []string{"Сколько опыта дадут, если сдать Дефицит?", "Что сдать по Дефициту и по заданию Спасение крота?", "Сколько мне осталось сдать по Дефициту?"} {
		if a := s.handInAnswer(q); a != "" {
			t.Errorf("wrong intent %q: %s", q, a)
		}
	}
}

func TestUNTARQuestRoute(t *testing.T) {
	s, lead, buddy := squad(t)
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	b.handle(t.Context(), dmMessageUpdate(99, "Ветер", "/eotl"))
	button := func(method, label string) string {
		t.Helper()
		msg := api.lastCall(method)
		if msg != nil {
			for _, row := range extractInlineKeyboard(t, msg.Body) {
				for _, btn := range row {
					if strings.Contains(btn["text"].(string), label) {
						return btn["callback_data"].(string)
					}
				}
			}
		}
		t.Fatalf("no %s button %s", method, label)
		return ""
	}
	b.handle(t.Context(), dmCallbackUpdate(99, "Ветер", 23, button("sendMessage", "The Mark")))
	b.handle(t.Context(), dmCallbackUpdate(99, "Ветер", 23, button("editMessageText", "Взять + лут")))
	button("editMessageText", "В работе · The Mark")
	button("editMessageText", "Master of The Dark")
	if len(player(s.View(lead), lead).Needs) != 3 {
		t.Fatal("barter list not added")
	}
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, buddy, Action{Kind: "join", On: true})
	v := move(t, s, buddy, Action{Kind: "task", Value: "eotl-master-of-the-dark", On: true})
	if v.Raid.RecommendedMap != "lighthouse" {
		t.Fatalf("lost shared map: %v", v.Plan)
	}
	b.handle(t.Context(), dmMessageUpdate(99, "Ветер", "/untar"))
	if msg := api.lastCall("sendMessage"); msg == nil || !strings.Contains(msg.Body["text"].(string), "спецслот") {
		t.Fatal("missing radio instructions")
	}
}
