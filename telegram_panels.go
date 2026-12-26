package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type tgWebApp struct {
	URL string `json:"url"`
}

type tgButton struct {
	Text   string    `json:"text"`
	Data   string    `json:"callback_data,omitempty"`
	URL    string    `json:"url,omitempty"`
	WebApp *tgWebApp `json:"web_app,omitempty"`
	Copy   *tgCopy   `json:"copy_text,omitempty"`
}

type tgCopy struct {
	Text string `json:"text"`
}

type tgPanel struct {
	text      string
	parseMode string
	protect   bool
	rows      [][]tgButton
}

func tgText(s string) tgPanel { return tgPanel{text: s} }

// Plain text only, lengths bounded in UTF-16 units (including non-BMP names).
func tgClip(s string, limit int) string {
	units := 0
	for i, r := range s {
		units++
		if r > 0xffff {
			units++
		}
		if units > limit || (units == limit && i+utf8.RuneLen(r) < len(s)) {
			return s[:i] + "…"
		}
	}
	return s
}

func (p tgPanel) params(chat int64) tgParams {
	text := p.text
	if p.parseMode == "" {
		text = tgClip(text, 4096)
	}
	args := tgParams{"chat_id": chat, "text": text, "link_preview_options": tgParams{"is_disabled": true}}
	if p.parseMode != "" {
		args["parse_mode"] = p.parseMode
	}
	if len(p.rows) > 0 {
		args["reply_markup"] = tgParams{"inline_keyboard": p.rows}
	}
	return args
}

func (b *tgBot) send(ctx context.Context, chat int64, panel tgPanel) (int, tgResult) {
	args := panel.params(chat)
	if panel.protect {
		args["protect_content"] = true
	}
	var msg tgMessage
	res := b.call(ctx, "sendMessage", args, &msg)
	return msg.ID, res
}

func (b *tgBot) edit(ctx context.Context, chat int64, msg int, panel tgPanel) tgResult {
	args := panel.params(chat)
	args["message_id"] = msg
	return b.call(ctx, "editMessageText", args, nil)
}

// Raid numbers start at one again after a wipe.
func tgRaidRef(s State) string {
	return strconv.FormatInt(int64(s.SeasonID), 36) + "." + strconv.FormatInt(int64(s.Raid.Number), 36)
}

func tgStrictOp(op string) bool {
	switch op {
	case "reset", "choose", "recmap", "wipec":
		return true
	}
	return false
}

// Personal deltas carry the original revision for the server's per-player
// check; unrelated changes by a teammate don't invalidate these buttons.
func tgVersionedOp(op string) bool {
	switch op {
	case "take", "discard", "settleS", "settleD", "undo":
		return true
	}
	return tgStrictOp(op)
}

func (p *tgPanel) row(s State, labelsAndOps ...string) {
	raidPart := tgRaidRef(s)
	row := make([]tgButton, 0, len(labelsAndOps)/2)
	for i := 0; i < len(labelsAndOps); i += 2 {
		payload := labelsAndOps[i+1]
		op, _ := tgSplit(payload)
		rev := "-"
		if tgVersionedOp(op) {
			rev = strconv.FormatInt(s.Revision, 36)
		}
		row = append(row, tgButton{Text: tgClip(labelsAndOps[i], 56), Data: raidPart + ":" + rev + ":" + payload})
	}
	p.rows = append(p.rows, row)
}

func (p *tgPanel) home(s State) {
	p.row(s, "К рейду", "raid", "Мои цели", "me", "План", "plan")
}

func tgPlayer(s State) Player {
	if p := player(s, s.Me); p != nil {
		return *p
	}
	return Player{}
}

func tgPlayerKeys(p Player) []string {
	if len(p.KeyList) > 0 {
		return p.KeyList
	}
	if strings.TrimSpace(p.Keys) != "" {
		return splitKeyString(p.Keys)
	}
	return nil
}

func tgQuestBundle(g Guide) ([]GuideNeed, []string) {
	needs, keys := g.Needs, g.Keys
	if len(needs) == 0 && len(keys) == 0 {
		needs, keys = lookupTaskDetails(g.ID)
	}
	return needs, keys
}

