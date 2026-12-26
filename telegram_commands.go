package main

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"
)

const tgHelp = `Штаб UNTAR · /raid — карточка и кнопки

Сезон: /untar — игровая рация и правила ООН. /eotl — как начать «На поводу» и отмечать задания «Конца пути» (в личке).

Сводка в личке: /brief — новости, новые задания, сборки и маршрут. /brief on — при готовности + итоги, /brief 19:00 — по Москве + итоги, /brief off — отключить.

Сбор: /join иду, /skip пропускаю, /ready готов, /wait не готов. /map Таможня, /launch старт. /plan — общий план. /pin 25 50 Сбор — точка в процентах карты, /unpin код — убрать.

В личке: /web — вход в Штаб (Mini App / 1-клик ссылка). /radio — статус и обновление рации на ПК. /me профиль, /name ник, /goal текст. /keys — ключница (+ключ, -ключ, «-» очистить). /quest название — задания и 1-клик лут/ключи. /mods — перки UNTAR (Сезон 2). /ask вопрос — помощник.

Арсенал в личке: /arsenal — комплекты для карты рейда и список покупок. /arsenal 180000 2 — до 180 000 ₽ у торговцев до LL2.

Справочник (работает и в группе): /search предмет — «Брать ли?», /status — серверы BSG и база, /cultist — Круг культистов (350k / 400k).

Лут: /loot — кому что нужно. /need 2 fir Салева (0 убрать). /found 1 Салева — в руках. /after — итоги и 1-клик разбор. /settle 1 Салева — зачесть частично.

В рейде: /alive жив, /dead погиб, /out вышел, /run пробежка. /hostile ООН враждебна, /peace нейтральна.
/exit — варианты. /exit add Название — добавить обычный выход, /exit add car Название — машину. /exit yes Название — подтвердить.

/undo — отменить последнее своё действие. /next — новый сбор после сверки итогов.`

func tgHelpPanel(s State) tgPanel {
	p := tgText(tgHelp)
	if s.Admin {
		p.text += "\n\nКомандир: /invite [multi|revoke] в личке — приглашения. /squad и /afk <имя> [dead|out|join] — AFK-контроль. /refresh — обновить базу tarkov.dev. /wipe — сброс сезона (с сохранением отряда). /bind в закрытой группе, /unbind в личке."
	}
	p.home(s)
	return p
}

