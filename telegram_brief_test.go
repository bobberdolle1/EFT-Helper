package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBriefNewsSourceAndQuestChanges(t *testing.T) {
	rss := `<rss><channel><item><title>Патч 8.0</title><link>https://unrelated.example/view/11</link><pubDate>Sat, 26 Dec 2026 18:51:00 +0000</pubDate></item>
	<item><title>Событие</title><link>https://store.steampowered.com/news/app/3932890/view/22</link><pubDate>Sat, 26 Dec 2026 18:51:00 +0000</pubDate></item>
	<item><title>Обновление 1.4.1</title><link>https://store.steampowered.com/news/app/3932890/view/23</link><description>&lt;p&gt;Открыт выход&lt;/p&gt;</description><pubDate>Sat, 26 Dec 2026 14:55:00 +0000</pubDate></item></channel></rss>`
	news, err := parseBriefNews(strings.NewReader(rss), time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC))
	if err != nil || !strings.Contains(news.patch, "Открыт выход") || strings.Contains(news.patch, "<p>") || !strings.Contains(news.event, "Событие") || !strings.HasSuffix(news.patchURL, "/23?l=russian") {
		t.Fatalf("unexpected news: %+v %v", news, err)
	}
	c := Catalog{Guides: []Guide{{ID: "first", Kind: "quest", Title: "Начало"}, {ID: "second", Kind: "quest", Title: "Дальше", Prerequisites: []string{"Начало"}}}}
	_, prev := briefingQuests(c, Player{}, nil)
	c.Guides = append(c.Guides, Guide{ID: "third", Kind: "quest", Title: "Новое задание"})
	result, current := briefingQuests(c, Player{Done: []string{"first"}}, prev)
	if !strings.Contains(result, "+1: Новое задание") || !strings.Contains(result, "Проверь у торговцев: Дальше") {
		t.Fatal(result)
	}
	_, kept := briefingQuests(Catalog{}, Player{}, current)
	if again, _ := briefingQuests(c, Player{}, kept); strings.Contains(again, "Новое задание") {
		t.Fatal("outage reannounced old quest")
	}
}

func TestBriefDeliveryAndPrivateDebrief(t *testing.T) {
	s, a, _ := squad(t)
	api := newFakeTelegramAPI(t, "test_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	ctx := context.Background()
	cmd := func(text string) { b.handle(ctx, dmMessageUpdate(99, "Ветер", text)) }
	base := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC) // 19:00 MSK
	cmd("/brief 19:00")
	cmd("/brief 29:99")
	api.reset()
	b.deliverBriefings(ctx, s, base.Add(-time.Minute))
	if len(api.allCalls("sendMessage")) != 0 {
		t.Fatal("sent early")
	}
	b.deliverBriefings(ctx, s, base)
	b.deliverBriefings(ctx, s, base.Add(20*time.Second))
	if sent := api.allCalls("sendMessage"); len(sent) != 1 || sent[0].Body["chat_id"] != float64(99) || !strings.Contains(sent[0].Body["text"].(string), "ЗАДАНИЯ") {
		t.Fatalf("daily private delivery: %#v", sent)
	}
	cmd("/brief on")
	api.reset()
	move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "ready", On: true})
	next := base.Add(24 * time.Hour)
	b.deliverBriefings(ctx, s, next)
	b.deliverBriefings(ctx, s, next.Add(time.Minute))
	if len(api.allCalls("sendMessage")) != 1 {
		t.Fatal("repeated first-ready notification")
	}
	move(t, s, a, Action{Kind: "launch"})
	if _, err := s.IngestRadioEvent(a, RadioEvent{Type: "raid_end", Outcome: "dead"}); err != nil {
		t.Fatal(err)
	}
	api.reset()
	b.deliverBriefings(ctx, s, next.Add(2*time.Minute))
	b.deliverBriefings(ctx, s, next.Add(3*time.Minute))
	if sent := api.allCalls("sendMessage"); len(sent) != 1 || sent[0].Body["chat_id"] != float64(99) || len(s.View(a).After) == 0 || !strings.Contains(sent[0].Body["text"].(string), s.View(a).After[0]) {
		t.Fatalf("personal outcome: %+v", sent)
	}
	cmd("/brief off")
	api.reset()
	move(t, s, a, Action{Kind: "status", Value: "out"})
	b.deliverBriefings(ctx, s, next.Add(24*time.Hour))
	if len(api.allCalls("sendMessage")) != 0 {
		t.Fatal("unsubscribe did not take effect")
	}
}
