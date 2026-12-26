package main

import (
	"context"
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
	case "loot":
		return tgLoot(s, page)
	case "exit":
		return tgExits(s, page)
	case "need", "after":
		return tgNeeds(s, op == "after", page)
	default:
		return b.raidPanel(s, false)
	}
}

// Exit and need buttons use indexes into a specific snapshot, not identifiers.
// Even in the same raid a deletion can give an old index a different meaning.
func tgOperation(s State, data string) (string, string) {
	raid, rest, _ := strings.Cut(data, ":")
	revision, raw, _ := strings.Cut(rest, ":")
	if raid != strconv.FormatInt(int64(s.Raid.Number), 36) || revision != strconv.FormatInt(s.Revision, 36) {
		return "", ""
	}
	return tgSplit(raw)
}

func (b *tgBot) callback(ctx context.Context, id string, s State, cb tgCallback, private bool) {
	chat, msg := cb.Message.Chat.ID, cb.Message.ID
	if !private && msg != b.Card {
		b.answer(ctx, cb.ID, "Это старая карточка. Открой /raid.")
		return
	}
	op, arg := tgOperation(s, cb.Data)
	if op == "" {
		b.answer(ctx, cb.ID, "Состояние изменилось. Ничего не применено, нажми ещё раз.")
		if private {
			b.edit(ctx, chat, msg, b.raidPanel(s, false))
		} else {
			b.schedule(0)
		}
		return
	}
	index, err := strconv.Atoi(arg)
	if err != nil || index < 0 {
		index = -1
	}
	var a Action
	view, page := "raid", 0
	switch op {
	case "raid", "me", "plan", "help", "exit", "next", "map", "quest", "loot", "need", "after":
		view, page = op, max(0, index)
	case "afterOut", "afterDead", "afterRun":
		a, view = tgFixed(strings.ToLower(strings.TrimPrefix(op, "after"))), "after"
	case "reset":
		a = Action{Kind: "next"}
	case "choose":
		for _, m := range b.h.Catalog().Maps {
			if tgRef(m.ID) == arg {
				a = Action{Kind: "map", Value: m.ID}
				break
			}
		}
	case "guide", "task", "drop", "done", "reopen":
		for _, g := range b.h.Catalog().Guides {
			if g.Kind != "quest" || tgRef(g.ID) != arg {
				continue
			}
			if op == "guide" {
				b.answer(ctx, cb.ID, "")
				if private {
					b.edit(ctx, chat, msg, tgGuidePanel(s, g))
				}
				return
			}
			a = Action{Kind: "task", Value: g.ID, On: op == "task"}
			if op == "done" || op == "reopen" {
				a.Kind, a.On = "done", op == "done"
			}
			view = "quest"
			break
		}
	case "yes", "no", "close", "open":
		if index >= 0 && index < len(s.Raid.Exits) {
			a = Action{Kind: "confirm", Value: s.Raid.Exits[index].Name, On: op == "yes"}
			if op == "close" || op == "open" {
				a.Kind, a.On = "closeExit", op == "close"
			}
			view, page = "exit", index/tgPageSize
		}
	case "inc", "dec", "take", "discard":
		needs := tgPlayer(s).Needs
		if index >= 0 && index < len(needs) {
			n := needs[index]
			a = Action{Kind: "found", Value: n.Item, Count: n.Found}
			view, page = "need", index/tgPageSize
			switch op {
			case "inc":
				a.Count++
			case "dec":
				a.Count = max(0, a.Count-1)
			case "take":
				a.Kind, view = "settle", "after"
			case "discard":
				a.Kind, a.Count, view = "settle", 0, "after"
			}
		}
	default:
		a = tgFixed(op)
	}
	if !private {
		switch a.Kind {
		case "join", "ready", "launch", "status", "hostile", "confirm", "closeExit":
		default:
			b.answer(ctx, cb.ID, "Открой /raid в личке.")
			return
		}
	}
	notice := ""
	if a.Kind != "" {
		a.Raid = s.Raid.Number
		a.Revision = &s.Revision
		updated, err := b.h.Do(id, a)
		if err != nil {
			b.answer(ctx, cb.ID, err.Error())
			return
		}
		s = updated
		notice = "Готово"
	}
	b.answer(ctx, cb.ID, notice)
	if private {
		b.edit(ctx, chat, msg, b.page(s, view, page))
	}
}