func tgNextPanel(s State) tgPanel {
	p := tgText("Все проверили вынос и задания? Новый сбор сбросит статусы, отметки выходов и метки карты (правки выходов и незачтённые находки сохранятся). Для подтверждения: /next yes")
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
		if target != "" && !strings.EqualFold(target, b.botUsername()) {
			return
		}
	}
	if actor.ID <= 0 || actor.Bot || msg.ID <= 0 {
		return
	}
	chat := msg.Chat.ID
	private := msg.Chat.Type == "private" && chat == actor.ID
	// Reserved deep links and buttons must never redeem an invitation or
	// auto-enrol a previously unseen Telegram administrator.
	if cmd == "start" && strings.HasPrefix(arg, "login_") {
		if private {
			b.promptBrowserLogin(ctx, actor.ID, strings.TrimPrefix(arg, "login_"))
		}
		return
	}
	if strings.HasPrefix(cb.Data, "login:") {
		if private {
			b.answerBrowserLogin(ctx, cb)
		}
		return
	}
	if cmd == "start" && (arg == "web" || arg == "brief") {
		cmd, arg = arg, ""
	}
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
			b.send(ctx, chat, tgText(err.Error()+"\nДля входа отправь /start код только в личке с ботом."))
			return
		}
		ok = true
	}
	if !ok {
		if cb.ID != "" {
			b.answer(ctx, cb.ID, "Сначала активируй приглашение в личке с ботом.")
		} else if private {
			b.send(ctx, chat, tgText(tgInviteHelp))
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
		case "start", "web", "invite", "radio", "brief", "unbind", "wipe", "ask", "me", "name", "quest", "eotl", "need", "found", "settle", "after", "keys", "goal", "mods", "squad", "arsenal":
			b.send(ctx, chat, tgText("Эта команда доступна только в личке с ботом. Не публикуй коды в группе."))
			return
		case "raid":
			b.updateCard(ctx)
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
	case "web":
		p = b.webPanel(id)
	case "brief":
		b.briefCommand(ctx, chat, id, s, arg)
		return
	case "arsenal":
		p = b.arsenalCommand(id, s, arg)
	case "invite":
		p = b.invitePanel(id, arg, s.Admin)
	case "radio":
		p = b.radioPanel(id, arg, s)
	case "status":
		p = b.statusPanel(ctx, s, !private)
	case "cultist":
		p = b.cultistPanel(s, !private)
	case "refresh":
		if !s.Admin {
			p = tgText("Обновлять справочник может только командир отряда.")
			break
		}
		b.refreshCatalog(ctx, chat)
		return
	case "wipe":
		if !s.Admin {
			p = tgText("Сброс сезона доступен только командиру отряда.")
			break
		}
		p = tgWipePanel(s)
	case "mods":
		p = tgModsPanel(s, b.modifiers(), b.portalURL())
	case "squad":
		p = tgSquadPanel(s, 0)
	case "afk":
		if !s.Admin {
			p = tgText("Команда /afk доступна только командиру отряда.")
			break
		}
		if arg == "" {
			if private {
				p = tgSquadPanel(s, 0)
			} else {
				p = tgText("Укажи игрока: /afk <имя> [dead|out|alive|join|skip]")
			}
			break
		}
		a, usage := tgParseAFK(s, arg)
		if usage != "" {
			p = tgText(usage)
			break
		}
		a.Raid = s.Raid.Number
		updated, err := b.h.Do(id, a)
		if err != nil {
			p = tgText(err.Error())
			break
		}
		if !private {
			b.updateCard(ctx)
			return
		}
		p = tgSquadPanel(updated, 0)
	case "ask":
		b.ask(ctx, chat, id, arg)
		return
	case "search":
		p = b.search(arg, !private)
	case "start":
		p = b.raidPanel(s, false)
		intro := "Ты в отряде."
		if !tgPlayer(s).Joined {
			intro += " Нажми «Иду», чтобы участвовать в рейде."
		}
		intro += "\n/quest — выбрать задание, /web — открыть Штаб на телефоне или ПК."
		if s.Admin {
			intro += "\n/invite — пригласить друга."
		}
		p.text = intro + "\n\n" + p.text
	case "raid":
		p = b.raidPanel(s, false)
	case "help":
		p = tgHelpPanel(s)
	case "me":
		p = tgPersonal(s, b.h.Catalog())
	case "plan":
		p = tgPlan(s)
	case "quest":
		p = tgQuests(s, b.h.Catalog(), 0, arg)
	case "eotl":
		p = tgGuidingHand(s, b.h.Catalog())
	case "untar":
		g := b.h.Catalog().guide("untar-radio")
		p = tgText(g.Title + "\n\n" + g.Text + "\n\n" + g.URL)
	case "loot", "exit", "map", "need", "after", "next", "goal", "keys", "name":
		if arg == "" || cmd == "loot" || cmd == "after" || (cmd == "next" && arg != "yes") {
			if cmd == "goal" || cmd == "name" {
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
		if strictRevision(a.Kind) || a.Kind == "undo" {
			a.Revision = &s.Revision
		}
		updated, err := b.h.Do(id, a)
		if err != nil {
			p = tgText(err.Error())
			break
		}
		if !private {
			b.schedule(tgGroupDebounce)
			return
		}
		switch a.Kind {
		case "goal", "name":
			p = tgPersonal(updated, b.h.Catalog())
		case "keys", "add_key", "remove_key", "toggle_key":
			p = tgKeys(updated, b.h.Catalog(), 0)
		case "need", "found", "settle":
			p = tgNeeds(updated, a.Kind == "settle", 0)
		case "addExit", "closeExit", "confirm":
			page, name := 0, norm(a.Value)
			for i, e := range updated.Raid.Exits {
				if norm(e.Name) == name {
					page = i / tgPageSize
					break
				}
			}
			p = tgExits(updated, page)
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

func (b *tgBot) webPanel(id string) tgPanel {
	code, err := b.h.Pair(id)
	if err != nil {
		return tgText("Не удалось выдать код. Попробуй позже.")
	}
	portal := strings.TrimRight(b.portalURL(), "/")
	magic := portal + "/#code=" + code
	isHTTPS := strings.HasPrefix(portal, "https://")

	var text strings.Builder
	text.WriteString("🔐 Вход в Штаб (действует 10 минут, никому не пересылай)\n\n")
	if isHTTPS {
		text.WriteString("• С телефона: нажми «📱 Открыть Штаб (автологин)» — вход без кода.\n")
		fmt.Fprintf(&text, "• С ПК: <a href=\"%s\">войти в браузере</a> или скопируй ссылку.\n\n", html.EscapeString(magic))
	} else {
		fmt.Fprintf(&text, "• Открой в браузере в сети Штаба:\n%s\n\n", html.EscapeString(magic))
	}
	fmt.Fprintf(&text, "• Код вручную: <code>%s</code>", html.EscapeString(code))

	p := tgPanel{text: text.String(), parseMode: "HTML", protect: true}
	if isHTTPS {
		p.rows = append(p.rows, []tgButton{{Text: "📱 Открыть Штаб (автологин)", WebApp: &tgWebApp{URL: portal}}})
	}
	p.rows = append(p.rows, []tgButton{
		{Text: "📋 Скопировать код", Copy: &tgCopy{Text: code}},
		{Text: "🔗 Скопировать ссылку", Copy: &tgCopy{Text: magic}},
	})
	return p
}

func (b *tgBot) invitePanel(id, arg string, admin bool) tgPanel {
	if !admin {
		return tgText("Приглашения выдаёт администратор отряда.")
	}
	mode := strings.ToLower(strings.TrimSpace(arg))
	switch mode {
	case "":
		code, err := b.h.Invite(id)
		if err != nil {
			return tgText("Не удалось выдать приглашение. Попробуй позже.")
		}
		link := "https://t.me/" + b.botUsername() + "?start=" + code
		text := fmt.Sprintf(
			"Одноразовое приглашение на 10 минут. Отправь другу в личку:\n%s\nКод: <code>%s</code>\n\nДля всего отряда сразу: /invite multi · Отозвать: /invite revoke",
			html.EscapeString(link), html.EscapeString(code),
		)
		return tgPanel{
			text:      text,
			parseMode: "HTML",
			protect:   true,
			rows:      [][]tgButton{{{Text: "📋 Скопировать приглашение", Copy: &tgCopy{Text: link}}}},
		}
	case "multi":
		ih, ok := b.h.(tgInviteHub)
		if !ok {
			return tgText("Общие приглашения не поддерживаются.")
		}
		code, exp, err := ih.InviteMulti(id)
		if err != nil {
			return tgText(err.Error())
		}
		link := "https://t.me/" + b.botUsername() + "?start=" + code
		text := fmt.Sprintf(
			"Общая ссылка для всего отряда (действует до %s, можно отозвать через /invite revoke):\n%s\nКод: <code>%s</code>",
			exp.UTC().Format("02.01 15:04 UTC"), html.EscapeString(link), html.EscapeString(code),
		)
		return tgPanel{
			text:      text,
			parseMode: "HTML",
			protect:   true,
			rows:      [][]tgButton{{{Text: "📋 Скопировать общую ссылку", Copy: &tgCopy{Text: link}}}},
		}
	case "revoke":
		ih, ok := b.h.(tgInviteHub)
		if !ok {
			return tgText("Отзыв приглашений не поддерживается.")
		}
		n, err := ih.RevokeInvites(id)
		if err != nil {
			return tgText(err.Error())
		}
		if n == 0 {
			return tgText("Активных приглашений не было.")
		}
		return tgText(fmt.Sprintf("Отозвано приглашений: %d.", n))
	default:
		return tgText("Использование:\n/invite — одноразовая ссылка (10 мин)\n/invite multi — общая ссылка на весь отряд (7 дней)\n/invite revoke — отозвать все приглашения")
	}
}

const radioDownload = "https://github.com/bobberdolle1/EFT-Helper/releases/latest/download/eft-radio-windows.zip"
const radioDefaultPortal = "https://eft.blackwellhub.xyz"

func (b *tgBot) radioPanel(id, arg string, s State) tgPanel {
	rh, ok := b.h.(tgRadioHub)
	if !ok {
		return tgText("Токены радиостанции не поддерживаются.")
	}
	download := tgButton{Text: "Скачать рацию для Windows (ZIP)", URL: radioDownload}
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "update":
		status := "Не в сети"
		if me := player(s, id); me != nil && me.RadioOnline {
			status = "На связи"
			if me.RadioVersion != "" {
				status += " · " + me.RadioVersion
				if me.RadioAuto {
					status += " · автообновление включено"
				} else {
					status += " · ручное обновление"
				}
			}
		}
		return tgPanel{
			text: "Рация на ПК · " + status +
				"\n\nУже подключена? Закрой EFT, распакуй ZIP, открой Radio.cmd → 1. Дальше рация обновляется сама вне игры. Токен и настройки сохранятся. Отключить: Radio.cmd → 2." +
				"\n\nРазговор с ИИ (2.8+): Ctrl+Alt+7. Отдельно разреши отправку текста, потом удерживай 7 до 18 секунд. Спроси «Где найти воду на Таможне?», затем «А если ключа нет?». Скажи «Повтори» или «Новый разговор». Звук остаётся на сервере Штаба без сохранения. Текст получает ИИ через OMP или резерв Gemini. Не диктуй секреты. Отключить: Radio.cmd → 5." +
				"\n\nБыстрая справка без ИИ: Ctrl+Alt+6. Удерживай 6 до 6 секунд. «Куда идти дальше?», «Какой выход?», «Что собрать?», «Кто жив?», «У кого ключи?», «Итоги рейда». Отключить: Radio.cmd → 4." +
				"\n\nПервое подключение или замена ПК: /radio new (отключит прежний токен).\nОтозвать: /radio revoke",
			rows: [][]tgButton{{download}},
		}
	case "revoke":
		if err := rh.RevokeRadioToken(id); err != nil {
			return tgText(err.Error())
		}
		return tgText("Токен eft-radio.exe отозван. Выпустить новый: /radio new")
	case "new":
	default:
		return tgText("/radio — статус и обновление. /radio new — выпустить токен вместо прежнего. /radio revoke — отозвать.")
	}
	tok, err := rh.MintRadioToken(id)
	if err != nil {
		return tgText("Не удалось выпустить токен радиостанции. Попробуй позже.")
	}
	portal := strings.ReplaceAll(strings.TrimRight(b.portalURL(), "/"), "'", "''")
	psCmd := fmt.Sprintf(`powershell -NoProfile -ExecutionPolicy Bypass -File .\bridge.ps1 -PortalUrl '%s'`, portal)
	setup := "Открой PowerShell в этой папке и выполни:\n<code>" + html.EscapeString(psCmd) + "</code>"
	if portal == radioDefaultPortal {
		setup = "Открой Radio.cmd → 3 и выбери, включить ли автообновление."
	}
	text := "Выдан личный токен. Прежний больше не работает. Никому не передавай токен!\n\n1. Распакуй ZIP на игровом ПК, закрой EFT.\n2. " + setup +
		"\n3. Вставь токен по запросу: <code>" + html.EscapeString(tok) + "</code>\n\nОтозвать: /radio revoke"
	return tgPanel{
		text:      text,
		parseMode: "HTML",
		protect:   true,
		rows: [][]tgButton{
			{download},
			{
				{Text: "Копировать команду", Copy: &tgCopy{Text: psCmd}},
				{Text: "Копировать токен", Copy: &tgCopy{Text: tok}},
			},
		},
	}
}

func (b *tgBot) statusPanel(ctx context.Context, s State, compact bool) tgPanel {
	if sh, ok := b.h.(tgStatusHub); ok {
		return tgStatusPanel(sh.Status(ctx), s, compact)
	}
	return tgStatusPanel(StatusInfo{
		BSGStatus:   "unknown",
		CatalogMode: "local",
		CatalogRows: len(b.h.Catalog().Guides),
		Season:      s.Season,
		AIOnline:    s.AI,
	}, s, compact)
}

func (b *tgBot) cultistPanel(s State, compact bool) tgPanel {
	if ch, ok := b.h.(tgCultistHub); ok {
		return tgCultistPanel(ch.CultistInfo(), s, compact)
	}
	return tgCultistPanel(CultistInfo{
		Threshold350k: 350001,
		Threshold400k: 400000,
		Season:        s.Season,
	}, s, compact)
}

func (b *tgBot) doRefreshCatalog(ctx context.Context) (season string, rows int, guides int, err error) {
	if rh, ok := b.h.(tgRefreshHub); ok {
		return rh.RefreshCatalog(ctx)
	}
	srv, ok := b.h.(*server)
	if !ok {
		return "", 0, len(b.h.Catalog().Guides), fmt.Errorf("обновление каталога недоступно")
	}
	if refresher, ok := any(srv.idx).(CatalogRefresher); ok {
		err = refresher.ForceRefresh(ctx)
	} else {
		err = srv.idx.Refresh(ctx)
	}
	if updateErr := srv.reloadTasks(); err == nil {
		err = updateErr
	}
	if snap := srv.idx.current.Load(); snap != nil {
		rows = len(snap.rows)
	}
	return srv.idx.Notice(), rows, len(srv.Catalog().Guides), err
}

func (b *tgBot) refreshCatalog(ctx context.Context, chat int64) {
	if b.refreshing == nil {
		b.refreshing = make(chan struct{}, 1)
	}
	select {
	case b.refreshing <- struct{}{}:
		b.send(ctx, chat, tgText("🔄 Обновляю справочник tarkov.dev…"))
		go func() {
			defer func() { <-b.refreshing }()
			jobCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			season, rows, guides, err := b.doRefreshCatalog(jobCtx)
			if err != nil {
				b.send(ctx, chat, tgText("Не удалось обновить справочник: "+err.Error()))
				return
			}
			b.send(ctx, chat, tgText(fmt.Sprintf("✅ Справочник обновлён.\n%s\nЗаписей в базе: %d · карточек/заданий: %d", season, rows, guides)))
		}()
	default:
		b.send(ctx, chat, tgText("Обновление справочника уже идёт. Подожди немного."))
	}
}

func tgParseAFK(s State, arg string) (Action, string) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return Action{}, "Укажи имя игрока: /afk <имя> [dead|out|alive|join|skip]"
	}
	mode := ""
	nameQuery := arg
	if len(fields) >= 2 {
		switch strings.ToLower(fields[len(fields)-1]) {
		case "dead", "погиб", "kia":
			mode = "dead"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		case "out", "вышел":
			mode = "out"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		case "alive", "жив":
			mode = "alive"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		case "run", "пробежка":
			mode = "run"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		case "join", "врейд", "идет", "идёт":
			mode = "join"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		case "skip", "снять", "afk", "афк":
			mode = "skip"
			nameQuery = strings.Join(fields[:len(fields)-1], " ")
		}
	}
	q := norm(nameQuery)
	var match *Player
	for i := range s.Players {
		pn := norm(s.Players[i].Name)
		if pn == q {
			match = &s.Players[i]
			break
		}
		if match == nil && q != "" && strings.Contains(pn, q) {
			match = &s.Players[i]
		}
	}
	if match == nil {
		return Action{}, "Игрок «" + nameQuery + "» не найден в отряде."
	}
	switch mode {
	case "dead", "out", "alive", "run":
		return Action{Kind: "status", Target: match.ID, Value: mode}, ""
	case "join":
		return Action{Kind: "join", Target: match.ID, On: true}, ""
	case "skip":
		return Action{Kind: "join", Target: match.ID, On: false}, ""
	default:
		// Default /afk <name> toggles participation (benches an AFK joined player).
		return Action{Kind: "join", Target: match.ID, On: !match.Joined}, ""
	}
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

func (b *tgBot) search(query string, compact bool) tgPanel {
	if query == "" {
		return tgText("Пример: /search Салева")
	}
	hits := b.h.Search(query)
	if len(hits) == 0 {
		return tgText("Не нашёл. Попробуй другое название.")
	}
	var t strings.Builder
	if compact {
		fmt.Fprintf(&t, "🔎 %s:", query)
		for _, v := range hits[:min(3, len(hits))] {
			fmt.Fprintf(&t, "\n• %s — %s", v.Title, tgClip(v.Text, 120))
		}
		if len(hits) > 3 {
			t.WriteString("\nПолный ответ — в личке: /search " + query)
		}
		return tgText(t.String())
	}
	for _, v := range hits[:min(5, len(hits))] {
		fmt.Fprintf(&t, "%s\n%s", v.Title, tgClip(v.Text, 480))
		if v.URL != "" {
			t.WriteString("\n" + v.URL)
		}
		t.WriteString("\n\n")
	}
	return tgText(strings.TrimSpace(t.String()))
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
	case "name", "goal":
		if arg == "-" && cmd != "name" {
			arg = ""
		}
		return Action{Kind: cmd, Value: arg}, ""
	case "keys":
		trimmed := strings.TrimSpace(arg)
		if trimmed == "-" {
			return Action{Kind: "keys", Value: ""}, ""
		}
		if strings.HasPrefix(trimmed, "-") {
			val := strings.TrimSpace(trimmed[1:])
			if val == "" {
				return Action{}, "Укажи ключ для удаления: /keys -Меченка"
			}
			return Action{Kind: "remove_key", Value: val}, ""
		}
		if strings.HasPrefix(trimmed, "+") {
			val := strings.TrimSpace(trimmed[1:])
			if val == "" {
				return Action{}, "Укажи ключ для добавления: /keys +Меченка"
			}
			return Action{Kind: "add_key", Value: val}, ""
		}
		return Action{Kind: "add_key", Value: trimmed}, ""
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
		op = strings.ToLower(op)
		if name != "" {
			switch op {
			case "yes", "no":
				return Action{Kind: "confirm", Value: name, On: op == "yes"}, ""
			case "open", "close":
				return Action{Kind: "closeExit", Value: name, On: op == "close"}, ""
			case "add":
				kind, value := tgSplit(name)
				kind = strings.ToLower(kind)
				switch kind {
				case "normal", "car", "un", "solo":
					if value == "" {
						return Action{}, "После типа выхода укажи его название из игры."
					}
				default:
					kind, value = "normal", name
				}
				return Action{Kind: "addExit", Value: value, Extra: kind}, ""
			}
		}
		return Action{}, tgExitHelp + "\n/exit yes Название — подтвердить, no — снять отметку, close — закрыть, open — открыть."
	}
	return tgFixed(cmd), ""
}
