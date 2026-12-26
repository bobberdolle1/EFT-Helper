package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

type tgRecordedCall struct {
	Method string
	Body   map[string]any
}

type tgFakeAPI struct {
	mu      sync.Mutex
	calls   []tgRecordedCall
	nextMsg int
	botUser string
	groupID int64
	srv     *httptest.Server
}

func newFakeTelegramAPI(t *testing.T, botUser string) *tgFakeAPI {
	t.Helper()
	api := &tgFakeAPI{nextMsg: 100, botUser: botUser}
	api.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]

		api.mu.Lock()
		api.calls = append(api.calls, tgRecordedCall{Method: method, Body: body})
		msgID := api.nextMsg
		if method == "sendMessage" {
			api.nextMsg++
		}
		botUser := api.botUser
		groupID := api.groupID
		api.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "getMe":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":         777,
					"is_bot":     true,
					"first_name": "Shtab",
					"username":   botUser,
				},
			})
		case "getChat":
			chatID := groupID
			if v, ok := body["chat_id"].(float64); ok {
				chatID = int64(v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"id":   chatID,
					"type": "supergroup",
				},
			})
		case "sendMessage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"result": map[string]any{
					"message_id": msgID,
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		}
	}))
	t.Cleanup(api.srv.Close)
	return api
}

func (a *tgFakeAPI) reset() {
	a.mu.Lock()
	a.calls = nil
	a.mu.Unlock()
}

func (a *tgFakeAPI) lastCall(method string) *tgRecordedCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := len(a.calls) - 1; i >= 0; i-- {
		if a.calls[i].Method == method {
			cp := a.calls[i]
			return &cp
		}
	}
	return nil
}

func (a *tgFakeAPI) allCalls(method string) []tgRecordedCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []tgRecordedCall
	for _, c := range a.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func newTestBot(t *testing.T, s *server, api *tgFakeAPI, portal string) *tgBot {
	t.Helper()
	return &tgBot{
		h:          s,
		endpoint:   api.srv.URL + "/botTEST/",
		portal:     portal,
		path:       filepath.Join(t.TempDir(), "telegram.json"),
		asking:     make(chan struct{}, 1),
		refreshing: make(chan struct{}, 1),
		client:     api.srv.Client(),
	}
}

func dmMessageUpdate(uid int64, name, text string) tgUpdate {
	return tgUpdate{
		ID: 1,
		Message: tgMessage{
			ID:   10,
			Chat: tgChat{ID: uid, Type: "private"},
			From: tgUser{ID: uid, First: name},
			Text: text,
		},
	}
}

func groupMessageUpdate(chatID, uid int64, name, text string) tgUpdate {
	return tgUpdate{
		ID: 1,
		Message: tgMessage{
			ID:   11,
			Chat: tgChat{ID: chatID, Type: "supergroup"},
			From: tgUser{ID: uid, First: name},
			Text: text,
		},
	}
}

func dmCallbackUpdate(uid int64, name string, msgID int, data string) tgUpdate {
	return tgUpdate{
		ID: 2,
		Callback: tgCallback{
			ID:   "cb-1",
			From: tgUser{ID: uid, First: name},
			Message: tgMessage{
				ID:   msgID,
				Chat: tgChat{ID: uid, Type: "private"},
			},
			Data: data,
		},
	}
}

func groupCallbackUpdate(chatID, uid int64, name string, msgID int, data string) tgUpdate {
	return tgUpdate{
		ID: 3,
		Callback: tgCallback{
			ID:   "cb-grp",
			From: tgUser{ID: uid, First: name},
			Message: tgMessage{
				ID:   msgID,
				Chat: tgChat{ID: chatID, Type: "supergroup"},
			},
			Data: data,
		},
	}
}

func findButtonData(panel tgPanel, textContains string) string {
	for _, row := range panel.rows {
		for _, btn := range row {
			if strings.Contains(btn.Text, textContains) {
				return btn.Data
			}
		}
	}
	return ""
}

