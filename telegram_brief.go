package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const eftNewsFeed = "https://store.steampowered.com/feeds/news/app/3932890/?l=russian"

var (
	moscow       = time.FixedZone("МСК", 3*3600)
	steamEFTLink = regexp.MustCompile(`^https://store\.steampowered\.com/news/app/3932890/view/[0-9]+$`)
	steamHTML    = regexp.MustCompile(`<[^>]+>`)
	steamPatch   = regexp.MustCompile(`(?i)(патч|обновлени|исправлени|patch|hotfix|update).*\d+\.\d+`)
)

type briefNews struct{ patch, patchURL, event, eventURL string }

func parseBriefNews(r io.Reader, now time.Time) (*briefNews, error) {
	var rss struct {
		Items []struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
			Date  string `xml:"pubDate"`
			Body  string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.NewDecoder(io.LimitReader(r, 2<<20)).Decode(&rss); err != nil {
		return nil, err
	}
	n := &briefNews{}
	for _, item := range rss.Items {
		if !steamEFTLink.MatchString(item.Link) {
			continue
		}
		t, err := time.Parse(time.RFC1123Z, item.Date)
		if err != nil || t.After(now) {
			continue
		}
		stamp := t.In(moscow).Format("02.01.06") + " · " + tgClip(clean(item.Title), 85)
		if steamPatch.MatchString(item.Title) {
			if n.patch != "" {
				continue
			}
			content := clean(html.UnescapeString(steamHTML.ReplaceAllString(item.Body, " ")))
			if strings.HasSuffix(item.Link, "/759583093144161401") {
				content = "UNTAR Control. Миротворец торгует за евро. У ООН свои блокпосты и машины: перед выходом проверь нейтралитет."
			}
			n.patch, n.patchURL = stamp+"\n"+tgClip(content, 220), item.Link+"?l=russian"
		} else if n.event == "" && now.Sub(t) < 7*24*time.Hour {
			n.event, n.eventURL = stamp, item.Link+"?l=russian"
			if strings.HasSuffix(item.Link, "/759583093144161428") {
				n.event += "\n27.12 18:00 — 05.01 17:59 МСК. Сезон: привяжи Twitch, смотри EFT 15 минут и сдай «Всё начинается с меня». У Миротворца проверь «Нежелательные элементы»."
			}
		}
	}
	if n.patchURL == "" && n.eventURL == "" {
		return nil, fmt.Errorf("no dated EFT news")
	}
	return n, nil
}

func (b *tgBot) loadBriefNews(ctx context.Context) {
	for ctx.Err() == nil {
		job, cancel := context.WithTimeout(ctx, 12*time.Second)
		req, _ := http.NewRequestWithContext(job, http.MethodGet, eftNewsFeed, nil)
		req.Header.Set("User-Agent", userAgent)
		res, err := b.client.Do(req)
		if err == nil {
			if res.StatusCode == 200 {
				var news *briefNews
				news, err = parseBriefNews(res.Body, time.Now())
				if err == nil {
					b.news.Store(news)
				}
			} else {
				err = fmt.Errorf("Steam HTTP %d", res.StatusCode)
			}
			res.Body.Close()
		}
		cancel()
		delay := 2 * time.Hour
		if err != nil {
			delay = 15 * time.Minute
			if ctx.Err() == nil {
				log.Print("brief: нет свежей ленты Steam, используем последнюю сводку")
			}
		}
		if !tgDelay(ctx, delay) {
			return
		}
	}
}

// Capture only IDs, never the description or objectives. A temporary outage
// must not make every quest look new when the live catalogue returns.
func briefingQuests(c Catalog, me Player, previous []byte) (string, []byte) {
	var old []string
	_ = json.Unmarshal(previous, &old)
	seen := make(map[string]bool, len(old))
	for _, id := range old {
		seen[id] = true
	}
	complete := map[string]bool{}
	for _, id := range me.Done {
		if g := c.guide(id); g != nil {
			complete[norm(g.Title)] = true
		}
	}
	var added, unlocked, ids []string
	for _, g := range c.Guides {
		if g.Kind != "quest" {
			continue
		}
		ids = append(ids, g.ID)
		if slices.Contains(me.Done, g.ID) || slices.Contains(me.Tasks, g.ID) {
			continue
		}
		if len(old) > 0 && !seen[g.ID] {
			added = append(added, g.Title)
		} else if len(g.Prerequisites) > 0 && !slices.ContainsFunc(g.Prerequisites, func(pre string) bool { return !complete[norm(pre)] }) {
			unlocked = append(unlocked, g.Title)
		}
	}
	if len(ids) == 0 || len(ids) < len(old)/2 {
		return "Каталог обновляется. Повтори /brief позже.", previous
	}
	buf, _ := json.Marshal(ids)
	var lines []string
	if len(added) > 0 {
		lines = append(lines, fmt.Sprintf("В справочнике +%d: %s", len(added), strings.Join(added[:min(3, len(added))], ", ")))
	}
	if len(unlocked) > 0 {
		lines = append(lines, "Проверь у торговцев: "+strings.Join(unlocked[:min(3, len(unlocked))], ", "))
	}
	if len(lines) == 0 {
		if len(old) == 0 {
			lines = append(lines, fmt.Sprintf("В базе %d заданий. Со следующей сводки покажу новые.", len(ids)))
		} else {
			lines = append(lines, "С прошлой сводки новых заданий в базе нет.")
		}
	}
	return strings.Join(lines, "\n"), buf
}

func (b *tgBot) briefPanel(v State, slot string, previous []byte) (tgPanel, []byte) {
	c, me := b.h.Catalog(), tgPlayer(v)
	area := v.Raid.Map
	if !v.Raid.Active && v.Raid.RecommendedMap != "" {
		area = v.Raid.RecommendedMap
	}
	p := tgText("СБОР · " + tgMapName(c, area))
	if len(v.Plan) > 0 {
		p.text += "\n" + tgClip(v.Plan[0], 185)
	}
	if area == v.Raid.Map {
		shown := 0
		for i, stop := range v.Route {
			if stop.Visited {
				continue
			}
			p.text += fmt.Sprintf("\n%d. %s · %s", i+1, stop.Title, tgClip(stop.Detail, 105))
			shown++
			if shown == 3 {
				break
			}
		}
	} else {
		for _, mate := range v.Players {
			if !mate.Joined {
				continue
			}
			for _, qid := range mate.Tasks {
				if g := c.guide(qid); g != nil && g.onMap(area) {
					p.text += "\n" + mate.Name + ": " + g.Title
					break
				}
			}
		}
	}
	tasks, current := briefingQuests(c, me, previous)
	p.text = tgClip(p.text, 850) + "\n\nЗАДАНИЯ\n" + tgClip(tasks, 385)
	f := armFilter{Map: area, Budget: 250000, Level: 2, Task: "quest", Style: "flex"}
	p.text += "\n\nКОМПЛЕКТЫ · ЛЛ2 · до 250 000 ₽"
	if h, ok := b.h.(tgArsenalHub); ok {
		r, err := h.arsenal(v.Me, f)
		if err != nil || len(r.Kits) == 0 {
			p.text += "\nВ этом бюджете нет подтверждённого комплекта. Проверь /arsenal."
		} else {
			if r.Notice != "" {
				p.text += "\n" + tgClip(r.Notice, 200)
			}
			for _, k := range r.Kits[:min(2, len(r.Kits))] {
				p.text += "\n" + tgArmTitle(&k.Gun) + " · " + tgArmRub(k.Total)
			}
			p.rows = append(p.rows, []tgButton{tgArmQuery{f: r.Filter, target: "list"}.button("Комплекты и покупки")})
		}
	}
	p.text += "\n\nНОВОСТИ BSG"
	var links []tgButton
	if n := b.news.Load(); n != nil {
		if n.patch != "" {
			p.text += "\n" + n.patch
			links = append(links, tgButton{Text: "Патчноут", URL: n.patchURL})
		}
		if n.event != "" {
			p.text += "\n" + n.event
			links = append(links, tgButton{Text: "Объявление", URL: n.eventURL})
		}
	} else {
		p.text += "\nЛента недоступна. Последние новости — в Steam."
		links = append(links, tgButton{Text: "Новости игры", URL: "https://store.steampowered.com/news/app/3932890/?l=russian"})
	}
	p.rows = append(p.rows, links)
	p.row(v, "Маршрут", "plan", "Цели", "quest", "Итоги", "after")
	p.text += "\n\n" + briefSchedule(slot)
	if slot == "" {
		p.rows = append(p.rows, []tgButton{{Text: "Включить при готовности + итоги", Data: "brief:on"}})
	} else {
		p.rows = append(p.rows, []tgButton{{Text: "Отключить рассылку", Data: "brief:off"}})
	}
	return p, current
}

func briefSchedule(slot string) string {
	switch slot {
	case "":
		return "Рассылка выключена. /brief on — когда отметишь готовность. Для своего времени: /brief 19:00 (МСК)."
	case "on":
		return "Сводка при готовности раз в сутки + итоги рейдов. Другое время: /brief 19:00 (МСК). Отключить: /brief off"
	default:
		return "Сводка в " + slot + " МСК + итоги рейдов. Отключить: /brief off"
	}
}

func briefingReport(v State) string {
	if p := player(v, v.Me); p != nil && p.Debrief != nil && len(v.After) > 0 {
		return fmt.Sprintf("%d:%d:%s", v.SeasonID, p.Debrief.Number, p.Debrief.Outcome)
	}
	return ""
}

func (b *tgBot) briefCommand(ctx context.Context, chat int64, id string, v State, arg string) {
	s, ok := b.h.(*server)
	if !ok {
		b.send(ctx, chat, tgText("Сводка недоступна."))
		return
	}
	slot := strings.ToLower(strings.TrimSpace(arg))
	if slot != "" {
		if slot == "off" {
			slot = ""
		} else if slot != "on" {
			if _, err := time.Parse("15:04", slot); err != nil || len(slot) != 5 {
				b.send(ctx, chat, tgText("/brief — сейчас, /brief on — при готовности, /brief 19:00 — ежедневно по Москве, /brief off — отключить."))
				return
			}
		}
		_, err := s.db.Exec(`INSERT INTO briefing(owner,slot,last_report) VALUES(?,?,?) ON CONFLICT(owner) DO UPDATE SET slot=excluded.slot,last_report=excluded.last_report`, id, slot, briefingReport(v))
		if err != nil {
			b.send(ctx, chat, tgText(errStorage.Error()))
			return
		}
		b.send(ctx, chat, tgText(briefSchedule(slot)))
		return
	}
	var prev []byte
	if err := s.db.QueryRow("SELECT slot,quests FROM briefing WHERE owner=?", id).Scan(&slot, &prev); err != nil && err != sql.ErrNoRows {
		b.send(ctx, chat, tgText(errStorage.Error()))
		return
	}
	p, current := b.briefPanel(v, slot, prev)
	if _, res := b.send(ctx, chat, p); res.OK {
		if _, err := s.db.Exec(`INSERT INTO briefing(owner,quests) VALUES(?,?) ON CONFLICT(owner) DO UPDATE SET quests=excluded.quests`, id, current); err != nil {
			log.Print("brief: не удалось сохранить список задач")
		}
	}
}

func (b *tgBot) dispatchBriefings(ctx context.Context, s *server) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	changed := s.Updates()
	for {
		s.mu.RLock()
		revision := s.state.Revision
		s.mu.RUnlock()
		b.deliverBriefings(ctx, s, time.Now())
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-changed:
				changed = s.Updates()
				s.mu.RLock()
				current := s.state.Revision
				s.mu.RUnlock()
				if current == revision {
					continue
				}
			}
			break
		}
	}
}