func tgSuggestedKeys(s State, c Catalog) []string {
	v := tgPlayer(s)
	owned := map[string]bool{}
	for _, k := range tgPlayerKeys(v) {
		owned[norm(k)] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, qid := range v.Tasks {
		g := c.guide(qid)
		if g == nil {
			continue
		}
		_, keys := tgQuestBundle(*g)
		for _, raw := range keys {
			k := clean(raw)
			nk := norm(k)
			if k == "" || nk == "" || owned[nk] || seen[nk] {
				continue
			}
			seen[nk] = true
			out = append(out, k)
		}
	}
	return out
}

func tgStatus(p Player, active bool) string {
	if !p.Joined {
		return "пропускает"
	}
	if !active {
		if p.Ready {
			return "готов"
		}
		return "идёт"
	}
	switch p.Status {
	case "dead":
		return "погиб"
	case "out":
		return "вышел"
	case "run":
		return "пробежка"
	}
	if p.Hostile {
		return "жив, ООН враждебна"
	}
	return "жив"
}

func tgMapName(c Catalog, id string) string {
	if m := c.location(id); m != nil {
		return m.Name
	}
	return id
}

func tgGuideName(c Catalog, id string) string {
	if g := c.guide(id); g != nil {
		return g.Title
	}
	return id
}

const tgExitHelp = "/exit add Название — впиши название из игры. Для особых выходов укажи тип перед названием: car (машина), un (ООН), solo (соло)."

func tgExitRef(r Raid, e Exit) string {
	return tgRef(r.Map + ":" + norm(e.Name))
}

func tgExitLine(e Exit) string {
	verdict := "проверить"
	switch e.Verdict {
	case "yes":
		verdict = "по отметкам подходит"
	case "no":
		verdict = "не подходит"
	}
	name := e.Name
	if e.RequiresUN {
		name += " (нужен нейтралитет ООН)"
	}
	return name + " — " + verdict + ". " + e.Reason
}

func (b *tgBot) raidPanel(s State, group bool) tgPanel {
	c := b.h.Catalog()
	phase := "сбор"
	if s.Raid.Active {
		phase = "соло"
		if s.Raid.Group {
			phase = "группой"
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "UNTAR · №%d · %s · %s\n", s.Raid.Number, tgMapName(c, s.Raid.Map), phase)
	if len(s.Plan) > 0 {
		text.WriteString("\n" + s.Plan[0] + "\n")
		if s.Raid.Active && len(s.Plan) > 1 && strings.HasPrefix(s.Plan[1], "План Б:") {
			text.WriteString(s.Plan[1] + "\n")
		}
	}
	joined, alive := 0, 0
	for _, v := range s.Players {
		if !v.Joined {
			continue
		}
		joined++
		if v.Status == "alive" {
			alive++
		}
		badge := ""
		if v.RadioOnline {
			badge = " 📡"
		}
		fmt.Fprintf(&text, "\n%s%s — %s", v.Name, badge, tgStatus(v, s.Raid.Active))
		if v.Goal != "" {
			text.WriteString(" · " + tgClip(v.Goal, 100))
		}
		if v.Keys != "" {
			text.WriteString(" · ключи: " + tgClip(v.Keys, 70))
		}
		for i, id := range v.Tasks {
			if i == 2 {
				fmt.Fprintf(&text, " · ещё %d", len(v.Tasks)-i)
				break
			}
			text.WriteString(" · " + tgGuideName(c, id))
		}
	}
	if !s.Raid.Active {
		for _, v := range s.Players {
			if !v.Joined {
				fmt.Fprintf(&text, "\n%s — пропускает", v.Name)
			}
		}
	}
	// A stable bot link keeps private sign-in codes and changing tunnel URLs
	// out of group cards, and also works without an HTTPS Mini App.
	open := tgButton{Text: "Вход в Штаб", URL: "https://t.me/" + b.botUsername() + "?start=web"}
	p := tgPanel{}
	if !group {
		if portal := strings.TrimRight(b.portalURL(), "/"); strings.HasPrefix(portal, "https://") {
			open.Text = "Вход на ПК"
			p.rows = append(p.rows, []tgButton{{Text: "Открыть Штаб", WebApp: &tgWebApp{URL: portal}}, open})
		} else {
			p.rows = append(p.rows, []tgButton{open})
		}
	}
	if !s.Raid.Active {
		p.row(s, "Иду", "join", "Пропускаю", "skip")
		p.row(s, "Готов", "ready", "Не готов", "wait")
		if s.Raid.RecommendedMap != "" && s.Raid.RecommendedMap != s.Raid.Map {
			p.row(s, "🎯 Карта по пересечению: "+tgMapName(c, s.Raid.RecommendedMap), "recmap "+tgRef(s.Raid.RecommendedMap))
		}
		if joined > 0 {
			p.row(s, "Начать рейд", "launch")
		}
		text.WriteString("\n\nВ личке: /goal цель · /keys ключи · /map карта")
	} else {
		if !group && !tgPlayer(s).Joined {
			p.row(s, "Иду", "join")
		}
		p.row(s, "Жив", "alive", "Погиб", "dead", "Вышел", "out", "Пробежка", "run")
		p.row(s, "ООН враждебна", "hostile", "ООН нейтральна", "peace")
		if alive == 0 {
			text.WriteString("\n\nИтоги: проверьте задания и вынос в личке /after. Затем /next.")
		} else if len(s.Raid.Exits) == 0 {
			text.WriteString("\n\nСписка выходов нет. " + tgExitHelp)
		} else {
			text.WriteString("\n\n«Есть» — лично проверил выход и его условия в игре.")
			for i, e := range s.Raid.Exits {
				if i == 8 {
					text.WriteString("\nВсе варианты: /exit")
					break
				}
				text.WriteString("\n" + tgExitLine(e))
			}
			if group {
				// Keep mid-raid group keyboard crisp: <= 5 rows total (2 status/UN rows + <= 3 exit rows).
				const maxGroupExitRows = 3
				exitRows := 0
				// First surface an open car extract with paired "Уехала" button.
				for _, e := range s.Raid.Exits {
					if exitRows >= maxGroupExitRows {
						break
					}
					if !e.Closed && e.Kind == "car" && e.Verdict != "no" {
						ref := tgExitRef(s.Raid, e)
						p.row(s, "✓ "+tgClip(e.Name, 22), "yes "+ref, "🚗 Уехала", "close "+ref)
						exitRows++
					}
				}
				// Then pack other open usable exits 2 per row.
				var pair []string
				for _, e := range s.Raid.Exits {
					if exitRows >= maxGroupExitRows {
						break
					}
					if e.Closed || e.Kind == "car" || e.Verdict == "no" {
						continue
					}
					ref := tgExitRef(s.Raid, e)
					pair = append(pair, "✓ "+tgClip(e.Name, 24), "yes "+ref)
					if len(pair) == 4 {
						p.row(s, pair...)
						pair = pair[:0]
						exitRows++
					}
				}
				if len(pair) > 0 && exitRows < maxGroupExitRows {
					p.row(s, pair...)
				}
			}
			text.WriteString("\n/exit — сверить, снять отметку, закрыть или добавить")
		}
		if !group {
			p.row(s, "Выходы", "exit", "Итоги", "after", "Новый сбор", "next")
		}
	}
	if group {
		// Keep the group keyboard compact alongside readiness / hostility.
		p.rows[1] = append(p.rows[1], open)
		text.WriteString("\n\n/search · /status · /cultist · /plan · /loot · /undo · /help\nЛичные кнопки: /raid в личке с ботом.")
	} else {
		me := tgPlayer(s)
		fmt.Fprintf(&text, "\n\nТы: %s — %s", me.Name, tgStatus(me, s.Raid.Active))
		p.row(s, "Мои цели", "me", "Задания", "quest", "Нужно", "need")
		p.row(s, "🔑 Ключи", "keys", "🎛️ Перки", "mods", "Карта", "map")
		p.row(s, "План", "plan", "Лут отряда", "loot", "Отмена", "undo")
		if s.Admin {
			p.row(s, "👥 Отряд (AFK)", "squad", "Помощь", "help")
		} else {
			p.row(s, "Помощь", "help")
		}
	}
	p.text = text.String()
	return p
}

func tgPersonal(s State, c Catalog) tgPanel {
	v := tgPlayer(s)
	var t strings.Builder
	fmt.Fprintf(&t, "%s · %s\n/name ник\n\n/goal — цель: %s\n/keys — ключи: %s\nДля ключей: /keys +ключ, /keys -ключ или /keys для кнопок. «-» очищает цель.", v.Name, tgStatus(v, s.Raid.Active), v.Goal, v.Keys)
	if len(v.Modifiers) > 0 {
		fmt.Fprintf(&t, "\nПерки UNTAR: %d (баланс %+d)", len(v.Modifiers), v.ModifierFlags.Points)
	}
	t.WriteString("\n\nВ работе:")
	for _, id := range v.Tasks {
		t.WriteString("\n• " + tgGuideName(c, id))
	}
	if len(v.Tasks) == 0 {
		t.WriteString(" пока нет заданий")
	}
	t.WriteString("\n/quest название — поиск заданий")
	p := tgText(t.String())
	p.row(s, "Задания", "quest", "🔑 Ключи", "keys", "Мой лут", "need")
	p.row(s, "🎛️ Перки", "mods", "Выходы", "exit", "Итоги", "after")
	p.row(s, "К рейду", "raid", "Отмена", "undo me")
	return p
}

func tgPlan(s State) tgPanel {
	text := strings.Join(s.Plan, "\n")
	if text == "" {
		text = "Пока нет плана. Отметьте участников и цели."
	}
	if len(s.Route) > 0 {
		text = tgClip(text, 1300) + "\n\nМаршрут · порядок целей, не тропа"
		for i, stop := range s.Route {
			status := ""
			if stop.Visited {
				status = "Прошли · "
			}
			text += fmt.Sprintf("\n%d. %s%s — %s", i+1, status, stop.Title, tgClip(stop.Detail, 145))
			if len(text) > 5400 {
				text = tgClip(text, 3100) + "\nВесь маршрут — на карте Штаба."
				break
			}
		}
	}
	if s.Season != "" {
		text += "\n\n" + s.Season
	}
	p := tgText(text)
	if n := nextStop(s.Route); n >= 0 && s.Raid.Active && tgPlayer(s).Joined && tgPlayer(s).Status == "alive" {
		p.row(s, fmt.Sprintf("Прошли %d · %s", n+1, tgClip(s.Route[n].Title, 32)), "visit "+s.Route[n].ID)
	}
	p.row(s, "Выходы", "exit", "Карта", "map", "Лут отряда", "loot")
	p.home(s)
	return p
}

const tgPageSize = 5

func tgPage(n, total int) (start, end int) {
	start = min(max(n, 0), max(0, (total-1)/tgPageSize)) * tgPageSize
	return start, min(total, start+tgPageSize)
}

func (p *tgPanel) pages(s State, op string, start, end, total int) {
	page := start / tgPageSize
	var nav []string
	if start > 0 {
		nav = append(nav, "‹ Назад", op+" "+strconv.Itoa(page-1))
	}
	if end < total {
		nav = append(nav, "Дальше ›", op+" "+strconv.Itoa(page+1))
	}
	if len(nav) > 0 {
		p.row(s, nav...)
	}
}

func tgExits(s State, page int) tgPanel {
	p := tgText("Сверь список в игре. «Есть» — твоя отметка; закрытие — для всех.")
	v := tgPlayer(s)
	exits := s.Raid.Exits
	if len(exits) == 0 {
		p.text += "\nСписка выходов пока нет."
	}
	if !v.Joined && !s.Admin {
		p.text += "\nДля правок сначала нажми «Иду» или отправь /join."
		p.row(s, "Иду", "join")
	}
	p.text += "\n" + tgExitHelp
	start, end := tgPage(page, len(exits))
	curPage := strconv.Itoa(start / tgPageSize)
	for i := start; i < end; i++ {
		e := exits[i]
		ref := tgExitRef(s.Raid, e)
		p.text += "\n\n" + tgExitLine(e)
		var confirmed []string
		for _, other := range s.Players {
			if other.Joined && slices.Contains(other.Exits, e.Name) {
				confirmed = append(confirmed, other.Name)
			}
		}
		if len(confirmed) > 0 {
			p.text += "\nЕсть: " + strings.Join(confirmed, ", ")
		}
		var row []string
		canConfirm := !e.Closed && (v.Joined || s.Raid.Active) && (!s.Raid.Active || v.Status == "alive")
		if canConfirm {
			if slices.Contains(v.Exits, e.Name) {
				row = append(row, "Снять: "+e.Name, "no "+ref+" "+curPage)
			} else {
				row = append(row, "Есть: "+e.Name, "yes "+ref+" "+curPage)
			}
		}
		if v.Joined || s.Admin {
			if e.Closed {
				row = append(row, "Открыть: "+e.Name, "open "+ref+" "+curPage)
			} else {
				row = append(row, "Закрыть: "+e.Name, "close "+ref+" "+curPage)
			}
		}
		if len(row) > 0 {
			p.row(s, row...)
		}
	}
	p.pages(s, "exit", start, end, len(exits))
	p.home(s)
	return p
}

func tgNeedLine(n Need) string {
	line := fmt.Sprintf("%s × %d", n.Item, n.Count)
	if n.FIR {
		line += " (FIR)"
	}
	if n.Found != 0 {
		line += fmt.Sprintf(" · в руках %d", n.Found)
	}
	return line
}

func tgLoot(s State, page int) tgPanel {
	p := tgText("Нужно участникам рейда · FIR — «Найдено в рейде». Подобрал ≠ вынес.")
	var lines []string
	for _, v := range s.Players {
		if !v.Joined {
			continue
		}
		for _, n := range v.Needs {
			lines = append(lines, v.Name+": "+tgNeedLine(n))
		}
	}
	if len(lines) == 0 {
		p.text += "\nСписок пуст. Добавить: /need 2 fir Салева"
	}
	start, end := tgPage(page, len(lines))
	for _, line := range lines[start:end] {
		p.text += "\n" + line
	}
	p.pages(s, "loot", start, end, len(lines))
	p.row(s, "Мой список", "need", "Итоги", "after")
	p.home(s)
	return p
}

func tgNeeds(s State, after bool, page int) tgPanel {
	v := tgPlayer(s)
	op := "need"
	start, end := tgPage(page, len(v.Needs))
	curPage := strconv.Itoa(start / tgPageSize)
	p := tgText("Мой список · сколько ещё нужно\n/need 2 fir Салева — с FIR, без fir — любые\n/need 0 Салева — убрать\n/found 1 Салева — сколько в руках сейчас")
	if after {
		op = "after"
		p.text = "Итоги: " + tgStatus(v, s.Raid.Active)
		if len(s.After) > 0 {
			p.text = tgClip(strings.Join(s.After, "\n"), 1800)
		}
		p.text += "\n\nПроверь в схроне FIR и зачёт заданий. «Зачесть всё» спишет найденное из нужного, «Сбросить» — только отметку находки. Частично: /settle 1 Салева"
		if v.ModifierFlags.FIRPouch {
			p.text += "\nEpsilon X: после гибели FIR-отметки останутся на проверку. Зачти только то, что действительно было в подсумке."
		}
		p.row(s, "✅ Вышел — зачесть всё", "settleS "+curPage, "💀 Погиб — сбросить", "settleD "+curPage)
		if s.Raid.Active {
			p.row(s, "Вышел", "afterOut "+curPage, "Погиб", "afterDead "+curPage, "Пробежка", "afterRun "+curPage)
		}
	}
	for i := start; i < end; i++ {
		n := v.Needs[i]
		ref := tgRef(norm(n.Item))
		p.text += "\n\n" + tgNeedLine(n)
		if after && n.Found > 0 {
			p.row(s, fmt.Sprintf("Вынес %d: %s", n.Found, n.Item), "take "+ref+" "+curPage, "Сброс: "+n.Item, "discard "+ref+" "+curPage)
		} else if !after && s.Raid.Active {
			p.row(s, "+1: "+n.Item, "inc "+ref+" "+curPage, "−1: "+n.Item, "dec "+ref+" "+curPage)
		}
	}
	p.pages(s, op, start, end, len(v.Needs))
	p.row(s, "Задания", "quest", "Лут отряда", "loot", "Отменить", "undo "+op+" "+curPage)
	if after {
		p.row(s, "Находки", "need", "Новый сбор", "next")
	} else {
		p.row(s, "Итоги", "after")
	}
	p.home(s)
	return p
}

func tgKeys(s State, c Catalog, page int) tgPanel {
	v := tgPlayer(s)
	keys := tgPlayerKeys(v)
	suggested := tgSuggestedKeys(s, c)
	var t strings.Builder
	t.WriteString("🔑 Моя ключница\n/keys +ключ — добавить · /keys -ключ — убрать · /keys - — очистить всё")
	if len(keys) == 0 {
		t.WriteString("\n\nКлючей пока нет.")
	} else {
		fmt.Fprintf(&t, "\n\nС собой (%d): нажми на ключ, чтобы убрать.", len(keys))
	}
	start, end := tgPage(page, len(keys))
	curPage := strconv.Itoa(start / tgPageSize)
	p := tgPanel{}
	for _, k := range keys[start:end] {
		t.WriteString("\n• " + k)
		p.row(s, "✕ "+tgClip(k, 48), "kdel "+tgRef(norm(k))+" "+curPage)
	}
	p.pages(s, "keys", start, end, len(keys))
	if len(suggested) > 0 {
		t.WriteString("\n\nНужны по активным заданиям (1 клик добавить):")
		limit := min(4, len(suggested))
		for _, k := range suggested[:limit] {
			t.WriteString("\n+ " + k)
			p.row(s, "+ 🔑 "+tgClip(k, 46), "kadd "+tgRef(norm(k))+" "+curPage)
		}
	}
	p.text = t.String()
	p.row(s, "Задания", "quest", "Мои цели", "me")
	p.home(s)
	return p
}

// Stable references keep names and long guide IDs out of the 64-byte payload.
func tgRef(id string) string { return hex.EncodeToString(digest(id)[:8]) }

func tgMaps(s State, c Catalog) tgPanel {
	p := tgText("Карта: " + tgMapName(c, s.Raid.Map))
	if !s.Raid.Active {
		p.text += ". Изменить до старта: /map название"
	}
	if m := c.location(s.Raid.Map); m != nil && m.Image == "" {
		p.text += "\nПроверенной схемы нет. Сверяйте выходы в игре.\n" + tgExitHelp
	} else {
		p.text += "\n/pin 25 50 Сбор — проценты слева и сверху. /unpin код — удалить."
	}
	if !s.Raid.Active && s.Raid.RecommendedMap != "" && s.Raid.RecommendedMap != s.Raid.Map {
		p.row(s, "🎯 Карта по пересечению: "+tgMapName(c, s.Raid.RecommendedMap), "choose "+tgRef(s.Raid.RecommendedMap))
	}
	for _, m := range c.Maps {
		if m.ID == s.Raid.Map && m.URL != "" {
			p.text += "\n" + m.URL
		}
		if !s.Raid.Active {
			p.row(s, m.Name, "choose "+tgRef(m.ID))
		}
	}
	for _, pin := range s.Raid.Pins {
		p.text += fmt.Sprintf("\n%s · %.1f%%, %.1f%% · %s", pin.Label, pin.X, pin.Y, pin.ID)
	}
	p.row(s, "Выходы", "exit")
	p.home(s)
	return p
}

func tgGuidingHand(s State, c Catalog) tgPanel {
	v := tgPlayer(s)
	intro := c.guide("eotl-route")
	p := tgText(intro.Title + "\n\n" + intro.Text + "\n" + intro.URL)
	for _, g := range c.Guides {
		if g.Kind != "quest" || !strings.HasPrefix(g.ID, "eotl-") {
			continue
		}
		label := g.Title
		if slices.Contains(v.Done, g.ID) {
			label = "Сдано · " + label
		} else if slices.Contains(v.Tasks, g.ID) {
			label = "В работе · " + label
		}
		p.row(s, label, "guide "+tgRef(g.ID)+" eotl")
	}
	p.row(s, "Все задания", "quest")
	p.home(s)
	return p
}

func tgQuests(s State, c Catalog, page int, query string) tgPanel {
	v := tgPlayer(s)
	p := tgText("Задания: открой карточку, чтобы взять или отметить сдачу.\n/quest название — искать. Нет задания? /goal текст")
	var list []*Guide
	key := catalogKey(query)
	for i := range c.Guides {
		g := &c.Guides[i]
		if g.Kind != "quest" {
			continue
		}
		if query != "" && (key == "" || !strings.Contains(catalogKey(g.Title+" "+g.Tags+" "+g.ID+" "+g.Trader), key)) {
			continue
		}
		list = append(list, g)
	}
	slices.SortStableFunc(list, func(a, b *Guide) int {
		score := func(g *Guide) int {
			if slices.Contains(v.Tasks, g.ID) {
				return 0
			}
			if slices.Contains(v.Done, g.ID) {
				return 3
			}
			if g.onMap(s.Raid.Map) {
				return 1
			}
			return 2
		}
		return score(a) - score(b)
	})
	start, end := tgPage(page, len(list))
	curPage := strconv.Itoa(start / tgPageSize)
	if len(list) == 0 {
		p.text += "\nСовпадений нет."
	}
	if query != "" && end < len(list) {
		p.text += "\nПервые пять совпадений; уточни запрос."
	}
	for _, g := range list[start:end] {
		ref := tgRef(g.ID)
		taken := slices.Contains(v.Tasks, g.ID)
		done := slices.Contains(v.Done, g.ID)
		label := g.Title
		if taken {
			label = "В работе · " + label
		} else if done {
			label = "Сдано · " + label
		}
		needs, keys := tgQuestBundle(*g)
		if !taken && !done && (len(needs) > 0 || len(keys) > 0) {
			p.row(s, tgClip(label, 34), "guide "+ref+" "+curPage, "📦 +лут/ключи", "bundle "+ref+" "+curPage)
		} else {
			p.row(s, label, "guide "+ref+" "+curPage)
		}
	}
	if query == "" {
		p.pages(s, "quest", start, end, len(list))
		p.row(s, "Конец пути · На поводу", "eotl")
	} else {
		p.row(s, "Все задания", "quest")
	}
	p.home(s)
	return p
}

func tgGuidePanel(s State, g Guide, page int) tgPanel {
	v := tgPlayer(s)
	var t strings.Builder
	t.WriteString(g.Title)
	if g.Trader != "" {
		t.WriteString(" · " + g.Trader)
	}
	if g.MinLevel > 0 {
		fmt.Fprintf(&t, " (от %d ур.)", g.MinLevel)
	}
	if g.Text != "" {
		t.WriteString("\n" + g.Text)
	}
	needs, keys := tgQuestBundle(g)
	if len(needs) > 0 {
		var parts []string
		for _, n := range needs {
			item := fmt.Sprintf("%s ×%d", n.Item, n.Count)
			if n.FIR {
				item += " (FIR)"
			}
			parts = append(parts, item)
		}
		t.WriteString("\nПредметы: " + strings.Join(parts, ", "))
	}
	if len(keys) > 0 {
		t.WriteString("\nКлючи: " + strings.Join(keys, ", "))
	}
	if g.URL != "" {
		t.WriteString("\n" + g.URL)
	}
	p := tgText(t.String())
	ref := tgRef(g.ID)
	pageStr := strconv.Itoa(max(0, page))
	back := "quest " + pageStr
	if page < 0 {
		pageStr, back = "eotl", "eotl"
	}
	hasBundle := len(needs) > 0 || len(keys) > 0
	if slices.Contains(v.Done, g.ID) {
		p.row(s, "Вернуть в работу", "reopen "+ref+" "+pageStr)
	} else if slices.Contains(v.Tasks, g.ID) {
		p.row(s, "Сдал", "done "+ref+" "+pageStr, "Убрать", "drop "+ref+" "+pageStr)
		if hasBundle {
			p.row(s, "📦 Добавить лут/ключи", "bundle "+ref+" "+pageStr)
		}
	} else {
		if hasBundle {
			p.row(s, "Взять задание", "task "+ref+" "+pageStr, "📦 Взять + лут/ключи", "bundle "+ref+" "+pageStr)
		} else {
			p.row(s, "Взять задание", "task "+ref+" "+pageStr)
		}
	}
	p.row(s, "‹ К заданиям", back, "Итоги", "after")
	p.home(s)
	return p
}

// Key squad-affecting Season 2 UNTAR modifiers exposed as 1-tap toggles in /mods.
var tgQuickModIDs = []string{
	"enhanced-secure-container",
	"no-flea-market",
	"peacekeepers-insurance",
	"lockpicker",
	"safecracker",
	"no-scav-runs",
	"broken-secure-container",
}

func tgModsPanel(s State, mods []Modifier, portal string) tgPanel {
	v := tgPlayer(s)
	byID := make(map[string]Modifier, len(mods))
	for _, m := range mods {
		byID[m.ID] = m
	}
	var t strings.Builder
	fmt.Fprintf(&t, "🎛️ Модификаторы UNTAR (Сезон 2)\nБаланс очков: %+d", v.ModifierFlags.Points)
	if v.ModifierFlags.Points < 0 {
		t.WriteString(" ⚠️ (нужен баланс ≥ 0)")
	}
	if len(v.Modifiers) == 0 {
		t.WriteString("\nАктивные перки: пока не выбраны.")
	} else {
		t.WriteString("\nАктивные:")
		for _, id := range v.Modifiers {
			if m, ok := byID[id]; ok {
				fmt.Fprintf(&t, "\n• %s (%+d)", m.Name, m.Points)
			} else {
				t.WriteString("\n• " + id)
			}
		}
	}
	portal = strings.TrimRight(portal, "/")
	if portal != "" {
		t.WriteString("\n\nВсе 56 перков и конструктор билда — в веб-Штабе:\n" + portal)
	}
	p := tgText(t.String())
	for _, id := range tgQuickModIDs {
		m, ok := byID[id]
		if !ok {
			continue
		}
		mark := "⬜ "
		if slices.Contains(v.Modifiers, id) {
			mark = "✅ "
		}
		label := fmt.Sprintf("%s%s (%+d)", mark, tgClip(m.Name, 36), m.Points)
		p.row(s, label, "mtog "+tgRef(id))
	}
	if strings.HasPrefix(portal, "https://") {
		p.rows = append(p.rows, []tgButton{{Text: "📱 Конструктор всех 56 перков", WebApp: &tgWebApp{URL: portal}}})
	}
	p.home(s)
	return p
}

func tgSquadPanel(s State, page int) tgPanel {
	var t strings.Builder
	t.WriteString("👥 Состав отряда")
	if s.Admin {
		t.WriteString(" · AFK-контроль командира\nКоманда: /afk <имя> [dead|out|join]")
	}
	start, end := tgPage(page, len(s.Players))
	curPage := strconv.Itoa(start / tgPageSize)
	p := tgPanel{}
	for _, pl := range s.Players[start:end] {
		badge := ""
		if pl.RadioOnline {
			badge = " 📡"
		}
		fmt.Fprintf(&t, "\n• %s%s — %s", pl.Name, badge, tgStatus(pl, s.Raid.Active))
		if !s.Admin {
			continue
		}
		ref := tgRef(pl.ID)
		if !s.Raid.Active {
			if pl.Joined {
				p.row(s, "🪑 Снять AFK: "+pl.Name, "afk "+ref+" "+curPage)
			} else {
				p.row(s, "➕ В рейд: "+pl.Name, "afkin "+ref+" "+curPage)
			}
		} else {
			if pl.Joined {
				p.row(s, "💀 "+tgClip(pl.Name, 14), "aset "+ref+" dead "+curPage, "✅ Вышел", "aset "+ref+" out "+curPage, "🪑 Снять", "afk "+ref+" "+curPage)
			} else {
				p.row(s, "➕ Вернуть в рейд: "+pl.Name, "afkin "+ref+" "+curPage)
			}
		}
	}
	p.text = t.String()
	p.pages(s, "squad", start, end, len(s.Players))
	p.home(s)
	return p
}

func tgWipePanel(s State) tgPanel {
	season := max(1, s.SeasonID)
	text := fmt.Sprintf(
		"⚠️ Сброс сезона (Сезон #%d → #%d)\n\nБудет сделан бэкап БД и архив сезона. Сбросятся задания, списки лута, ключи, перки UNTAR, правки выходов и счётчик рейдов.\n\nСохранятся: состав отряда, привязки Telegram, веб-сессии и токены радиостанции.",
		season, season+1,
	)
	p := tgText(text)
	p.row(s, fmt.Sprintf("⚠️ Подтвердить вайп сезона #%d", season), "wipec "+strconv.Itoa(season), "Отмена", "raid")
	return p
}

func tgStatusPanel(st StatusInfo, s State, compact bool) tgPanel {
	bsgIcon := "⚪"
	bsgLabel := st.BSGStatus
	switch st.BSGStatus {
	case "online":
		bsgIcon, bsgLabel = "🟢", "онлайн"
	case "updating":
		bsgIcon, bsgLabel = "🟡", "обновление"
	case "unstable":
		bsgIcon, bsgLabel = "🟠", "нестабильно"
	case "offline":
		bsgIcon, bsgLabel = "🔴", "техработы"
	case "", "unknown":
		bsgIcon, bsgLabel = "⚪", "нет данных"
	}
	catMode := "локальный"
	switch st.CatalogMode {
	case "pvp-season":
		catMode = "UNTAR Control"
	case "regular":
		catMode = "Regular PvP"
	}
	catFresh := "не синхронизирован"
	if st.CatalogTime > 0 {
		catFresh = time.Unix(st.CatalogTime, 0).UTC().Format("02.01 15:04 UTC")
	}
	var t strings.Builder
	fmt.Fprintf(&t, "%s BSG: %s", bsgIcon, bsgLabel)
	if st.BSGMessage != "" {
		t.WriteString(" — " + tgClip(st.BSGMessage, 120))
	}
	fmt.Fprintf(&t, "\n📚 База: %s · %d зап. · %s", catMode, st.CatalogRows, catFresh)
	aiLabel := "офлайн"
	if st.AIOnline {
		aiLabel = "онлайн"
	}
	fmt.Fprintf(&t, "\n📡 Радио онлайн: %d · 🤖 ИИ: %s", st.RadioActive, aiLabel)
	if !compact && st.Season != "" {
		t.WriteString("\n" + st.Season)
	}
	p := tgText(t.String())
	if !compact {
		p.home(s)
	}
	return p
}

func tgCultistPanel(info CultistInfo, s State, compact bool) tgPanel {
	var t strings.Builder
	t.WriteString("🔮 Круг культистов (Cultist Circle)\n")
	fmt.Fprintf(&t, "• ≥ %d ₽ базовой цены → 14 ч (ценный лут)\n", info.Threshold350k)
	fmt.Fprintf(&t, "• ≥ %d ₽ базовой цены → 25%% шанс 6 ч (FIR для активных квестов/убежища, 75%% — 14 ч)", info.Threshold400k)
	if len(info.Candidates) > 0 {
		t.WriteString("\n\nТоп-варианты по базовой ценности:")
		limit := min(5, len(info.Candidates))
		if compact {
			limit = min(3, len(info.Candidates))
		}
		for _, c := range info.Candidates[:limit] {
			line := "\n• " + c.Title
			if c.BaseValue > 0 {
				line += fmt.Sprintf(" (~%dk ₽)", c.BaseValue/1000)
			}
			if c.Price != "" {
				line += " · " + c.Price
			}
			t.WriteString(line)
		}
	}
	if !compact && len(info.Notes) > 0 {
		t.WriteString("\n\n" + info.Notes[len(info.Notes)-1])
	}
	p := tgText(t.String())
	if !compact {
		p.home(s)
	}
	return p
}