func extractInlineKeyboard(t *testing.T, body map[string]any) [][]map[string]any {
	t.Helper()
	rm, ok := body["reply_markup"].(map[string]any)
	if !ok {
		return nil
	}
	rawRows, ok := rm["inline_keyboard"].([]any)
	if !ok {
		return nil
	}
	var rows [][]map[string]any
	for _, rr := range rawRows {
		rowSlice, _ := rr.([]any)
		var row []map[string]any
		for _, rb := range rowSlice {
			if bm, ok := rb.(map[string]any); ok {
				row = append(row, bm)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func TestTelegramInviteToMiniApp(t *testing.T) {
	s, lead, _ := squad(t)
	s.botToken = "test-bot"
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	code, err := s.Invite(lead)
	if err != nil {
		t.Fatal(err)
	}
	b.handle(context.Background(), dmMessageUpdate(101, "Грач", "/start "+code))
	welcome := api.lastCall("sendMessage")
	if welcome == nil || !strings.Contains(welcome.Body["text"].(string), "/web") {
		t.Fatal("new squadmate has no way to discover /web from the invitation")
	}

	h := s.handler()
	body, _ := json.Marshal(map[string]string{"initData": signMiniAppInitData(s.botToken, 101, "Грач", time.Now())})
	login := httptest.NewRequest("POST", "https://shtab.example.com/api/auth/telegram", strings.NewReader(string(body)))
	login.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, login)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly ||
		!cookies[0].Partitioned || cookies[0].SameSite != http.SameSiteNoneMode {
		t.Fatal("Mini App session cannot persist in the Telegram Web iframe")
	}
	req := httptest.NewRequest("GET", "https://shtab.example.com/api/me", nil)
	req.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var info struct {
		Authenticated bool
		State         State
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || !info.Authenticated ||
		tgPlayer(info.State).Name != "Грач" || info.State.Admin {
		t.Fatal("Mini App did not reopen the invited player's profile")
	}
	logout := httptest.NewRequest("POST", "https://shtab.example.com/api/logout", strings.NewReader("{}"))
	logout.Header.Set("Content-Type", "application/json")
	logout.Header.Set("Origin", "https://web.telegram.org")
	logout.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, logout)
	if w.Code != http.StatusForbidden {
		t.Fatal("framing the Mini App must not authorize cross-origin actions")
	}
}

func TestTelegramManualExitAndSeasonChange(t *testing.T) {
	s, lead, _ := squad(t)
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	ctx := context.Background()
	move(t, s, lead, Action{Kind: "join", On: true})
	// A location with no verified image or exits must still be playable.
	s.cat.Maps = append(s.cat.Maps, Location{ID: "manual", Name: "Без схемы", Exits: []Exit{}})
	move(t, s, lead, Action{Kind: "map", Value: "manual"})
	st := move(t, s, lead, Action{Kind: "launch"})
	for _, panel := range []tgPanel{tgMaps(st, s.Catalog()), b.raidPanel(st, true), tgExits(st, 0)} {
		if !strings.Contains(panel.text, "/exit add") || strings.Contains(panel.text, "/pin") ||
			findButtonData(panel, "Есть:") != "" || findButtonData(panel, "Уехала") != "" {
			t.Fatalf("misleading panel without verified map data: %s", panel.text)
		}
	}
	b.handle(ctx, dmMessageUpdate(99, "Ветер", "/exit add Точка эвакуации"))
	panel := tgExits(s.View(lead), 0)
	data := findButtonData(panel, "Есть: Точка эвакуации")
	if data == "" {
		t.Fatal("no confirmation button for manually added exit")
	}
	b.handle(ctx, dmCallbackUpdate(99, "Ветер", 50, data))
	if exits := s.View(lead).Raid.Exits; len(exits) != 1 || exits[0].Verdict != "yes" {
		t.Fatalf("manual confirmation failed: %+v", exits)
	}

	dead := findButtonData(b.raidPanel(st, false), "Погиб")
	if dead == "" {
		t.Fatal("missing outcome button in active raid")
	}
	if _, err := s.WipeSeason(lead); err != nil {
		t.Fatal(err)
	}
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "launch"})
	b.handle(ctx, dmCallbackUpdate(99, "Ветер", 50, dead))
	if tgPlayer(s.View(lead)).Status != "alive" {
		t.Fatal("old season button changed the new raid with the same number")
	}
}

func TestTelegramStaleSettleCannotSpendNewFinding(t *testing.T) {
	s, lead, buddy := squad(t)
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "launch"})
	move(t, s, lead, Action{Kind: "need", Value: "Бинт", Count: 3})
	st := move(t, s, lead, Action{Kind: "found", Value: "Бинт", Count: 1})
	data := findButtonData(tgNeeds(st, true, 0), "Вынес 1: Бинт")
	move(t, s, buddy, Action{Kind: "goal", Value: "Ключ"})
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 20, data))
	move(t, s, lead, Action{Kind: "found", Value: "Бинт", Count: 1})
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 20, data))
	if n := tgPlayer(s.View(lead)).Needs[0]; n.Found != 1 || n.Count != 2 {
		t.Fatalf("old settlement overwrote the new finding: %+v", n)
	}
}

func TestTelegramGroupVisibility(t *testing.T) {
	for _, c := range []tgChat{
		{ID: -42, Type: "supergroup", Username: "public"},
		{ID: -42, Type: "supergroup", Aliases: []string{"alternate"}},
		{ID: -42, Type: "supergroup", Linked: -100},
		{ID: -42, Type: "channel"},
		{ID: 42, Type: "private"},
	} {
		if c.privateGroup() {
			t.Errorf("unsafe squad chat accepted: %+v", c)
		}
	}
	if !(tgChat{ID: -42, Type: "supergroup"}).privateGroup() {
		t.Error("closed supergroup rejected")
	}
}

