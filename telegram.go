package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type tgUser struct {
	ID       int64  `json:"id"`
	First    string `json:"first_name"`
	Username string `json:"username"`
	Bot      bool   `json:"is_bot"`
}

type tgChat struct {
	ID       int64    `json:"id"`
	Type     string   `json:"type"`
	Username string   `json:"username"`
	Aliases  []string `json:"active_usernames"`
	Linked   int64    `json:"linked_chat_id"`
}

type tgMessage struct {
	ID         int             `json:"message_id"`
	Chat       tgChat          `json:"chat"`
	From       tgUser          `json:"from"`
	SenderChat *tgChat         `json:"sender_chat"`
	Forward    json.RawMessage `json:"forward_origin"`
	Text       string          `json:"text"`
}

type tgCallback struct {
	ID      string    `json:"id"`
	From    tgUser    `json:"from"`
	Message tgMessage `json:"message"`
	Data    string    `json:"data"`
}

type tgUpdate struct {
	ID       int64      `json:"update_id"`
	Message  tgMessage  `json:"message"`
	Callback tgCallback `json:"callback_query"`
}

type tgCheckpoint struct {
	Offset   int64 `json:"offset"`
	Received int64 `json:"received"`
	Group    int64 `json:"group"`
	Card     int   `json:"card"`
}

// Optional v2.1 Hub capabilities implemented by *server (and mockable in tests).
type tgUsernameHub interface {
	BotUsername() string
	SetBotUsername(name string)
}

type tgInviteHub interface {
	InviteMulti(id string) (string, time.Time, error)
	RevokeInvites(id string) (int64, error)
}

type tgRadioHub interface {
	MintRadioToken(id string) (string, error)
	RevokeRadioToken(id string) error
}

type tgStatusHub interface {
	Status(ctx context.Context) StatusInfo
}

type tgCultistHub interface {
	CultistInfo() CultistInfo
}

type tgWipeHub interface {
	WipeSeason(adminID string) (State, error)
}

type tgRefreshHub interface {
	RefreshCatalog(ctx context.Context) (season string, rows int, guides int, err error)
}

const tgGroupDebounce = 600 * time.Millisecond

type tgBot struct {
	h                      Hub
	client                 *http.Client
	endpoint, portal, path string
	mu                     sync.RWMutex
	username               string
	tgCheckpoint
	refresh     <-chan time.Time
	asking      chan struct{}
	refreshing  chan struct{}
	lastCardRev int64
	news        atomic.Pointer[briefNews]
}

type tgParams map[string]any

type tgResult struct {
	OK          bool   `json:"ok"`
	Code        int    `json:"error_code"`
	Description string `json:"description"`
	Parameters  struct {
		Retry int `json:"retry_after"`
	} `json:"parameters"`
}

func (b *tgBot) setUsername(name string) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if name == "" {
		return
	}
	b.mu.Lock()
	b.username = name
	b.mu.Unlock()
}

func (b *tgBot) botUsername() string {
	b.mu.RLock()
	u := b.username
	b.mu.RUnlock()
	if u != "" {
		return u
	}
	if uh, ok := b.h.(tgUsernameHub); ok {
		if h := strings.TrimPrefix(strings.TrimSpace(uh.BotUsername()), "@"); h != "" {
			return h
		}
	}
	return "efthelper_bot"
}

func (b *tgBot) discoverMe(ctx context.Context) {
	var me tgUser
	res := b.call(ctx, "getMe", tgParams{}, &me)
	if res.OK && me.Username != "" {
		b.setUsername(me.Username)
		if uh, ok := b.h.(tgUsernameHub); ok {
			uh.SetBotUsername(me.Username)
		}
		log.Printf("Telegram: бот определён как @%s", b.botUsername())
	}
}

func (b *tgBot) modifiers() []Modifier {
	if srv, ok := b.h.(*server); ok && srv.idx != nil {
		return srv.idx.SeasonModifiers()
	}
	return season2Modifiers
}

