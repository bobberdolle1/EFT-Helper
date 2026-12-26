package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const tgHelp = `Штаб UNTAR · /raid — карточка и кнопки

Сбор: /join иду, /skip пропускаю, /ready готов, /wait не готов. /map Таможня, /launch старт. /plan — общий план. /pin 25 50 Сбор — точка в процентах карты, /unpin код — убрать.

В личке: /me профиль, /name ник, /goal текст, /keys текст. «-» вместо текста очищает цель или ключи. /quest название — выбрать и сдать задание. /search запрос — поиск по справочнику. /ask вопрос — помощник. /web — код для браузера.

Лут: /loot — кому что нужно. /need 2 fir Салева или /need 2 Салева. 0 — убрать. /found 1 Салева — сейчас в руках. /after — итоги. /settle 1 Салева — сколько зачесть из найденного. Проверь FIR в игре.

В рейде: /alive жив, /dead погиб, /out вышел, /run пробежка. /hostile ООН враждебна мне, /peace нейтральна.
/exit — варианты. После команды укажи действие и точное имя: yes есть у меня, no снять, close закрыть, open открыть. Новый: /exit add car Машина. Типы: normal, car, un, solo.

/undo — отменить последнее своё изменение. /next — новый сбор после сверки итогов.`

func tgHelpPanel(s State) tgPanel {
	p := tgText(tgHelp)
	if s.Admin {
		p.text += "\n\nАдмин: /invite в личке — приглашение. /bind в закрытой группе, где ты администратор. /unbind в личке — отключить группу."
	}
	p.home(s)
	return p
}

func tgNextPanel(s State) tgPanel {
	p := tgText("Все проверили вынос и задания? Новый сбор сбросит статусы, отметки выходов, временные находки и метки карты. Для подтверждения: /next yes")
	p.row(s, "Начать новый сбор", "reset", "Назад", "raid")
	return p
}

func tgSplit(text string) (string, string) {
	first, rest, _ := strings.Cut(strings.TrimSpace(text), " ")
	return first, strings.TrimSpace(rest)
}