func TestTelegramOldFindingCannotSettleDifferentItem(t *testing.T) {
	s := State{Me: "a", Revision: 51, Raid: Raid{Number: 37, Active: true}, Players: []Player{
		{ID: "a", Joined: true, Needs: []Need{{Item: "Ключ", Count: 1, Found: 1}, {Item: "Бинт", Count: 2, Found: 1}}},
	}}
	p := tgNeeds(s, true, 0)
	var click string
	for _, row := range p.rows {
		for _, button := range row {
			if strings.Contains(button.Text, "Ключ") && strings.HasPrefix(button.Text, "Вынес") {
				click = button.Data
			}
		}
	}
	if op, _, _ := tgOperation(s, click); op == "" {
		t.Fatal("could not settle a current finding")
	}
	if err := s.apply(Catalog{}, "a", false, Action{Raid: 37, Kind: "settle", Value: "Ключ", Count: 1}); err != nil {
		t.Fatal(err)
	}
	s.Revision++
	if op, _, _ := tgOperation(s, click); op != "" {
		t.Error("a repeated click can settle the next item")
	}
	s.Revision--
	s.Raid.Number++
	if op, _, _ := tgOperation(s, click); op != "" {
		t.Error("old finding accepted in a different raid")
	}
}

func TestTelegramClipUTF16(t *testing.T) {
	prefix := strings.Repeat("я", 4095)
	text := tgClip(prefix+"\U00010400", 4096)
	if !utf8.ValidString(text) || len(utf16.Encode([]rune(text))) > 4096 || !strings.HasPrefix(text, prefix) {
		t.Fatal("Telegram text lost its prefix or exceeded its UTF-16 limit")
	}
}

func TestTelegramConcurrentCallbacksNoGlobalRevisionKickback(t *testing.T) {
	s, lead, buddy := squad(t)
	api := newFakeTelegramAPI(t, "my_squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")

	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, buddy, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "launch"})

	// Render /exit panel for lead at current revision.
	leadState := s.View(lead)
	exitPanel := tgExits(leadState, 0)
	if len(leadState.Raid.Exits) == 0 {
		t.Fatal("expected exits on default map")
	}
	firstExit := leadState.Raid.Exits[0].Name
	yesData := findButtonData(exitPanel, "Есть: "+firstExit)
	if yesData == "" {
		t.Fatalf("missing confirm button for %s", firstExit)
	}
	if len(yesData) > 64 {
		t.Fatalf("callback_data exceeds 64 bytes: %d (%q)", len(yesData), yesData)
	}

	// Teammate makes multiple concurrent edits bumping global Revision!
	move(t, s, buddy, Action{Kind: "hostile", On: true})
	move(t, s, buddy, Action{Kind: "goal", Value: "Найти ключ"})
	move(t, s, buddy, Action{Kind: "confirm", Value: firstExit, On: true})
	if s.View(lead).Revision <= leadState.Revision {
		t.Fatal("expected global revision to advance")
	}

	// Lead taps the earlier button from /exit: MUST succeed AND stay on /exit (NOT kick to /raid)!
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 55, yesData))

	after := s.View(lead)
	me := player(after, lead)
	if me == nil || len(me.Exits) == 0 || me.Exits[0] != firstExit {
		t.Fatalf("lead exit confirm rejected on concurrent teammate revision bump: exits=%v", me.Exits)
	}
	editCall := api.lastCall("editMessageText")
	if editCall == nil {
		t.Fatal("expected editMessageText after callback")
	}
	editText, _ := editCall.Body["text"].(string)
	if !strings.Contains(editText, "Сверь список в игре") {
		t.Errorf("DM user kicked out of /exit sub-panel! got text:\n%s", editText)
	}

	// Destructive/global op (next raid reset) MUST still enforce global revision!
	nextPanel := tgNextPanel(s.View(lead))
	resetData := findButtonData(nextPanel, "Начать новый сбор")
	if resetData == "" {
		t.Fatal("missing reset button")
	}
	move(t, s, buddy, Action{Kind: "status", Value: "out"}) // bumps global revision
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 56, resetData))
	if s.View(lead).Raid.Number != 1 {
		t.Fatal("stale global reset button should NOT have advanced raid number")
	}
	// Stale reset click must re-render /next sub-panel, not kick to /raid.
	staleEdit := api.lastCall("editMessageText")
	if staleEdit == nil || !strings.Contains(staleEdit.Body["text"].(string), "Новый сбор") {
		t.Errorf("stale reset click should stay on /next panel, got: %+v", staleEdit)
	}

	// Now advance to Raid #2 legitimately; old Raid #1 exit button MUST be rejected!
	move(t, s, lead, Action{Kind: "next"})
	if s.View(lead).Raid.Number != 2 {
		t.Fatal("expected raid 2")
	}
	if op, _, _ := tgOperation(s.View(lead), yesData); op != "" {
		t.Errorf("stale button from Raid #1 was accepted in Raid #2: op=%q", op)
	}
}

