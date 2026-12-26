package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func (b *tgBot) answer(ctx context.Context, callback, text string) {
	b.call(ctx, "answerCallbackQuery", tgParams{"callback_query_id": callback, "text": tgClip(text, 200)}, nil)
}

func (b *tgBot) page(s State, op string, page int) tgPanel {
	switch op {
	case "me":
		return tgPersonal(s, b.h.Catalog())
	case "plan":
		return tgPlan(s)
	case "help":
		return tgHelpPanel(s)
	case "next":
		return tgNextPanel(s)
	case "map":
		return tgMaps(s, b.h.Catalog())
	case "quest":
		return tgQuests(s, b.h.Catalog(), page, "")
	case "eotl":
		return tgGuidingHand(s, b.h.Catalog())
	case "loot":
		return tgLoot(s, page)
	case "exit":
		return tgExits(s, page)
	case "need", "after":
		return tgNeeds(s, op == "after", page)
	case "keys":
		return tgKeys(s, b.h.Catalog(), page)
	case "mods":
		return tgModsPanel(s, b.modifiers(), b.portalURL())
	case "squad":
		return tgSquadPanel(s, page)
	default:
		return b.raidPanel(s, false)
	}
}

func tgParsePage(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// tgHintPanel recovers the sub-panel and page from callback data so stale taps
// re-render THAT SAME sub-panel instead of kicking DM users back to root /raid.
func tgHintPanel(data string) (string, int) {
	_, rest, ok := strings.Cut(data, ":")
	if !ok {
		return "raid", 0
	}
	_, raw, ok := strings.Cut(rest, ":")
	if !ok {
		return "raid", 0
	}
	op, arg := tgSplit(raw)
	fields := strings.Fields(arg)
	lastPage := 0
	if len(fields) > 0 {
		lastPage = tgParsePage(fields[len(fields)-1])
	}
	switch op {
	case "exit", "yes", "no", "close", "open":
		return "exit", lastPage
	case "eotl":
		return "eotl", 0
	case "quest", "guide", "task", "drop", "done", "reopen", "bundle":
		if strings.HasSuffix(arg, " eotl") {
			return "eotl", 0
		}
		return "quest", lastPage
	case "need", "inc", "dec":
		return "need", lastPage
	case "after", "take", "discard", "settleS", "settleD", "afterOut", "afterDead", "afterRun":
		return "after", lastPage
	case "keys", "kadd", "kdel":
		return "keys", lastPage
	case "mods", "mtog":
		return "mods", 0
	case "squad", "afk", "afkin", "aset":
		return "squad", lastPage
	case "map", "choose":
		return "map", 0
	case "next", "reset":
		return "next", 0
	case "loot":
		return "loot", lastPage
	case "visit":
		return "plan", 0
	case "plan", "me", "help":
		return op, 0
	case "undo":
		if len(fields) > 0 {
			switch fields[0] {
			case "me", "need", "after", "exit", "quest", "keys", "mods", "squad":
				pg := 0
				if len(fields) > 1 {
					pg = tgParsePage(fields[1])
				}
				return fields[0], pg
			}
		}
		return "raid", 0
	default:
		return "raid", 0
	}
}

// Validate the season, raid and target; only global actions require the
// entire squad to be unchanged since the button was shown.
func tgOperation(s State, data string) (string, string, *int64) {
	raid, rest, ok := strings.Cut(data, ":")
	if !ok || raid != tgRaidRef(s) {
		return "", "", nil
	}
	revision, raw, ok := strings.Cut(rest, ":")
	if !ok {
		return "", "", nil
	}
	op, arg := tgSplit(raw)
	var rev *int64
	if tgVersionedOp(op) {
		n, err := strconv.ParseInt(revision, 36, 64)
		if err != nil || n < 0 || n > s.Revision || tgStrictOp(op) && n != s.Revision {
			return "", "", nil
		}
		rev = &n
	}
	if op == "take" || op == "discard" {
		ref, _ := tgSplit(arg)
		me := player(s, s.Me)
		if me == nil {
			return "", "", nil
		}
		found := false
		for _, n := range me.Needs {
			if tgRef(norm(n.Item)) == ref && n.Found > 0 {
				found = true
				break
			}
		}
		if !found {
			return "", "", nil
		}
	}
	return op, arg, rev
}

func (b *tgBot) callback(ctx context.Context, id string, s State, cb tgCallback, private bool) {
	chat, msg := cb.Message.Chat.ID, cb.Message.ID
	if !private && msg != b.Card {
		b.answer(ctx, cb.ID, "Это старая карточка. Открой /raid.")
		return
	}
	if cb.Data == "brief:on" || cb.Data == "brief:off" {
		if !private {
			b.answer(ctx, cb.ID, "Открой /brief в личке.")
			return
		}
		b.answer(ctx, cb.ID, "")
		b.briefCommand(ctx, chat, id, s, strings.TrimPrefix(cb.Data, "brief:"))
		return
	}
	// Read-only loadout filters belong to this message, not the current raid.
	if strings.HasPrefix(cb.Data, "arm:") {
		if !private {
			b.answer(ctx, cb.ID, "Открой /arsenal в личке.")
			return
		}
		c := b.h.Catalog()
		q, ok := tgParseArsenal(cb.Data, c)
		if !ok {
			b.answer(ctx, cb.ID, "Кнопка устарела. Открой /arsenal заново.")
			return
		}
		b.answer(ctx, cb.ID, "")
		b.edit(ctx, chat, msg, b.arsenalPanel(id, s, c, q))
		return
	}
	op, arg, rev := tgOperation(s, cb.Data)
	if op == "" {
		b.answer(ctx, cb.ID, "Данные обновились. Проверь и нажми ещё раз.")
		if private {
			view, page := tgHintPanel(cb.Data)
			b.edit(ctx, chat, msg, b.page(s, view, page))
		} else {
			b.updateCard(ctx)
		}
		return
	}
	var a Action
	view, page := "raid", 0
	notice := ""

	switch op {
	case "raid", "me", "plan", "help", "exit", "next", "map", "quest", "eotl", "loot", "need", "after", "keys", "mods", "squad":
		view, page = op, tgParsePage(arg)

	case "wipec":
		if !private || !s.Admin {
			b.answer(ctx, cb.ID, "Только командир в личке.")
			return
		}
		wantSeason := strconv.Itoa(max(1, s.SeasonID))
		if strings.TrimSpace(arg) != wantSeason {
			b.answer(ctx, cb.ID, "Эта кнопка подтверждения уже устарела.")
			b.edit(ctx, chat, msg, b.raidPanel(s, false))
			return
		}
		wh, ok := b.h.(tgWipeHub)
		if !ok {
			b.answer(ctx, cb.ID, "Сброс сезона недоступен.")
			return
		}
		updated, err := wh.WipeSeason(id)
		if err != nil {
			b.answer(ctx, cb.ID, err.Error())
			return
		}
		b.answer(ctx, cb.ID, fmt.Sprintf("Начат Сезон #%d", updated.SeasonID))
		p := b.raidPanel(updated, false)
		p.text = fmt.Sprintf("🧹 Сезон сброшен! Начат Сезон #%d. Участники, сессии и токены радио сохранены.\n\n", updated.SeasonID) + p.text
		b.edit(ctx, chat, msg, p)
		return

	case "afterOut", "afterDead", "afterRun":
		a = tgFixed(strings.ToLower(strings.TrimPrefix(op, "after")))
		view, page = "after", tgParsePage(arg)

	case "settleS":
		a = Action{Kind: "settle_all", Value: "survived"}
		view, page = "after", tgParsePage(arg)
		notice = "Зачтено всё найденное"

	case "settleD":
		a = Action{Kind: "settle_all", Value: "dead", On: true}
		view, page = "after", tgParsePage(arg)
		if tgPlayer(s).ModifierFlags.FIRPouch {
			notice = "Сверь оставшиеся FIR-отметки с подсумком"
		} else {
			notice = "Находки сброшены"
		}

	case "reset":
		a = Action{Kind: "next"}
		view = "raid"

	case "choose", "recmap":
		ref, _ := tgSplit(arg)
		for _, m := range b.h.Catalog().Maps {
			if tgRef(m.ID) == ref {
				a = Action{Kind: "map", Value: m.ID}
				break
			}
		}
		if op == "choose" {
			view = "map"
		} else {
			view = "raid"
		}

	case "visit":
		view = "plan"
		a = Action{Kind: "visit", Value: arg, On: true}
		notice = "Отряд прошёл точку"

	case "guide", "task", "drop", "done", "reopen", "bundle":
		ref, pageStr := tgSplit(arg)
		pg := tgParsePage(pageStr)
		view, page = "quest", pg
		if pageStr == "eotl" {
			view, pg = "eotl", -1
		}
		for _, g := range b.h.Catalog().Guides {
			if g.Kind != "quest" || tgRef(g.ID) != ref {
				continue
			}
			if op == "guide" {
				b.answer(ctx, cb.ID, "")
				if private {
					b.edit(ctx, chat, msg, tgGuidePanel(s, g, pg))
				}
				return
			}
			me := tgPlayer(s)
			if slices.Contains(me.Done, g.ID) != (op == "reopen") ||
				(op == "drop" || op == "done") && !slices.Contains(me.Tasks, g.ID) {
				b.answer(ctx, cb.ID, "Статус задания уже изменился.")
				if private {
					b.edit(ctx, chat, msg, tgGuidePanel(s, g, pg))
				}
				return
			}
			switch op {
			case "bundle":
				a = Action{Kind: "add_quest_bundle", Value: g.ID, On: true}
				notice = "Добавлено задание + лут/ключи"
			case "done", "reopen":
				a = Action{Kind: "done", Value: g.ID, On: op == "done"}
			default:
				a = Action{Kind: "task", Value: g.ID, On: op == "task"}
			}
			break
		}
		if a.Kind == "" {
			b.answer(ctx, cb.ID, "Задание не найдено.")
			if private {
				b.edit(ctx, chat, msg, b.page(s, "quest", pg))
			}
			return
		}

	case "yes", "no", "close", "open":
		ref, pageStr := tgSplit(arg)
		pg := tgParsePage(pageStr)
		view, page = "exit", pg
		for _, e := range s.Raid.Exits {
			if tgExitRef(s.Raid, e) == ref {
				if op == "close" || op == "open" {
					a = Action{Kind: "closeExit", Value: e.Name, On: op == "close"}
				} else {
					a = Action{Kind: "confirm", Value: e.Name, On: op == "yes"}
				}
				break
			}
		}
		if a.Kind == "" {
			b.answer(ctx, cb.ID, "Выход изменился.")
			if private {
				b.edit(ctx, chat, msg, b.page(s, "exit", pg))
			} else {
				b.updateCard(ctx)
			}
			return
		}

	case "inc", "dec", "take", "discard":
		ref, pageStr := tgSplit(arg)
		pg := tgParsePage(pageStr)
		view, page = "need", pg
		if op == "take" || op == "discard" {
			view = "after"
		}
		for _, n := range tgPlayer(s).Needs {
			if tgRef(norm(n.Item)) != ref {
				continue
			}
			a = Action{Kind: "found", Value: n.Item, Count: n.Found}
			switch op {
			case "inc":
				a.Count++
			case "dec":
				a.Count = max(0, a.Count-1)
			case "take":
				a.Kind = "settle"
			case "discard":
				a.Kind, a.Count = "settle", 0
			}
			break
		}
		if a.Kind == "" {
			b.answer(ctx, cb.ID, "Предмет уже убран из списка.")
			if private {
				b.edit(ctx, chat, msg, b.page(s, view, pg))
			}
			return
		}

	case "kdel", "kadd":
		ref, pageStr := tgSplit(arg)
		pg := tgParsePage(pageStr)
		view, page = "keys", pg
		if op == "kdel" {
			for _, k := range tgPlayerKeys(tgPlayer(s)) {
				if tgRef(norm(k)) == ref {
					a = Action{Kind: "remove_key", Value: k}
					notice = "Ключ убран"
					break
				}
			}
		} else {
			for _, k := range tgSuggestedKeys(s, b.h.Catalog()) {
				if tgRef(norm(k)) == ref {
					a = Action{Kind: "add_key", Value: k}
					notice = "Ключ добавлен"
					break
				}
			}
		}
		if a.Kind == "" {
			b.answer(ctx, cb.ID, "Список ключей уже обновился.")
			if private {
				b.edit(ctx, chat, msg, b.page(s, "keys", pg))
			}
			return
		}

	case "mtog":
		ref, _ := tgSplit(arg)
		view = "mods"
		var modID string
		for _, m := range b.modifiers() {
			if tgRef(m.ID) == ref {
				modID = m.ID
				break
			}
		}
		if modID == "" {
			b.answer(ctx, cb.ID, "Модификатор не найден.")
			return
		}
		cur := slices.Clone(tgPlayer(s).Modifiers)
		if idx := slices.Index(cur, modID); idx >= 0 {
			cur = slices.Delete(cur, idx, idx+1)
			notice = "Модификатор снят"
		} else {
			cur = append(cur, modID)
			notice = "Модификатор включён"
		}
		a = Action{Kind: "set_modifiers", Items: cur}

	case "afk", "afkin", "aset":
		fields := strings.Fields(arg)
		view = "squad"
		if len(fields) == 0 {
			return
		}
		ref := fields[0]
		if op == "aset" {
			if len(fields) >= 3 {
				page = tgParsePage(fields[2])
			}
		} else if len(fields) >= 2 {
			page = tgParsePage(fields[1])
		}
		var target *Player
		for i := range s.Players {
			if tgRef(s.Players[i].ID) == ref {
				target = &s.Players[i]
				break
			}
		}
		if target == nil {
			b.answer(ctx, cb.ID, "Игрок не найден.")
			if private {
				b.edit(ctx, chat, msg, b.page(s, "squad", page))
			}
			return
		}
		switch op {
		case "afk":
			a = Action{Kind: "join", Target: target.ID, On: false}
			notice = target.Name + ": снят с рейда"
		case "afkin":
			a = Action{Kind: "join", Target: target.ID, On: true}
			notice = target.Name + ": в рейде"
		case "aset":
			if len(fields) < 2 {
				return
			}
			a = Action{Kind: "status", Target: target.ID, Value: fields[1]}
			notice = target.Name + ": статус обновлён"
		}

	case "undo":
		a = Action{Kind: "undo"}
		if fields := strings.Fields(arg); len(fields) > 0 {
			switch fields[0] {
			case "me", "need", "after", "exit", "quest", "keys", "mods", "squad":
				view = fields[0]
				if len(fields) > 1 {
					page = tgParsePage(fields[1])
				}
			}
		}

	default:
		a = tgFixed(op)
	}

	if !private {
		switch a.Kind {
		case "join", "ready", "launch", "status", "hostile", "confirm", "closeExit", "map":
		default:
			b.answer(ctx, cb.ID, "Открой /raid в личке.")
			return
		}
	}
	if a.Kind != "" {
		a.Raid = s.Raid.Number
		a.Revision = rev
		updated, err := b.h.Do(id, a)
		if err != nil {
			b.answer(ctx, cb.ID, err.Error())
			if private {
				b.edit(ctx, chat, msg, b.page(s, view, page))
			}
			return
		}
		s = updated
		if notice == "" {
			notice = "Готово"
		}
	}
	b.answer(ctx, cb.ID, notice)
	if private {
		b.edit(ctx, chat, msg, b.page(s, view, page))
	} else {
		// Immediate group card update on user callback (no 1.5s lag).
		b.updateCard(ctx)
	}
}
