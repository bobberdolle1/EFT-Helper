package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type tgButton struct {
	Text string  `json:"text"`
	Data string  `json:"callback_data,omitempty"`
	Copy *tgCopy `json:"copy_text,omitempty"`
}

type tgCopy struct {
	Text string `json:"text"`
}

type tgPanel struct {
	text string
	rows [][]tgButton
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
	args := tgParams{"chat_id": chat, "text": tgClip(p.text, 4096), "link_preview_options": tgParams{"is_disabled": true}}
	if len(p.rows) > 0 {
		args["reply_markup"] = tgParams{"inline_keyboard": p.rows}
	}
	return args
}

func (b *tgBot) send(ctx context.Context, chat int64, panel tgPanel) (int, tgResult) {
	args := panel.params(chat)
	args["protect_content"] = true
	var msg tgMessage
	res := b.call(ctx, "sendMessage", args, &msg)
	return msg.ID, res
}

func (b *tgBot) edit(ctx context.Context, chat int64, msg int, panel tgPanel) tgResult {
	args := panel.params(chat)
	args["message_id"] = msg
	return b.call(ctx, "editMessageText", args, nil)
}

func (p *tgPanel) row(s State, labelsAndOps ...string) {
	prefix := strconv.FormatInt(int64(s.Raid.Number), 36) + ":" + strconv.FormatInt(s.Revision, 36) + ":"
	row := make([]tgButton, 0, len(labelsAndOps)/2)
	for i := 0; i < len(labelsAndOps); i += 2 {
		row = append(row, tgButton{Text: tgClip(labelsAndOps[i], 56), Data: prefix + labelsAndOps[i+1]})
	}
	p.rows = append(p.rows, row)
}

func (p *tgPanel) home(s State) {
	p.row(s, "К рейду", "raid", "Мои цели", "me", "План", "plan")
}

func tgPlayer(s State) Player { return *player(s, s.Me) }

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

func tgExitLine(e Exit) string {
	verdict := "проверить"
	switch e.Verdict {
	case "yes":
		verdict = "по отметкам подходит"
	case "no":
		verdict = "не подходит"
	}
	return e.Name + " — " + verdict + ". " + e.Reason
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
		fmt.Fprintf(&text, "\n%s — %s", v.Name, tgStatus(v, s.Raid.Active))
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
	p := tgPanel{}
	if !s.Raid.Active {
		p.row(s, "Иду", "join", "Пропускаю", "skip")
		p.row(s, "Готов", "ready", "Не готов", "wait")
		if joined > 0 {
			p.row(s, "Начать рейд", "launch")
		}
		text.WriteString("\n\nВ личке: /goal цель · /keys ключи · /map карта")
	} else {
		p.row(s, "Жив", "alive", "Погиб", "dead", "Вышел", "out", "Пробежка", "run")
		p.row(s, "ООН враждебна", "hostile", "ООН нейтральна", "peace")
		if alive == 0 {
			text.WriteString("\n\nИтоги: проверьте задания и вынос в личке /after. Затем /next.")
		} else {
			text.WriteString("\n\n«Есть» — лично проверил выход и его условия в игре.")
			for i, e := range s.Raid.Exits {
				if i == 8 {
					text.WriteString("\nВсе варианты: /exit")
					break
				}
				text.WriteString("\n" + tgExitLine(e))
				if group && !e.Closed {
					idx := strconv.Itoa(i)
					if e.Kind == "car" {
						p.row(s, "Есть: "+e.Name, "yes "+idx, "Уехала", "close "+idx)
					} else {
						p.row(s, "Есть: "+e.Name, "yes "+idx)
					}
				}
			}
			text.WriteString("\n/exit — сверить, снять отметку, закрыть или добавить")
		}
		if !group {
			p.row(s, "Выходы", "exit", "Итоги", "after", "Новый сбор", "next")
		}
	}
	if group {
		text.WriteString("\n\n/plan · /loot · /undo · /help\nЛичные кнопки: /raid в личке с ботом.")
	} else {
		me := tgPlayer(s)
		fmt.Fprintf(&text, "\n\nТы: %s — %s", me.Name, tgStatus(me, s.Raid.Active))
		p.row(s, "Мои цели", "me", "Задания", "quest", "Нужно", "need")
		p.row(s, "Карта", "map", "План", "plan", "Лут отряда", "loot")
		p.row(s, "Отменить моё действие", "undo", "Помощь", "help")
	}
	p.text = text.String()
	return p
}

func tgPersonal(s State, c Catalog) tgPanel {
	v := tgPlayer(s)
	var t strings.Builder
	fmt.Fprintf(&t, "%s · %s\n/name ник\n\n/goal — цель: %s\n/keys — ключи: %s\nНапиши команду с текстом. Чтобы очистить, укажи -", v.Name, tgStatus(v, s.Raid.Active), v.Goal, v.Keys)
	t.WriteString("\n\nВ работе:")
	for _, id := range v.Tasks {
		t.WriteString("\n• " + tgGuideName(c, id))
	}
	if len(v.Tasks) == 0 {
		t.WriteString(" пока нет заданий")
	}
	t.WriteString("\n/quest название — поиск заданий")
	p := tgText(t.String())
	p.row(s, "Задания", "quest", "Мой лут", "need", "Выходы", "exit")
	p.row(s, "К рейду", "raid", "После рейда", "after", "Отмена", "undo")
	return p
}