func TestTelegramQuestPreservesPaginationAndBundle(t *testing.T) {
	s, lead, _ := squad(t)
	api := newFakeTelegramAPI(t, "my_squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")

	cat := s.Catalog()
	// Open /quest page 1 (second page, 5 items per page).
	st := s.View(lead)
	if findButtonData(tgQuests(st, cat, 0, "операция водолей"), "Водолей") == "" {
		t.Fatal("Russian quest search required typographic quotation marks")
	}
	qPanel := tgQuests(st, cat, 1, "")
	if len(qPanel.rows) == 0 {
		t.Fatal("expected quest rows on page 1")
	}

	// Find a quest button on page 1 and open its guide detail card.
	var guideData string
	for _, row := range qPanel.rows {
		for _, btn := range row {
			if strings.Contains(btn.Data, ":guide ") {
				guideData = btn.Data
				break
			}
		}
		if guideData != "" {
			break
		}
	}
	if guideData == "" {
		t.Fatal("missing guide button on page 1")
	}
	if !strings.HasSuffix(guideData, " 1") {
		t.Fatalf("expected guide callback to encode page 1, got %q", guideData)
	}

	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 77, guideData))
	editCall := api.lastCall("editMessageText")
	if editCall == nil {
		t.Fatal("expected guide card edit")
	}
	rows := extractInlineKeyboard(t, editCall.Body)
	var taskData, backData string
	for _, row := range rows {
		for _, btn := range row {
			cb, _ := btn["callback_data"].(string)
			if strings.Contains(cb, ":task ") {
				taskData = cb
			}
			if strings.Contains(cb, ":quest ") {
				backData = cb
			}
		}
	}
	if taskData == "" || !strings.HasSuffix(taskData, " 1") {
		t.Fatalf("expected task toggle button to carry page 1, got %q", taskData)
	}
	if backData == "" || !strings.HasSuffix(backData, " 1") {
		t.Fatalf("expected back-to-quests button to carry page 1, got %q", backData)
	}

	// Toggle the quest and verify the re-rendered /quest list stays on page 1 (shows "‹ Назад" -> quest 0)!
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 77, taskData))
	afterEdit := api.lastCall("editMessageText")
	if afterEdit == nil {
		t.Fatal("expected edit after task toggle")
	}
	afterRows := extractInlineKeyboard(t, afterEdit.Body)
	hasPrevPage := false
	for _, row := range afterRows {
		for _, btn := range row {
			cb, _ := btn["callback_data"].(string)
			if strings.HasSuffix(cb, ":quest 0") {
				hasPrevPage = true
			}
		}
	}
	if !hasPrevPage {
		t.Fatalf("after toggling quest on page 1, /quest was reset to page 0! keyboard=%+v", afterRows)
	}

	// Test 1-click "Взять + лут/ключи" (add_quest_bundle) on a quest with built-in needs/keys ("aquarius").
	var aq Guide
	for _, g := range cat.Guides {
		if g.ID == "aquarius" {
			aq = g
			break
		}
	}
	if aq.ID == "" {
		t.Fatal("builtin quest aquarius missing")
	}
	gp := tgGuidePanel(s.View(lead), aq, 1)
	bundleData := findButtonData(gp, "Взять + лут/ключи")
	if bundleData == "" {
		t.Fatal("expected 1-click 'Взять + лут/ключи' button for aquarius")
	}
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 78, bundleData))
	me := player(s.View(lead), lead)
	if len(me.Needs) == 0 || len(me.KeyList) == 0 {
		t.Fatalf("add_quest_bundle did not add needs & keys: needs=%+v keys=%+v", me.Needs, me.KeyList)
	}
	move(t, s, lead, Action{Kind: "done", Value: aq.ID, On: true})
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 78, bundleData))
	if len(tgPlayer(s.View(lead)).Done) != 1 {
		t.Fatal("stale loot button reopened a completed quest")
	}
}

