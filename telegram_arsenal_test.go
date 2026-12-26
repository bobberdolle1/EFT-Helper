package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestTelegramArsenalPrivateMapPicker(t *testing.T) {
	s, lead, _ := squad(t)
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	b.Group, b.Card = -100500, 200
	ctx := context.Background()
	f := armFilter{Map: "streets-of-tarkov", Budget: 180000, Level: 3, Flea: true, Task: "loot", Style: "range", Mode: "untar"}
	data := (tgArmQuery{f: f, target: "maps"}).button("Карта").Data
	b.handle(ctx, groupMessageUpdate(b.Group, 99, "Ветер", "/arsenal 180000 2"))
	if msg := api.lastCall("sendMessage"); msg == nil || !strings.Contains(msg.Body["text"].(string), "личке") || msg.Body["reply_markup"] != nil {
		t.Fatalf("group command must not expose the picker: %+v", msg)
	}
	b.handle(ctx, groupCallbackUpdate(b.Group, 99, "Ветер", b.Card, data))
	if api.lastCall("editMessageText") != nil || api.lastCall("answerCallbackQuery") == nil {
		t.Fatal("an arsenal button must not edit the group card")
	}
	for _, args := range []string{"-1", "10000001", "999999999999999999999", "180000 5", "180000 0", "180000 2 3"} {
		api.reset()
		b.handle(ctx, dmMessageUpdate(99, "Ветер", "/arsenal "+args))
		if msg := api.lastCall("sendMessage"); msg == nil || !strings.Contains(msg.Body["text"].(string), "/arsenal 180000 2") {
			t.Fatalf("invalid input %q did not show usage: %+v", args, msg)
		}
	}
	api.reset()
	b.handle(ctx, dmCallbackUpdate(99, "Ветер", 22, data[:len(data)-1]))
	if api.lastCall("editMessageText") != nil || api.lastCall("answerCallbackQuery") == nil {
		t.Fatal("broken callback must leave the previous private panel intact")
	}
	move(t, s, lead, Action{Kind: "map", Value: "customs"})
	b.handle(ctx, dmCallbackUpdate(99, "Ветер", 22, data))
	edit := api.lastCall("editMessageText")
	if edit == nil {
		t.Fatal("map picker did not open after the raid map changed")
	}
	for _, row := range extractInlineKeyboard(t, edit.Body) {
		for _, button := range row {
			if strings.HasPrefix(button["text"].(string), "Карта рейда") {
				q, ok := tgParseArsenal(button["callback_data"].(string), s.Catalog())
				f.Map = "customs"
				if !ok || q.f != f || q.target != "list" || s.View(lead).Raid.Map != "customs" {
					t.Fatalf("using the current map changed other filters or squad state: %+v", q)
				}
				return
			}
		}
	}
	t.Fatal("current raid map unavailable in private picker")
}