func (b *tgBot) deliverBriefings(ctx context.Context, s *server, now time.Time) {
	type recipient struct {
		id, slot, day, report string
		chat                  int64
	}
	rows, err := s.db.QueryContext(ctx, `SELECT owner,slot,last_day,last_report,telegram FROM briefing JOIN member ON owner=id WHERE slot<>'' AND telegram>0`)
	if err != nil {
		return
	}
	var dest []recipient
	for rows.Next() {
		var r recipient
		if rows.Scan(&r.id, &r.slot, &r.day, &r.report, &r.chat) == nil {
			dest = append(dest, r)
		}
	}
	rows.Close() // SQLite uses one connection; never hold it through a network call.
	now = now.In(moscow)
	day, clock := now.Format("2006-01-02"), now.Format("15:04")
	for _, r := range dest {
		v := s.View(r.id)
		me := player(v, r.id)
		if me == nil || ctx.Err() != nil {
			continue
		}
		send := func(p tgPanel) bool {
			_, res := b.send(ctx, r.chat, p)
			if res.Code == http.StatusForbidden {
				s.db.ExecContext(ctx, "UPDATE briefing SET slot='' WHERE owner=? AND slot=?", r.id, r.slot)
			}
			return res.OK
		}
		if report := briefingReport(v); report != "" && report != r.report {
			p := tgText(tgClip(strings.Join(v.After, "\n"), 2400))
			p.row(v, "Сверить находки", "after", "План", "plan")
			if !send(p) {
				continue
			}
			s.db.ExecContext(ctx, "UPDATE briefing SET last_report=? WHERE owner=? AND slot=?", report, r.id, r.slot)
		}
		if day == r.day || !(r.slot == clock || r.slot == "on" && !v.Raid.Active && me.Joined && me.Ready) {
			continue
		}
		var prev []byte
		if s.db.QueryRowContext(ctx, "SELECT quests FROM briefing WHERE owner=? AND slot=?", r.id, r.slot).Scan(&prev) != nil {
			continue
		}
		p, current := b.briefPanel(v, r.slot, prev)
		if send(p) {
			s.db.ExecContext(ctx, "UPDATE briefing SET last_day=?,quests=? WHERE owner=? AND slot=?", day, current, r.id, r.slot)
		}
	}
}