func TestTelegramSelectiveProtectContentAndMiniAppWeb(t *testing.T) {
	s, lead, _ := squad(t)
	api := newFakeTelegramAPI(t, "untar_squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	move(t, s, lead, Action{Kind: "need", Value: "Аптечка Salewa", Count: 2, On: true})

	// 1. /web on HTTPS MUST have protect_content=true, Mini App web_app button, magic link, and <code> block.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/web"))
	webCall := api.lastCall("sendMessage")
	if webCall == nil {
		t.Fatal("expected /web sendMessage")
	}
	if prot, _ := webCall.Body["protect_content"].(bool); !prot {
		t.Error("/web must set protect_content=true")
	}
	webText, _ := webCall.Body["text"].(string)
	if !strings.Contains(webText, "https://shtab.example.com/#code=") || !strings.Contains(webText, "<code>") {
		t.Errorf("/web text missing magic link or <code> block:\n%s", webText)
	}
	webRows := extractInlineKeyboard(t, webCall.Body)
	hasWebApp := false
	for _, row := range webRows {
		for _, btn := range row {
			if wa, ok := btn["web_app"].(map[string]any); ok {
				if wa["url"] == "https://shtab.example.com" {
					hasWebApp = true
				}
			}
		}
	}
	if !hasWebApp {
		t.Fatalf("/web on HTTPS missing Mini App web_app button: %+v", webRows)
	}

	// 2. /web on HTTP MUST NOT attach web_app button, still protect_content=true.
	httpBot := newTestBot(t, s, api, "http://127.0.0.1:8765")
	api.reset()
	httpBot.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/web"))
	httpWebCall := api.lastCall("sendMessage")
	for _, row := range extractInlineKeyboard(t, httpWebCall.Body) {
		for _, btn := range row {
			if _, ok := btn["web_app"]; ok {
				t.Fatal("HTTP /web must NOT include Telegram web_app button")
			}
		}
	}

	// Secret-bearing replies must be protected; opening radio status must not rotate credentials.
	for _, cmd := range []string{"/invite", "/invite multi", "/radio new"} {
		api.reset()
		b.handle(context.Background(), dmMessageUpdate(99, "Ветер", cmd))
		call := api.lastCall("sendMessage")
		if call == nil {
			t.Fatalf("%s produced no sendMessage", cmd)
		}
		if prot, _ := call.Body["protect_content"].(bool); !prot {
			t.Errorf("%s must have protect_content=true", cmd)
		}
		if cmd == "/radio new" {
			var bridge, token string
			for _, row := range extractInlineKeyboard(t, call.Body) {
				for _, btn := range row {
					copyData, _ := btn["copy_text"].(map[string]any)
					text, _ := copyData["text"].(string)
					if strings.Contains(text, "bridge.ps1") {
						bridge = text
					} else if text != "" {
						token = text
					}
				}
			}
			if !strings.Contains(bridge, `-File .\bridge.ps1 -PortalUrl 'https://shtab.example.com'`) ||
				s.whoRadio(token) != lead || strings.Contains(bridge, token) {
				t.Fatal("expected usable commands with a separate personal token outside PowerShell history")
			}
			b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/radio"))
			panel := api.lastCall("sendMessage")
			status, _ := panel.Body["text"].(string)
			if s.whoRadio(token) != lead || !strings.Contains(status, "Radio.cmd") || strings.Contains(status, token) {
				t.Fatal("opening the updater should offer migration without replacing or displaying the credential")
			}
			b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/radio revok"))
			if s.whoRadio(token) != lead {
				t.Fatal("mistyped command invalidated the active radio token")
			}
		}
	}
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/invite revoke"))
	if call := api.lastCall("sendMessage"); call == nil || call.Body["protect_content"] != nil {
		t.Errorf("/invite revoke should not set protect_content: %+v", call)
	}

	// 4. Regular messages (/search, /status, /cultist, /plan, /raid) MUST NOT set protect_content!
	// Avoid live network call in /status by seeding BSG cache.
	s.bsgCache.mu.Lock()
	s.bsgCache.status = "online"
	s.bsgCache.message = "OK"
	s.bsgCache.checked = time.Now()
	s.bsgCache.mu.Unlock()

	for _, cmd := range []string{"/search Салева", "/status", "/cultist", "/plan", "/raid"} {
		api.reset()
		b.handle(context.Background(), dmMessageUpdate(99, "Ветер", cmd))
		call := api.lastCall("sendMessage")
		if call == nil {
			t.Fatalf("%s produced no sendMessage", cmd)
		}
		if prot, _ := call.Body["protect_content"].(bool); prot {
			t.Errorf("%s must NOT set protect_content=true so players can forward answers", cmd)
		}
	}
}

func TestTelegramDynamicBotUsername(t *testing.T) {
	s, _, _ := squad(t)
	api := newFakeTelegramAPI(t, "CustomUntarBot")
	b := newTestBot(t, s, api, "https://shtab.example.com")

	// Startup getMe discovery updates BOTH bot and store.SetBotUsername!
	b.discoverMe(context.Background())
	if got := s.BotUsername(); got != "CustomUntarBot" {
		t.Fatalf("store.BotUsername() = %q, want CustomUntarBot", got)
	}
	if got := b.botUsername(); got != "CustomUntarBot" {
		t.Fatalf("b.botUsername() = %q, want CustomUntarBot", got)
	}

	// /invite link must use discovered @username, NEVER hardcoded efthelper_bot.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/invite"))
	invCall := api.lastCall("sendMessage")
	invText, _ := invCall.Body["text"].(string)
	if !strings.Contains(invText, "https://t.me/CustomUntarBot?start=") || strings.Contains(invText, "efthelper_bot") {
		t.Fatalf("invite link did not use dynamic username:\n%s", invText)
	}

	// Slash command addressed to @CustomUntarBot works; addressed to @other_bot is ignored.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/plan@CustomUntarBot"))
	if api.lastCall("sendMessage") == nil {
		t.Error("/plan@CustomUntarBot was ignored")
	}
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/plan@efthelper_bot"))
	if api.lastCall("sendMessage") != nil {
		t.Error("/plan@efthelper_bot should be ignored when bot username is CustomUntarBot")
	}
}

func TestTelegramStructuredKeysAndAfterBatchSettle(t *testing.T) {
	s, lead, _ := squad(t)
	api := newFakeTelegramAPI(t, "my_squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")

	// /keys + adds without overwriting; /keys - removes only that key.
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/keys +Меченка"))
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/keys +Комната 206"))
	keys := player(s.View(lead), lead).KeyList
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys after two /keys + commands, got %v", keys)
	}
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/keys -Меченка"))
	keys = player(s.View(lead), lead).KeyList
	if len(keys) != 1 || keys[0] != "Комната 206" {
		t.Fatalf("expected only Комната 206 after /keys -Меченка, got %v", keys)
	}

	// Assign a quest with a key ("mole" -> TerraGroup key), open /keys, verify chip remove & suggested add.
	move(t, s, lead, Action{Kind: "task", Value: "mole", On: true})
	kPanel := tgKeys(s.View(lead), s.Catalog(), 0)
	addSuggested := findButtonData(kPanel, "+ 🔑")
	if addSuggested == "" {
		t.Fatalf("expected suggested quest key button in /keys, text:\n%s", kPanel.text)
	}
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 81, addSuggested))
	if len(player(s.View(lead), lead).KeyList) != 2 {
		t.Fatalf("1-tap suggested key add failed: %v", player(s.View(lead), lead).KeyList)
	}
	// Verify callback stayed in /keys sub-panel.
	if edit := api.lastCall("editMessageText"); edit == nil || !strings.Contains(edit.Body["text"].(string), "ключница") {
		t.Errorf("kadd did not stay on /keys panel: %+v", edit)
	}

	// Test 1-click remove chip in /keys.
	kPanel2 := tgKeys(s.View(lead), s.Catalog(), 0)
	delChip := findButtonData(kPanel2, "✕ Комната 206")
	if delChip == "" {
		t.Fatal("missing 1-tap remove chip for Комната 206")
	}
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 81, delChip))
	for _, k := range player(s.View(lead), lead).KeyList {
		if k == "Комната 206" {
			t.Fatal("1-tap remove chip did not remove Комната 206")
		}
	}

	// Test /after batch settle_all:
	// Case 1: Dead WITH Epsilon X (enhanced-secure-container -> FIRPouch) preserves FIR found, resets non-FIR.
	move(t, s, lead, Action{Kind: "set_modifiers", Items: []string{"enhanced-secure-container", "no-flea-market"}})
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "launch"})
	move(t, s, lead, Action{Kind: "need", Value: "Газоанализатор", Count: 2, On: true})
	move(t, s, lead, Action{Kind: "need", Value: "Маркер MS2000", Count: 2, On: false})
	move(t, s, lead, Action{Kind: "found", Value: "Газоанализатор", Count: 1})
	move(t, s, lead, Action{Kind: "found", Value: "Маркер MS2000", Count: 1})

	afterPanel := tgNeeds(s.View(lead), true, 0)
	if !strings.Contains(afterPanel.text, "Epsilon X") {
		t.Errorf("expected FIRPouch note in /after text:\n%s", afterPanel.text)
	}
	deadBatch := findButtonData(afterPanel, "Погиб — сбросить")
	if deadBatch == "" {
		t.Fatal("missing 'Погиб — сбросить' batch button in /after")
	}
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 82, deadBatch))
	me := player(s.View(lead), lead)
	if me.Status != "dead" {
		t.Errorf("expected status dead after settle_all dead, got %q", me.Status)
	}
	for _, n := range me.Needs {
		if n.Item == "Газоанализатор" && n.Found != 1 {
			t.Errorf("FIR item found should be preserved with FIRPouch, got %d", n.Found)
		}
		if n.Item == "Маркер MS2000" && n.Found != 0 {
			t.Errorf("non-FIR item found should be reset on dead, got %d", n.Found)
		}
	}

	// Case 2: Survived batch settles all remaining Found into Count!
	move(t, s, lead, Action{Kind: "status", Value: "alive"})
	move(t, s, lead, Action{Kind: "found", Value: "Маркер MS2000", Count: 2})
	survBatch := findButtonData(tgNeeds(s.View(lead), true, 0), "Вышел — зачесть всё")
	if survBatch == "" {
		t.Fatal("missing 'Вышел — зачесть всё' batch button")
	}
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 82, survBatch))
	me = player(s.View(lead), lead)
	if me.Status != "out" {
		t.Errorf("expected status out after settle_all survived, got %q", me.Status)
	}
	if len(me.Needs) != 1 || me.Needs[0].Item != "Газоанализатор" || me.Needs[0].Count != 1 || me.Needs[0].Found != 0 {
		t.Fatalf("unexpected needs after settle_all survived: %+v", me.Needs)
	}
}