func (b *tgBot) handle(ctx context.Context, u tgUpdate) {
	msg, actor := u.Message, u.Message.From
	cb := u.Callback
	var cmd, arg string
	if cb.ID != "" {
		msg, actor = cb.Message, cb.From
	} else {
		if msg.SenderChat != nil || len(msg.Forward) > 0 || !strings.HasPrefix(msg.Text, "/") {
			return
		}
		cmd, arg = tgSplit(clean(msg.Text))
		var target string
		cmd, target, _ = strings.Cut(strings.ToLower(cmd[1:]), "@")
		if target != "" && target != "efthelper_bot" {
			return
		}
	}
	if actor.ID <= 0 || actor.Bot || msg.ID <= 0 {
		return
	}
	chat := msg.Chat.ID
	private := msg.Chat.Type == "private" && chat == actor.ID
	if !private {
		if chat >= 0 || (chat != b.Group && cmd != "bind") {
			return
		}
		if !b.privateGroup(ctx, chat) || !msg.Chat.privateGroup() {
			return
		}
	}
	name := actor.First
	if name == "" {
		name = actor.Username
	}
	id, ok := b.h.Telegram(actor.ID, name)
	if !ok && private && cmd == "start" && arg != "" {
		var err error
		id, err = b.h.Redeem(actor.ID, name, arg)
		if err != nil {
			b.send(ctx, chat, tgText("Код не подошёл или истёк. Запроси новый и отправь его только в личке: /start код"))
			return
		}
		ok = true
	}
	if !ok {
		if cb.ID != "" {
			b.answer(ctx, cb.ID, "Сначала активируй приглашение в личке с ботом.")
		} else if private {
			b.send(ctx, chat, tgText("Закрытый отряд. Отправь в личке /start код — приглашение от админа или код привязки из портала."))
		}
		return
	}
	s := b.h.View(id)
	if cb.ID != "" {
		b.callback(ctx, id, s, cb, private)
		return
	}
	if cmd == "bind" {
		if private {
			b.send(ctx, chat, tgText("Администратор отряда и группы может выполнить /bind в закрытой группе."))
		} else if s.Admin {
			b.bind(ctx, chat, actor.ID)
		}
		return
	}
	if !private {
		switch cmd {
		case "start", "web", "invite", "unbind", "ask", "me", "name", "quest", "search", "need", "found", "settle", "after", "keys", "goal":
			b.send(ctx, chat, tgText("Эта команда доступна только в личке с ботом. Не публикуй коды в группе."))
			return
		case "raid", "status":
			b.schedule(0)
			return
		case "help":
			s.Admin = false
		}
	}
	var p tgPanel
	switch cmd {
	case "unbind":
		if !s.Admin {
			return
		}
		b.unbind(ctx)
		p = tgText("Группа отключена.")
	case "web", "invite":
		p = b.code(id, cmd, s.Admin)
	case "ask":
		b.ask(ctx, chat, id, arg)
		return
	case "search":
		p = b.search(arg)
	case "start", "raid", "status":
		p = b.raidPanel(s, false)
	case "help":
		p = tgHelpPanel(s)
	case "me":
		p = tgPersonal(s, b.h.Catalog())
	case "plan":
		p = tgPlan(s)
	case "quest":
		p = tgQuests(s, b.h.Catalog(), 0, arg)
	case "loot", "exit", "map", "need", "after", "next", "goal", "keys", "name":
		if arg == "" || cmd == "loot" || cmd == "after" || (cmd == "next" && arg != "yes") {
			if cmd == "goal" || cmd == "keys" || cmd == "name" {
				cmd = "me"
			}
			p = b.page(s, cmd, 0)
			break
		}
		fallthrough
	default:
		a, usage := b.parseAction(cmd, arg)
		if usage != "" {
			p = tgText(usage)
			break
		}
		if a.Kind == "" {
			if !private {
				return
			}
			p = tgHelpPanel(s)
			break
		}
		a.Raid = s.Raid.Number
		a.Revision = &s.Revision
		updated, err := b.h.Do(id, a)
		if err != nil {
			p = tgText(err.Error())
			break
		}
		if !private {
			b.schedule(1500 * time.Millisecond)
			return
		}
		switch a.Kind {
		case "goal", "keys", "name":
			p = tgPersonal(updated, b.h.Catalog())
		case "need", "found", "settle":
			p = tgNeeds(updated, a.Kind == "settle", 0)
		case "addExit", "closeExit", "confirm":
			p = tgExits(updated, 0)
		case "pin", "unpin":
			p = tgMaps(updated, b.h.Catalog())
		default:
			p = b.raidPanel(updated, false)
		}
	}
	if !private {
		p.rows = nil
		if cmd == "loot" || cmd == "exit" {
			p.text += "\nПолный список с кнопками — в личке: /" + cmd
		}
	}
	b.send(ctx, chat, p)
}

func tgCodePanel(text, code string) tgPanel {
	p := tgText(text + code)
	p.rows = [][]tgButton{{{Text: "Скопировать код", Copy: &tgCopy{Text: code}}}}
	return p
}

func (b *tgBot) code(id, cmd string, admin bool) tgPanel {
	if cmd == "invite" {
		if !admin {
			return tgText("Приглашения выдаёт администратор отряда.")
		}
		if code, err := b.h.Invite(id); err == nil {
			link := "https://t.me/efthelper_bot?start=" + code
			p := tgText("Вход для одного друга на 10 минут. Скопируй ссылку и отправь ему в личку. После входа — /web для портала.\n" + link)
			p.rows = [][]tgButton{{{Text: "Скопировать приглашение", Copy: &tgCopy{Text: link}}}}
			return p
		}
	} else if code, err := b.h.Pair(id); err == nil {
		return tgCodePanel("Твой одноразовый код входа. Никому его не передавай. Открой портал и введи код вручную.\n"+b.portalURL()+"\n\n", code)
	}
	return tgText("Не удалось выдать код. Попробуй позже.")
}