func tgPlan(s State) tgPanel {
	text := strings.Join(s.Plan, "\n")
	if text == "" {
		text = "Пока нет плана. Отметьте участников и цели."
	}
	if s.Season != "" {
		text += "\n\n" + s.Season
	}
	p := tgText(text)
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
	p := tgText("Сверь список в игре. «Есть» — только для тебя; закрытие — для всех.\n/exit add normal Название\nТипы: normal, car, un, solo.")
	v := tgPlayer(s)
	exits := s.Raid.Exits
	if len(exits) == 0 {
		p.text += "\nНет вариантов. Добавьте вручную."
	}
	start, end := tgPage(page, len(exits))
	for i := start; i < end; i++ {
		e, idx := exits[i], strconv.Itoa(i)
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
		if s.Raid.Active && v.Joined && v.Status == "alive" && !e.Closed {
			if slices.Contains(v.Exits, e.Name) {
				row = append(row, "Снять: "+e.Name, "no "+idx)
			} else {
				row = append(row, "Есть: "+e.Name, "yes "+idx)
			}
		}
		if e.Closed {
			row = append(row, "Открыть: "+e.Name, "open "+idx)
		} else {
			row = append(row, "Закрыть: "+e.Name, "close "+idx)
		}
		p.row(s, row...)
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
	p := tgText("Мой список · сколько ещё нужно\n/need 2 fir Салева — с FIR, без fir — любые\n/need 0 Салева — убрать\n/found 1 Салева — сколько в руках сейчас")
	if after {
		op = "after"
		p.text = "Итоги: " + tgStatus(v, s.Raid.Active) + ". Проверь в схроне FIR и зачёт заданий. «Вынес» спишет всё найденное из нужного, «Сброс» — только отметку находки. Частично: /settle 1 Салева"
		if s.Raid.Active {
			p.row(s, "Вышел", "afterOut", "Погиб", "afterDead", "Пробежка", "afterRun")
		}
	}
	start, end := tgPage(page, len(v.Needs))
	for i := start; i < end; i++ {
		n, idx := v.Needs[i], strconv.Itoa(i)
		p.text += "\n\n" + tgNeedLine(n)
		if after && n.Found > 0 {
			p.row(s, fmt.Sprintf("Вынес %d: %s", n.Found, n.Item), "take "+idx, "Сброс: "+n.Item, "discard "+idx)
		} else if !after && s.Raid.Active {
			p.row(s, "+1: "+n.Item, "inc "+idx, "−1: "+n.Item, "dec "+idx)
		}
	}
	p.pages(s, op, start, end, len(v.Needs))
	p.row(s, "Задания", "quest", "Лут отряда", "loot", "Отменить", "undo")
	if after {
		p.row(s, "Находки", "need", "Новый сбор", "next")
	} else {
		p.row(s, "Итоги", "after")
	}
	p.home(s)
	return p
}

// Stable references keep names and long guide IDs out of the 64-byte payload.
func tgRef(id string) string { return hex.EncodeToString(digest(id)[:8]) }

func tgMaps(s State, c Catalog) tgPanel {
	p := tgText("Карта: " + tgMapName(c, s.Raid.Map) + ". Изменить можно до старта: /map название\n/pin 25 50 Сбор — проценты слева и сверху. /unpin код — удалить.")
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

func tgQuests(s State, c Catalog, page int, query string) tgPanel {
	v := tgPlayer(s)
	p := tgText("Задания: открой карточку, чтобы взять или отметить сдачу.\n/quest название — искать. Нет задания? /goal текст")
	var list []Guide
	query = strings.ToLower(query)
	for _, g := range c.Guides {
		if g.Kind != "quest" {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(g.Title+" "+g.Tags+" "+g.ID), query) {
			continue
		}
		list = append(list, g)
	}
	slices.SortStableFunc(list, func(a, b Guide) int {
		score := func(g Guide) int {
			if slices.Contains(v.Tasks, g.ID) {
				return 0
			}
			if slices.Contains(v.Done, g.ID) {
				return 3
			}
			if g.Map == s.Raid.Map {
				return 1
			}
			return 2
		}
		return score(a) - score(b)
	})
	start, end := tgPage(page, len(list))
	if len(list) == 0 {
		p.text += "\nСовпадений нет."
	}
	if query != "" && end < len(list) {
		p.text += "\nПервые пять совпадений; уточни запрос."
	}
	for _, g := range list[start:end] {
		label := g.Title
		if slices.Contains(v.Tasks, g.ID) {
			label = "В работе · " + label
		} else if slices.Contains(v.Done, g.ID) {
			label = "Сдано · " + label
		}
		p.row(s, label, "guide "+tgRef(g.ID))
	}
	if query == "" {
		p.pages(s, "quest", start, end, len(list))
	} else {
		p.row(s, "Все задания", "quest")
	}
	p.home(s)
	return p
}

func tgGuidePanel(s State, g Guide) tgPanel {
	v := tgPlayer(s)
	p := tgText(g.Title + "\n" + g.Text + "\n" + g.URL)
	ref := tgRef(g.ID)
	if slices.Contains(v.Done, g.ID) {
		p.row(s, "Вернуть в работу", "reopen "+ref)
	} else if slices.Contains(v.Tasks, g.ID) {
		p.row(s, "Сдал", "done "+ref, "Убрать", "drop "+ref)
	} else {
		p.row(s, "Взять задание", "task "+ref)
	}
	p.row(s, "Задания", "quest", "Итоги", "after")
	p.home(s)
	return p
}