func TestTelegramGroupKeyboardCompactAndGroupSearchStatus(t *testing.T) {
	s, lead, buddy := squad(t)
	api := newFakeTelegramAPI(t, "my_squad_bot")
	api.groupID = -100500
	b := newTestBot(t, s, api, "https://shtab.example.com")
	b.Group = -100500
	b.Card = 200

	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, buddy, Action{Kind: "join", On: true})
	move(t, s, buddy, Action{Kind: "need", Value: "Salewa", Count: 3, On: true})
	// Add many exits to ensure mid-raid group keyboard stays <= 5 rows!
	for _, ex := range []struct{ name, kind string }{
		{"Машина Дормс", "car"},
		{"Выход А", "normal"},
		{"Выход Б", "normal"},
		{"Выход В", "normal"},
		{"Выход Г", "normal"},
		{"Выход Д", "normal"},
		{"Выход Е", "normal"},
		{"Выход Ж", "normal"},
	} {
		move(t, s, lead, Action{Kind: "addExit", Value: ex.name, Extra: ex.kind})
	}
	move(t, s, lead, Action{Kind: "launch"})

	card := b.raidPanel(s.View(""), true)
	if len(card.rows) > 5 {
		t.Fatalf("mid-raid group keyboard too tall: %d rows (want <= 5)", len(card.rows))
	}
	// Tap a group exit button -> immediate editMessageText without waiting for debounce!
	var groupExitData string
	for _, row := range card.rows {
		for _, btn := range row {
			if strings.Contains(btn.Data, ":yes ") {
				groupExitData = btn.Data
				break
			}
		}
		if groupExitData != "" {
			break
		}
	}
	if groupExitData == "" {
		t.Fatal("missing group exit confirm button")
	}
	api.reset()
	b.handle(context.Background(), groupCallbackUpdate(-100500, 99, "Ветер", 200, groupExitData))
	if api.lastCall("editMessageText") == nil {
		t.Fatal("expected immediate group card editMessageText on callback")
	}

	// /search in group chat works concisely and WITHOUT protect_content!
	api.reset()
	b.handle(context.Background(), groupMessageUpdate(-100500, 99, "Ветер", "/search Салева"))
	searchCall := api.lastCall("sendMessage")
	if searchCall == nil {
		t.Fatal("/search in group returned nothing")
	}
	searchText, _ := searchCall.Body["text"].(string)
	if !strings.Contains(searchText, "Дым") || strings.Contains(searchText, "только в личке") {
		t.Errorf("unexpected group /search output:\n%s", searchText)
	}
	if prot, _ := searchCall.Body["protect_content"].(bool); prot {
		t.Error("group /search must not set protect_content")
	}

	// /status in group chat returns concise BSG/catalog/radio status (not /raid card)!
	s.bsgCache.mu.Lock()
	s.bsgCache.status = "online"
	s.bsgCache.message = "All good"
	s.bsgCache.checked = time.Now()
	s.bsgCache.mu.Unlock()
	api.reset()
	b.handle(context.Background(), groupMessageUpdate(-100500, 99, "Ветер", "/status"))
	statusCall := api.lastCall("sendMessage")
	if statusCall == nil {
		t.Fatal("/status in group returned nothing")
	}
	statusText, _ := statusCall.Body["text"].(string)
	if !strings.Contains(statusText, "BSG") || !strings.Contains(statusText, "Радио онлайн") {
		t.Errorf("unexpected group /status output:\n%s", statusText)
	}
}

