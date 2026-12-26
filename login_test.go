package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func browserRequest(h http.Handler, action string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "https://shtab.example.com/api/auth/browser/"+action, strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

type loginChallenge struct {
	URL       string
	QR        string
	Check     string
	ExpiresIn int
	cookie    *http.Cookie
	id        string
}

func startBrowserLogin(t *testing.T, h http.Handler, previous *http.Cookie) loginChallenge {
	t.Helper()
	w := browserRequest(h, "start", previous)
	var c loginChallenge
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &c) != nil {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	id, ok := strings.CutPrefix(c.URL, "https://t.me/squad_bot?start=login_")
	if !ok || len(id) < 20 || len(id)+len("login_") > 64 || c.ExpiresIn != 120 || len(c.Check) != 4 || strings.Trim(c.Check, "0123456789") != "" {
		t.Fatalf("invalid Telegram link, comparison or lifetime: %+v", c)
	}
	data, ok := strings.CutPrefix(c.QR, "data:image/png;base64,")
	image, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if !ok || err != nil || image.Bounds().Dx() != image.Bounds().Dy() {
		t.Fatal("phone login requires a displayable inline QR image")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode ||
		cookies[0].MaxAge != c.ExpiresIn || len(cookies[0].Value) < 32 || strings.Contains(w.Body.String(), cookies[0].Value) {
		t.Fatal("challenge must have a separate, short-lived, private browser cookie")
	}
	c.cookie, c.id = cookies[0], id
	return c
}

func requireBrowserStatus(t *testing.T, w *httptest.ResponseRecorder, want string) *State {
	t.Helper()
	var resp struct {
		Status string
		State  *State
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Status != want || (resp.State != nil) != (want == "approved") {
		t.Fatalf("want %s, got %d %s", want, w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "shtab" && c.Value != "" && want != "approved" {
			t.Fatalf("session issued on %s", want)
		}
	}
	return resp.State
}

func TestBrowserLoginApproval(t *testing.T) {
	s, _, buddy := squad(t)
	s.botToken = "test-bot"
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	ctx := context.Background()
	b.discoverMe(ctx)
	h := s.handler()
	c := startBrowserLogin(t, h, nil)
	cmd := "/start login_" + c.id
	b.Group = -42
	b.handle(ctx, groupMessageUpdate(-42, 99, "Ветер", cmd))
	if api.lastCall("sendMessage") != nil {
		t.Fatal("group received a login prompt")
	}
	// The usual Telegram command path would auto-enrol this administrator.
	s.admins[101] = true
	for _, uid := range []int64{101, 102} {
		b.handle(ctx, dmMessageUpdate(uid, "Новый", cmd))
		msg := api.lastCall("sendMessage")
		if msg == nil || !strings.Contains(msg.Body["text"].(string), "/invite") || msg.Body["reply_markup"] != nil || len(s.View("").Players) != 2 {
			t.Fatal("unenrolled user claimed a login or did not receive invitation instructions")
		}
	}
	b.handle(ctx, dmMessageUpdate(100, "Дым", cmd))
	prompt := api.lastCall("sendMessage")
	text := prompt.Body["text"].(string)
	if prompt.Body["protect_content"] != true || !strings.Contains(text, c.Check) || !strings.Contains(text, "чужой") || strings.Contains(text, c.cookie.Value) {
		t.Fatalf("missing comparison or warning in private login prompt: %s", text)
	}
	buttons := extractInlineKeyboard(t, prompt.Body)
	if len(buttons) != 1 || len(buttons[0]) != 2 {
		t.Fatal("approval and rejection must both be explicit")
	}
	approve := buttons[0][0]["callback_data"].(string)
	deny := buttons[0][1]["callback_data"].(string)
	b.handle(ctx, dmMessageUpdate(99, "Ветер", cmd))
	if api.lastCall("sendMessage").Body["reply_markup"] != nil {
		t.Fatal("another account claimed the same request")
	}
	b.handle(ctx, dmCallbackUpdate(99, "Ветер", 102, approve))
	b.handle(ctx, groupCallbackUpdate(-42, 100, "Дым", 102, deny))
	requireBrowserStatus(t, browserRequest(h, "status", c.cookie), "pending")
	b.handle(ctx, dmCallbackUpdate(100, "Дым", 102, approve))
	b.handle(ctx, dmCallbackUpdate(100, "Дым", 102, deny))
	if len(api.allCalls("editMessageText")) != 1 {
		t.Fatal("another user or a replay changed the decision")
	}
	forged := *c.cookie
	forged.Value = c.id
	requireBrowserStatus(t, browserRequest(h, "status", &forged), "expired")
	requireBrowserStatus(t, browserRequest(h, "status", nil), "expired")

	// Two tabs racing to finish must mint only one usable session.
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- browserRequest(h, "status", c.cookie) }()
	}
	sessions := 0
	for range 2 {
		w := <-responses
		var session *http.Cookie
		for _, candidate := range w.Result().Cookies() {
			if candidate.Name == "shtab" && candidate.Value != "" {
				session = candidate
			}
		}
		if session == nil {
			requireBrowserStatus(t, w, "expired")
			continue
		}
		sessions++
		state := requireBrowserStatus(t, w, "approved")
		if state.Me != buddy || state.Admin || s.who(session.Value) != buddy || !session.HttpOnly || !session.Secure || session.Partitioned || session.SameSite != http.SameSiteLaxMode {
			t.Fatal("wrong account or non-browser session cookie")
		}
	}
	if sessions != 1 {
		t.Fatalf("issued %d sessions", sessions)
	}
}

func TestBrowserLoginInvalidation(t *testing.T) {
	s, lead, buddy := squad(t)
	s.botToken = "test-bot"
	s.SetBotUsername("squad_bot")
	h := s.handler()
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	ctx := context.Background()
	prompt := func(c loginChallenge, choice int) tgUpdate {
		t.Helper()
		b.handle(ctx, dmMessageUpdate(100, "Дым", "/start login_"+c.id))
		rows := extractInlineKeyboard(t, api.lastCall("sendMessage").Body)
		if len(rows) == 0 || len(rows[0]) <= choice {
			t.Fatal("missing login decision button")
		}
		return dmCallbackUpdate(100, "Дым", 123, rows[0][choice]["callback_data"].(string))
	}
	old := startBrowserLogin(t, h, nil)
	staleTap := prompt(old, 0)
	other := startBrowserLogin(t, h, nil)
	next := startBrowserLogin(t, h, old.cookie)
	b.handle(ctx, staleTap)
	requireBrowserStatus(t, browserRequest(h, "status", old.cookie), "expired")
	b.handle(ctx, prompt(next, 0))
	cancel := browserRequest(h, "cancel", next.cookie)
	if cleared := cancel.Result().Cookies(); cancel.Code != 200 || len(cleared) != 1 || cleared[0].MaxAge >= 0 || cleared[0].Name != next.cookie.Name {
		t.Fatal("cancel must clear the browser challenge cookie")
	}
	requireBrowserStatus(t, browserRequest(h, "status", next.cookie), "expired")
	b.handle(ctx, prompt(other, 1))
	requireBrowserStatus(t, browserRequest(h, "status", other.cookie), "denied")
	requireBrowserStatus(t, browserRequest(h, "status", other.cookie), "expired")

	expired := startBrowserLogin(t, h, nil)
	b.handle(ctx, prompt(expired, 0))
	s.browserLogins.entries[expired.id].expires = time.Now().Add(-time.Second)
	requireBrowserStatus(t, browserRequest(h, "status", expired.cookie), "expired")
	removed := startBrowserLogin(t, h, nil)
	b.handle(ctx, prompt(removed, 0))
	if _, err := s.KickPlayer(lead, buddy); err != nil {
		t.Fatal(err)
	}
	code, err := s.Invite(lead)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Redeem(100, "Дым", code); err != nil {
		t.Fatal(err)
	}
	requireBrowserStatus(t, browserRequest(h, "status", removed.cookie), "denied")
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sessions").Scan(&n); err != nil || n != 0 {
		t.Fatalf("non-consumed or invalid grant created a session: %d, %v", n, err)
	}
}

func TestBrowserLoginRateLimit(t *testing.T) {
	s, _, _ := squad(t)
	s.botToken = ""
	h := s.handler()
	if w := browserRequest(h, "start", nil); w.Code != 503 || len(w.Result().Cookies()) != 0 {
		t.Fatal("issued a broken login link without a bot")
	}
	s.botToken = "test-bot"
	s.SetBotUsername("squad_bot")
	c := startBrowserLogin(t, h, nil)
	for range 20 {
		if w := browserRequest(h, "start", nil); w.Code == 429 {
			requireBrowserStatus(t, browserRequest(h, "status", c.cookie), "pending")
			return
		}
	}
	t.Fatal("login requests were not rate limited")
}

func TestTelegramPortalEntry(t *testing.T) {
	s, _, _ := squad(t)
	api := newFakeTelegramAPI(t, "squad_bot")
	b := newTestBot(t, s, api, "https://shtab.example.com")
	ctx := context.Background()
	b.discoverMe(ctx)
	b.handle(ctx, dmMessageUpdate(100, "Дым", "/start"))
	rows := extractInlineKeyboard(t, api.lastCall("sendMessage").Body)
	var direct, stable bool
	for _, row := range rows {
		for _, btn := range row {
			app, _ := btn["web_app"].(map[string]any)
			direct = direct || app["url"] == b.portal
			stable = stable || btn["url"] == "https://t.me/squad_bot?start=web"
		}
	}
	if !direct || !stable {
		t.Fatal("missing Mini App or stable Telegram link in welcome card")
	}
	b.handle(ctx, dmMessageUpdate(100, "Дым", "/start web"))
	panel := api.lastCall("sendMessage")
	if panel.Body["protect_content"] != true || !strings.Contains(panel.Body["text"].(string), b.portal+"/#code=") {
		t.Fatal("portal link did not open the protected /web panel")
	}
	b.handle(ctx, dmMessageUpdate(101, "Новый", "/start web"))
	if !strings.Contains(api.lastCall("sendMessage").Body["text"].(string), "/invite") {
		t.Fatal("stable link was interpreted as an invitation code")
	}
}