func TestTelegramArsenalStableShoppingAndShare(t *testing.T) {
	const origin = "https://shtab.example.com"
	c := Catalog{Maps: []Location{{ID: "streets-of-tarkov", Name: "Улицы Таркова"}}}
	f := armFilter{Map: "streets-of-tarkov", Budget: 10000000, Level: 4, Flea: true, Task: "pvp", Style: "push", Mode: "untar"}
	gun := armGun{ID: "0123456789abcdef01234567-balanced", Title: "АК-74", Tier: "balanced", Remove: []string{"Штатный приклад"}, Lines: []armLine{
		{Slot: "Оружие", Name: "АК-74", Count: 1, armQuote: armQuote{Unit: 40000, Vendor: "Прапор", Level: 2}},
	}}
	kit := armKit{Gun: gun, Total: 43000, Gear: []armLine{
		{Slot: "Магазин", Name: "Стальной", Count: 2, armQuote: armQuote{Price: 15, Currency: "USD", Unit: 1500, Vendor: "Миротворец", Level: 2}, Alternatives: []armLine{
			{Name: "Бакелитовый", Count: 2, armQuote: armQuote{Unit: 1200, Vendor: "Барахолка"}},
		}},
	}}
	r := armResult{Filter: f, Mode: "regular", Notice: "Цены UNTAR недоступны", Kits: []armKit{kit, {Gun: armGun{ID: "other", Title: "СКС"}}}}
	p := tgArmResults(State{}, c, r, "list", 0, origin)
	for _, row := range p.rows {
		for _, btn := range row {
			if len(btn.Data) > 64 {
				t.Fatalf("Telegram would reject %q", btn.Data)
			}
		}
	}
	lower, ok := tgParseArsenal(findButtonData(p, "LL1"), c)
	want := f
	want.Level = 1
	if !ok || lower.f != want {
		t.Fatalf("LL change reset another filter: %+v", lower)
	}
	q, ok := tgParseArsenal(findButtonData(p, "1 · Список"), c)
	if !ok || q.f != f {
		t.Fatalf("invalid shopping callback: %+v", q)
	}
	r.Kits[0], r.Kits[1] = r.Kits[1], r.Kits[0]
	p = tgArmResults(State{}, c, r, q.target, q.page, origin)
	for _, want := range []string{r.Notice, "Баланс", "Штатный приклад", "Прапор LL2", "Стальной × 2", "30 USD", "3 000 ₽", "Бакелитовый", "2 400 ₽", "43 000 ₽"} {
		if !strings.Contains(p.text, want) {
			t.Fatalf("missing %q after ranking changed: %s", want, p.text)
		}
	}
	var shared string
	for _, row := range p.rows {
		for _, btn := range row {
			if btn.Text == "Поделиться" {
				u, err := url.Parse(btn.URL)
				if err != nil {
					t.Fatal(err)
				}
				shared = u.Query().Get("url")
			}
		}
	}
	site, query, _ := strings.Cut(shared, "#arsenal?")
	params, err := url.ParseQuery(query)
	if err != nil || strings.TrimRight(site, "/") != origin || params.Get("gun") != gun.ID || params.Get("map") != f.Map ||
		params.Get("mode") != f.Mode || params.Get("flea") != "1" || params.Get("budget") != "10000000" {
		t.Fatalf("shared URL lost the selected preset or filters: %s", shared)
	}
	r.Kits = r.Kits[:1]
	r.NoFlea = true
	p = tgArmResults(State{}, c, r, q.target, q.page, origin)
	if !strings.Contains(p.text, "больше не входит") || !strings.Contains(p.text, "СКС") || findButtonData(p, "Барахолка") != "" {
		t.Fatalf("stale selection or unavailable flea offered: %+v", p)
	}
}

func TestTelegramArsenalLongShoppingList(t *testing.T) {
	c := Catalog{Maps: []Location{{ID: "woods", Name: "Лес"}}}
	f := armFilter{Map: "woods", Level: 1, Style: "flex", Task: "quest"}
	kit := armKit{Gun: armGun{ID: "rifle", Title: "Винтовка"}}
	for i := range 60 {
		kit.Gear = append(kit.Gear, armLine{Slot: "Снаряжение", Name: fmt.Sprintf("№%02d %s", i, strings.Repeat("𐍈", 40)), Count: 1, armQuote: armQuote{Unit: 1000, Vendor: "Барахолка"}})
	}
	r := armResult{Mode: "regular", Filter: f, Kits: []armKit{kit}}
	q := tgArmQuery{f: f, target: tgRef(kit.Gun.ID)}
	var all strings.Builder
	for {
		p := tgArmResults(State{}, c, r, q.target, q.page, "")
		if len(utf16.Encode([]rune(p.text))) > 4096 {
			t.Fatal("Telegram would clip a page of purchases")
		}
		all.WriteString(p.text)
		data := findButtonData(p, "Дальше")
		if data == "" {
			break
		}
		next, ok := tgParseArsenal(data, c)
		if !ok || next.page != q.page+1 || next.f != f || next.target != q.target {
			t.Fatalf("lost shopping selection when paging: %+v", next)
		}
		q = next
	}
	for _, l := range kit.Gear {
		if strings.Count(all.String(), l.Name) != 1 {
			t.Fatalf("lost or duplicated purchase: %s", l.Name)
		}
	}
}