func TestTelegramModsWipeAndAdminAFK(t *testing.T) {
	s, lead, buddy := squad(t)
	api := newFakeTelegramAPI(t, "my_squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")

	// 1. /mods toggle keeps user on /mods sub-panel.
	modsPanel := tgModsPanel(s.View(lead), b.modifiers(), b.portalURL())
	noFleaData := findButtonData(modsPanel, "Неработающая барахолка")
	if noFleaData == "" {
		t.Fatal("missing no-flea quick toggle in /mods")
	}
	api.reset()
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 90, noFleaData))
	if !player(s.View(lead), lead).ModifierFlags.NoFlea {
		t.Fatal("expected NoFlea flag after /mods toggle")
	}
	if edit := api.lastCall("editMessageText"); edit == nil || !strings.Contains(edit.Body["text"].(string), "Модификаторы UNTAR") {
		t.Errorf("/mods toggle did not stay on /mods panel: %+v", edit)
	}

	// 2. Admin /afk <name> benches teammate via Action.Target, and 1-tap RecommendedMap button works.
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, buddy, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "task", Value: "watch", On: true}) // Customs task -> RecommendedMap="customs"
	st := s.View(lead)
	if st.Raid.RecommendedMap != "customs" {
		t.Fatalf("expected recommendedMap=customs, got %q", st.Raid.RecommendedMap)
	}
	recBtn := findButtonData(b.raidPanel(st, false), "Карта по пересечению")
	if recBtn == "" {
		t.Fatal("missing 1-tap RecommendedMap button in /raid")
	}
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 91, recBtn))
	if s.View(lead).Raid.Map != "customs" {
		t.Fatalf("expected map switched to customs, got %q", s.View(lead).Raid.Map)
	}

	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/afk Дым"))
	if player(s.View(lead), buddy).Joined {
		t.Fatal("/afk Дым did not bench AFK teammate")
	}

	// 3. /wipe two-step confirmation preserves squad members & advances SeasonID!
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/wipe"))
	wipeMsg := api.lastCall("sendMessage")
	if wipeMsg == nil {
		t.Fatal("/wipe returned no confirmation message")
	}
	var confirmData string
	for _, row := range extractInlineKeyboard(t, wipeMsg.Body) {
		for _, btn := range row {
			if cb, _ := btn["callback_data"].(string); strings.Contains(cb, ":wipec ") {
				confirmData = cb
			}
		}
	}
	if confirmData == "" {
		t.Fatal("missing two-step wipe confirmation button")
	}
	if s.View(lead).SeasonID != 1 {
		t.Fatal("season should not wipe before confirmation click")
	}
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 92, confirmData))
	wiped := s.View(lead)
	if wiped.SeasonID != 2 {
		t.Fatalf("expected SeasonID=2 after wipe confirm, got %d", wiped.SeasonID)
	}
	if len(wiped.Players) != 2 {
		t.Fatalf("wipe must preserve squad members, got %d", len(wiped.Players))
	}
	if len(player(wiped, lead).Modifiers) != 0 || len(player(wiped, lead).Tasks) != 0 {
		t.Fatal("wipe must reset player tasks and modifiers")
	}
	// Re-clicking stale Season 1 wipe confirmation must NOT wipe Season 2!
	b.handle(context.Background(), dmCallbackUpdate(99, "Ветер", 92, confirmData))
	if s.View(lead).SeasonID != 2 {
		t.Fatal("re-clicking stale wipe confirmation wiped Season 2")
	}
}