func (b *tgBot) ask(ctx context.Context, chat int64, id, query string) {
	if query == "" {
		b.send(ctx, chat, tgText("Напиши /ask и вопрос. Не отправляй пароли и коды."))
		return
	}
	select {
	case b.asking <- struct{}{}:
		go func() {
			defer func() { <-b.asking }()
			limited, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			text, err := b.h.Ask(limited, id, query)
			if err != nil {
				text = err.Error() + "\nПоиск без ИИ: /search запрос"
			}
			b.send(ctx, chat, tgText(text))
		}()
	default:
		b.send(ctx, chat, tgText("Помощник занят. Попробуй чуть позже."))
	}
}

func (b *tgBot) search(query string) tgPanel {
	if query == "" {
		return tgText("Пример: /search ключ")
	}
	hits := b.h.Search(query)
	if len(hits) == 0 {
		return tgText("Не нашёл. Попробуй другое название.")
	}
	var t strings.Builder
	for _, v := range hits[:min(5, len(hits))] {
		fmt.Fprintf(&t, "%s\n%s\n%s\n\n", v.Title, tgClip(v.Text, 480), v.URL)
	}
	return tgText(t.String())
}

func tgFixed(op string) Action {
	switch op {
	case "join", "skip":
		return Action{Kind: "join", On: op == "join"}
	case "ready", "wait":
		return Action{Kind: "ready", On: op == "ready"}
	case "hostile", "peace":
		return Action{Kind: "hostile", On: op == "hostile"}
	case "alive", "dead", "out", "run":
		return Action{Kind: "status", Value: op}
	case "launch", "undo", "next":
		return Action{Kind: op}
	}
	return Action{}
}

func (b *tgBot) parseAction(cmd, arg string) (Action, string) {
	switch cmd {
	case "name", "goal", "keys":
		if arg == "-" && cmd != "name" {
			arg = ""
		}
		return Action{Kind: cmd, Value: arg}, ""
	case "map":
		for _, m := range b.h.Catalog().Maps {
			if strings.EqualFold(arg, m.ID) || strings.EqualFold(arg, m.Name) {
				return Action{Kind: "map", Value: m.ID}, ""
			}
		}
		return Action{}, "Не знаю эту карту. Открой /map в личке и выбери из списка."
	case "pin":
		x, rest := tgSplit(arg)
		y, label := tgSplit(rest)
		left, errX := strconv.ParseFloat(strings.ReplaceAll(x, ",", "."), 64)
		top, errY := strconv.ParseFloat(strings.ReplaceAll(y, ",", "."), 64)
		if errX != nil || errY != nil || !(left >= 0 && left <= 100 && top >= 0 && top <= 100) || label == "" {
			return Action{}, "Координаты — проценты слева и сверху: /pin 25 50 Сбор"
		}
		return Action{Kind: "pin", X: left, Y: top, Value: label}, ""
	case "unpin":
		return Action{Kind: "unpin", Value: arg}, ""
	case "need", "found", "settle":
		n, item := tgSplit(arg)
		count, err := strconv.Atoi(n)
		fir := false
		if word, rest := tgSplit(item); cmd == "need" && strings.EqualFold(word, "fir") {
			fir, item = true, rest
		}
		if err != nil || count < 0 || count > 99 || item == "" {
			return Action{}, "Укажи количество и предмет: /" + cmd + " 1 Салева"
		}
		return Action{Kind: cmd, Value: item, Count: count, On: fir}, ""
	case "exit":
		op, name := tgSplit(arg)
		if name != "" {
			switch op {
			case "yes", "no":
				return Action{Kind: "confirm", Value: name, On: op == "yes"}, ""
			case "open", "close":
				return Action{Kind: "closeExit", Value: name, On: op == "close"}, ""
			case "add":
				kind, value := tgSplit(name)
				if value != "" {
					return Action{Kind: "addExit", Value: value, Extra: kind}, ""
				}
			}
		}
		return Action{}, "Примеры: /exit add car Машина · /exit yes Машина · /exit no Машина · /exit close Машина · /exit open Машина"
	}
	return tgFixed(cmd), ""
}