// The request URL contains the credential. Never propagate HTTP errors or
// follow redirects (including redirects to a different API origin).
func (b *tgBot) call(ctx context.Context, method string, params tgParams, out any) tgResult {
	if method != "getUpdates" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	data, err := json.Marshal(params)
	if err != nil {
		return tgResult{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint+method, bytes.NewReader(data))
	if err != nil {
		return tgResult{}
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client.Do(req)
	if err != nil {
		return tgResult{}
	}
	defer res.Body.Close()
	var reply struct {
		tgResult
		Result json.RawMessage `json:"result"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&reply) != nil {
		return tgResult{}
	}
	if reply.OK && out != nil && json.Unmarshal(reply.Result, out) != nil {
		return tgResult{}
	}
	return reply.tgResult
}

func tgDelay(ctx context.Context, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}

// Only the event loop changes the checkpoint. The poller never acknowledges
// an update to Telegram before the loop has saved the resulting offset.
func (b *tgBot) poll(ctx context.Context, offset int64, events chan<- []tgUpdate, saved <-chan int64) {
	delay := time.Second
	connected := false
	for ctx.Err() == nil {
		var batch []tgUpdate
		res := b.call(ctx, "getUpdates", tgParams{
			"offset": offset, "timeout": 30, "limit": 20, "allowed_updates": []string{"message", "callback_query"},
		}, &batch)
		if !res.OK {
			if delay == time.Second && ctx.Err() == nil {
				connected = false
				if res.Code == http.StatusConflict {
					log.Print("Telegram: конфликт получения команд, проверьте второй экземпляр бота или вебхук")
				} else {
					log.Printf("Telegram: нет связи с API (код %d), повторяю", res.Code)
				}
			}
			if !tgDelay(ctx, max(delay, time.Duration(res.Parameters.Retry)*time.Second)) {
				return
			}
			delay = min(60*time.Second, delay*2)
			continue
		}
		if !connected {
			log.Print("Telegram: приём команд подключён")
			connected = true
		}
		delay = time.Second
		if len(batch) == 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case events <- batch:
		}
		select {
		case <-ctx.Done():
			return
		case offset = <-saved:
		}
	}
}

func (b *tgBot) save() error {
	data, err := json.Marshal(b.tgCheckpoint)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.path), ".telegram-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), b.path)
}

func (b *tgBot) checkpoint(ctx context.Context) bool {
	for b.save() != nil {
		log.Print("Telegram: не удалось сохранить состояние, обработка приостановлена")
		if !tgDelay(ctx, 10*time.Second) {
			return false
		}
	}
	return true
}

func runTelegram(ctx context.Context, h Hub, token, baseURL, portalURL, dataDir string) {
	if token == "" {
		return
	}
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	b := &tgBot{
		h:          h,
		endpoint:   strings.TrimRight(baseURL, "/") + "/bot" + token + "/",
		portal:     portalURL,
		path:       filepath.Join(dataDir, "telegram.json"),
		asking:     make(chan struct{}, 1),
		refreshing: make(chan struct{}, 1),
		client:     &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	data, err := os.ReadFile(b.path)
	if os.IsNotExist(err) {
		err = b.save()
	} else if err == nil {
		err = json.Unmarshal(data, &b.tgCheckpoint)
	}
	if err != nil {
		log.Print("Telegram: нет доступа к состоянию или оно повреждено, бот остановлен")
		return
	}
	if time.Since(time.Unix(b.Received, 0)) >= 7*24*time.Hour {
		b.Offset = 0 // Telegram randomizes the next update ID after a week of inactivity.
	}
	batch, saved := make(chan []tgUpdate), make(chan int64)
	go b.discoverMe(ctx)
	go b.poll(ctx, b.Offset, batch, saved)
	go b.menu(ctx)
	if s, ok := h.(*server); ok {
		go b.loadBriefNews(ctx)
		go b.dispatchBriefings(ctx, s)
	}
	changes := h.Updates()
	b.schedule(0)
	for {
		select {
		case <-ctx.Done():
			return
		case updates := <-batch:
			for _, u := range updates {
				if ctx.Err() != nil {
					return
				}
				if u.ID < b.Offset {
					continue
				}
				b.handle(ctx, u)
				b.Offset = u.ID + 1
				b.Received = time.Now().Unix()
				if !b.checkpoint(ctx) {
					return
				}
			}
			select {
			case saved <- b.Offset:
			case <-ctx.Done():
				return
			}
		case <-changes:
			changes = h.Updates()
			if b.Group != 0 {
				if cur := h.View(""); b.Card == 0 || cur.Revision != b.lastCardRev {
					b.schedule(tgGroupDebounce)
				}
			}
		case <-b.refresh:
			b.refresh = nil
			before := b.tgCheckpoint
			b.updateCard(ctx)
			if before != b.tgCheckpoint && !b.checkpoint(ctx) {
				return
			}
		}
	}
}

func (b *tgBot) menu(ctx context.Context) {
	privateCommands := []tgParams{
		{"command": "raid", "description": "Карточка рейда и состав"},
		{"command": "web", "description": "Штаб: Mini App / 1-клик вход"},
		{"command": "brief", "description": "Сводка перед игрой и подписка на итоги"},
		{"command": "arsenal", "description": "Подобрать комплект и список покупок под бюджет"},
		{"command": "quest", "description": "Задания + 1-клик лут/ключи"},
		{"command": "eotl", "description": "Конец пути · цепочка «На поводу»"},
		{"command": "untar", "description": "Рация в игре, нейтралитет и выходы ООН"},
		{"command": "keys", "description": "Моя ключница (добавить/убрать)"},
		{"command": "loot", "description": "Кому какой лут нужен"},
		{"command": "need", "description": "Мой список лута и находок"},
		{"command": "after", "description": "Итоги рейда (1-клик разбор)"},
		{"command": "exit", "description": "Сверить выходы"},
		{"command": "mods", "description": "Перки UNTAR (Сезон 2)"},
		{"command": "cultist", "description": "Круг культистов (350k / 400k)"},
		{"command": "status", "description": "Статус серверов BSG и базы"},
		{"command": "search", "description": "Поиск по предметам и гайдам"},
		{"command": "ask", "description": "Задать вопрос помощнику"},
		{"command": "radio", "description": "Рация на ПК · статус, обновление и подключение"},
		{"command": "squad", "description": "Состав отряда и AFK-контроль"},
		{"command": "help", "description": "Все команды и админка"},
	}
	res := b.call(ctx, "setMyCommands", tgParams{"scope": tgParams{"type": "all_private_chats"}, "commands": privateCommands}, nil)
	if res.OK {
		log.Print("Telegram: меню личных чатов обновлено")
	} else {
		log.Printf("Telegram: меню не установлено (код %d)", res.Code)
	}
	groupCommands := []tgParams{
		{"command": "raid", "description": "Обновить карточку рейда"},
		{"command": "search", "description": "Быстрый поиск: брать ли предмет?"},
		{"command": "status", "description": "Статус серверов BSG и базы"},
		{"command": "cultist", "description": "Круг культистов (350k / 400k)"},
		{"command": "untar", "description": "Рация в игре, нейтралитет и выходы ООН"},
		{"command": "plan", "description": "Общий план и выходы"},
		{"command": "loot", "description": "Кому какой лут нужен"},
		{"command": "help", "description": "Справка по командам"},
	}
	b.call(ctx, "setMyCommands", tgParams{"scope": tgParams{"type": "all_group_chats"}, "commands": groupCommands}, nil)
	// Only pin a configured stable HTTPS URL; Quick Tunnel URLs can rotate.
	menu := tgParams{"type": "commands"}
	if strings.HasPrefix(b.portal, "https://") {
		menu = tgParams{"type": "web_app", "text": "Штаб", "web_app": tgWebApp{URL: b.portalURL()}}
	}
	if res := b.call(ctx, "setChatMenuButton", tgParams{"menu_button": menu}, nil); !res.OK {
		log.Printf("Telegram: не удалось настроить кнопку Штаба (код %d)", res.Code)
	}
}

func (b *tgBot) portalURL() string { return portalLink(b.portal, filepath.Dir(b.path)) }

func (b *tgBot) schedule(delay time.Duration) {
	if b.Group != 0 && b.refresh == nil {
		b.refresh = time.After(delay)
	}
}

func (c tgChat) privateGroup() bool {
	return c.ID < 0 && (c.Type == "group" || c.Type == "supergroup") && c.Username == "" && len(c.Aliases) == 0 && c.Linked == 0
}

// Message.chat is abbreviated and can be old on a callback. Check the current
// visibility before sharing anything, including changes made on the portal.
func (b *tgBot) privateGroup(ctx context.Context, chat int64) bool {
	var current tgChat
	res := b.call(ctx, "getChat", tgParams{"chat_id": chat}, &current)
	if res.OK && current.ID == chat && current.privateGroup() {
		return true
	}
	if chat == b.Group {
		if res.OK || res.Code == http.StatusForbidden {
			b.unbind(ctx)
		} else {
			b.schedule(max(15*time.Second, time.Duration(res.Parameters.Retry)*time.Second))
		}
	}
	return false
}

func (b *tgBot) bind(ctx context.Context, chat, user int64) {
	if b.Group != 0 && b.Group != chat {
		b.send(ctx, chat, tgText("Сначала отключи прежнюю группу: /unbind в личке."))
		return
	}
	var admins []struct {
		User tgUser `json:"user"`
	}
	res := b.call(ctx, "getChatAdministrators", tgParams{"chat_id": chat}, &admins)
	if res.OK {
		for _, a := range admins {
			if a.User.ID == user {
				b.Group = chat
				b.schedule(0)
				return
			}
		}
	}
	b.send(ctx, chat, tgText("Не удалось подтвердить, что ты администратор группы."))
}

func (b *tgBot) unbind(ctx context.Context) {
	if b.Card != 0 {
		b.edit(ctx, b.Group, b.Card, tgText("Штаб отключён."))
	}
	b.Group, b.Card, b.refresh, b.lastCardRev = 0, 0, nil, 0
}

func (b *tgBot) updateCard(ctx context.Context) {
	if !b.privateGroup(ctx, b.Group) {
		return
	}
	cur := b.h.View("")
	card := b.raidPanel(cur, true)
	var res tgResult
	if b.Card != 0 {
		res = b.edit(ctx, b.Group, b.Card, card)
		if res.OK || strings.Contains(res.Description, "message is not modified") {
			b.lastCardRev = cur.Revision
			return
		}
		if res.Code == 400 && (strings.Contains(res.Description, "message to edit not found") || strings.Contains(res.Description, "message can't be edited")) {
			b.Card = 0
		}
	}
	if b.Card == 0 {
		b.Card, res = b.send(ctx, b.Group, card)
		if res.OK {
			b.lastCardRev = cur.Revision
		}
	}
	if !res.OK {
		b.schedule(max(15*time.Second, time.Duration(res.Parameters.Retry)*time.Second))
	}
}