type fakeRefreshHub struct {
	*server
	called chan struct{}
}

func (f *fakeRefreshHub) RefreshCatalog(ctx context.Context) (string, int, int, error) {
	select {
	case f.called <- struct{}{}:
	default:
	}
	return "UNTAR Control · test", 4200, 128, nil
}

func TestTelegramRefreshCultistAndMenu(t *testing.T) {
	s, _, _ := squad(t)
	api := newFakeTelegramAPI(t, "untar_v21_bot")
	fh := &fakeRefreshHub{server: s, called: make(chan struct{}, 1)}
	b := &tgBot{
		h:          fh,
		endpoint:   api.srv.URL + "/botTEST/",
		portal:     "https://shtab.example.com",
		path:       filepath.Join(t.TempDir(), "telegram.json"),
		asking:     make(chan struct{}, 1),
		refreshing: make(chan struct{}, 1),
		client:     api.srv.Client(),
	}

	// Non-admin cannot run /refresh.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(100, "Дым", "/refresh"))
	if call := api.lastCall("sendMessage"); call == nil || !strings.Contains(call.Body["text"].(string), "командир") {
		t.Errorf("non-admin /refresh should be rejected: %+v", call)
	}

	// Admin /refresh runs async refresh and reports season + counts.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/refresh"))
	select {
	case <-fh.called:
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshCatalog was not invoked")
	}
	// Wait briefly for the async completion sendMessage.
	deadline := time.Now().Add(2 * time.Second)
	foundResult := false
	for time.Now().Before(deadline) {
		for _, c := range api.allCalls("sendMessage") {
			if txt, _ := c.Body["text"].(string); strings.Contains(txt, "4200") && strings.Contains(txt, "128") {
				foundResult = true
				break
			}
		}
		if foundResult {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundResult {
		t.Fatalf("/refresh did not report entry/guide counts: %+v", api.allCalls("sendMessage"))
	}

	// /cultist shows 350k/400k rules and candidates.
	api.reset()
	b.handle(context.Background(), dmMessageUpdate(99, "Ветер", "/cultist"))
	cultCall := api.lastCall("sendMessage")
	if cultCall == nil {
		t.Fatal("/cultist returned nothing")
	}
	cultText, _ := cultCall.Body["text"].(string)
	if !strings.Contains(cultText, "350001") || !strings.Contains(cultText, "400000") || !strings.Contains(cultText, "25%") {
		t.Errorf("/cultist missing 350k/400k thresholds:\n%s", cultText)
	}

	// setMyCommands registers v2.1 commands cleanly.
	api.reset()
	b.menu(context.Background())
	menuCalls := api.allCalls("setMyCommands")
	if len(menuCalls) < 2 {
		t.Fatalf("expected private + group setMyCommands calls, got %d", len(menuCalls))
	}
	raw, _ := json.Marshal(menuCalls[0].Body)
	for _, want := range []string{`"status"`, `"mods"`, `"cultist"`, `"radio"`, `"keys"`, `"squad"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("private command menu missing %s: %s", want, string(raw))
		}
	}
}
