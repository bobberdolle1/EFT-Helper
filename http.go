package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed web
var web embed.FS

// needAliasGroups maps common Tarkov RU/EN item names and slang onto shared
// canonical concepts so squad-need search works regardless of language or
// surrounding words (e.g. "Салева" <-> "Аптечка Salewa", "Газоанализатор" <-> "Gas analyzer",
// "Флешка" <-> "Secure Flash drive").
var needAliasGroups = [][]string{
	{"salewa", "салева", "салевы", "салеву", "салеве"},
	{"gasanalyzer", "gasan", "газан", "газоанализатор", "газоанализатора", "газоанализаторы", "анализаторгазов"},
	{"flashdrive", "secureflashdrive", "флешка", "флэшка", "флешки", "флэшки", "флешку", "флэшку", "флешнакопитель", "флэшнакопитель"},
	{"ledx", "ледекс", "ледх"},
	{"morphine", "морфий", "морфия", "морфием", "морфин"},
	{"sparkplug", "свечазажигания", "свечизажигания", "свеча", "свечи", "свечей"},
	{"gpu", "graphicscard", "видеокарта", "видюха", "видяха", "графическаякарта"},
	{"tushonka", "beefstew", "тушенка", "тушенки", "тушенку", "говядина"},
	{"iskra", "искра", "искры", "искру"},
	{"intelligence", "разведданные", "разведка"},
	{"corrugatedhose", "гофрированныйшланг", "шланг", "шланги"},
	{"carbattery", "автомобильныйаккумулятор", "автоаккумулятор", "аккумулятор"},
	{"tankbattery", "танковыйаккумулятор"},
	{"bolts", "болты", "болт", "болтов"},
	{"screwnuts", "гайки", "гайка", "гаек"},
	{"nails", "гвозди", "гвоздь", "гвоздей"},
	{"bitcoin", "биткоин", "биток"},
	{"defibrillator", "дефибриллятор", "дефик"},
	{"ophthalmoscope", "офтальмоскоп"},
	{"dryfuel", "сухоегорючее"},
	{"medtools", "мединструменты", "медицинскиеинструменты"},
}

func tokenizeNeed(text string) []string {
	raw := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if k := catalogKey(tok); k != "" {
			out = append(out, k)
		}
	}
	return out
}

func needAliasConceptMask(text string, allowPrefix bool) uint64 {
	ck := catalogKey(text)
	if ck == "" {
		return 0
	}
	tokens := tokenizeNeed(text)
	var mask uint64
	for gi, group := range needAliasGroups {
		if gi >= 64 {
			break
		}
		matched := false
		for _, alias := range group {
			if ck == alias || (utf8.RuneCountInString(alias) >= 6 && strings.Contains(ck, alias)) {
				matched = true
				break
			}
			for _, tok := range tokens {
				if tok == alias || (allowPrefix && utf8.RuneCountInString(tok) >= 5 && strings.HasPrefix(alias, tok)) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if matched {
			mask |= 1 << uint(gi)
		}
	}
	return mask
}

func matchSquadNeed(n Need, qNorm, qKey string, qTokens []string, qMask uint64, snap *catalogSnapshot) bool {
	if strings.Contains(norm(n.Item), qNorm) {
		return true
	}
	itemKey := catalogKey(n.Item)
	if qKey != "" && itemKey != "" {
		if strings.Contains(itemKey, qKey) {
			return true
		}
		if len(qTokens) > 1 {
			allTokens := true
			for _, tok := range qTokens {
				if !strings.Contains(itemKey, tok) {
					allTokens = false
					break
				}
			}
			if allTokens {
				return true
			}
		}
	}
	if qMask != 0 && (needAliasConceptMask(n.Item, false)&qMask) != 0 {
		return true
	}
	// Cross-match RU/EN names via live Tarkov.dev catalog when available.
	if snap != nil && qKey != "" && utf8.RuneCountInString(qKey) >= 3 {
		exactItem := ""
		if utf8.RuneCountInString(itemKey) >= 3 {
			exactItem = "\n" + itemKey + "\n"
		}
		for i := range snap.rows {
			r := &snap.rows[i]
			if r.ItemID == "" {
				continue
			}
			sameItem := (n.ItemID != "" && r.ItemID == n.ItemID) || (exactItem != "" && strings.Contains(r.Names, exactItem))
			if sameItem && strings.Contains(r.Names, qKey) {
				return true
			}
		}
	}
	return false
}

func (s *server) Search(query string) []Hit {
	q := norm(query)
	if q == "" {
		return nil
	}
	qKey := catalogKey(query)
	qTokens := tokenizeNeed(query)
	qMask := needAliasConceptMask(query, true)
	var snap *catalogSnapshot
	if s.idx != nil {
		if cur := s.idx.current.Load(); cur != nil && cur.usable(time.Now()) {
			snap = cur
		}
	}
	var result []Hit
	s.mu.RLock()
	players := s.state.Players
	s.mu.RUnlock()
	for _, p := range players {
		for _, n := range p.Needs {
			if !matchSquadNeed(n, q, qKey, qTokens, qMask, snap) {
				continue
			}
			text := fmt.Sprintf("Нужно ещё %d · в рейде отмечено %d", n.Count, n.Found)
			if n.FIR {
				text += " · проверь FIR перед сдачей"
			}
			if p.ModifierFlags.FIRPouch {
				text += " · подсумок FIR"
			}
			result = append(result, Hit{Title: n.Item + " → " + p.Name, Text: text})
		}
	}
	return s.searchCatalog(query, q, result)
}

// Server-side model fallbacks may use public guides, never player requests.
func (s *server) searchCatalog(query, q string, result []Hit) []Hit {
	ranked := s.idx.Search(query)
	var secondary []Hit
	for _, g := range s.Catalog().Guides {
		if strings.HasPrefix(g.ID, "eft:") {
			continue
		}
		h := Hit{g.Title, g.Text, g.URL}
		titleMatch := strings.Contains(norm(g.Title), q)
		// A curated quest can also be one of the eight ranked API hits.
		// Keep its live objectives and local tip together in one card.
		indexed := false
		for i, hit := range ranked {
			if hit.Title == g.Title && hit.URL == g.URL {
				indexed = true
				if titleMatch {
					ranked[i] = Hit{}
				} else {
					ranked[i] = h
				}
				break
			}
		}
		if titleMatch {
			result = append(result, h)
		} else if !indexed && (strings.Contains(norm(g.Tags), q) || strings.Contains(norm(g.Text), q)) {
			secondary = append(secondary, h)
		}
	}
	for _, h := range ranked {
		if h.Title != "" {
			result = append(result, h)
		}
	}
	result = append(result, secondary...)
	return result[:min(24, len(result))]
}

func respond(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]string{"error": msg})
}
func decode(r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func sessionOf(r *http.Request) string {
	c, err := r.Cookie("shtab")
	if err != nil {
		return ""
	}
	return c.Value
}

func isTrustedProxyAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return isTrustedProxyAddr(r.RemoteAddr) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func cookie(w http.ResponseWriter, r *http.Request, value string) {
	age := int(sessionLifetime.Seconds())
	if value == "" {
		age = -1
	}
	c := http.Cookie{
		Name:     "shtab",
		Value:    value,
		Path:     "/",
		MaxAge:   age,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	}
	// Telegram Web hosts the Mini App in a cross-site iframe. Keep its cookie
	// scoped to that top-level site; ordinary browser logins remain Lax.
	if c.Secure {
		if r.URL.Path == "/api/auth/telegram" {
			c.SameSite, c.Partitioned = http.SameSiteNoneMode, true
		}
		if value == "" || sessionOf(r) != "" {
			// Partitioned and ordinary cookies are distinct, even with the same name.
			old := c
			old.Value, old.MaxAge = "", -1
			old.Partitioned = !c.Partitioned
			if old.Partitioned {
				old.SameSite = http.SameSiteNoneMode
			} else {
				old.SameSite = http.SameSiteLaxMode
			}
			http.SetCookie(w, &old)
		}
	}
	http.SetCookie(w, &c)
}

func clientIP(r *http.Request) string {
	if isTrustedProxyAddr(r.RemoteAddr) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if first = strings.TrimSpace(first); first != "" {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ipLimiter provides a tiny stdlib fixed-window rate limiter per IP.
type ipLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]rateEntry
}
type rateEntry struct {
	count int
	until time.Time
}

func newIPLimiter(limit int, window time.Duration) *ipLimiter {
	return &ipLimiter{limit: limit, window: window, entries: map[string]rateEntry{}}
}

func (l *ipLimiter) allow(ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e, known := l.entries[ip]
	if !known && len(l.entries) >= 2048 {
		for k, entry := range l.entries {
			if now.After(entry.until) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= 2048 {
			return false
		}
	}
	if now.After(e.until) {
		l.entries[ip] = rateEntry{count: 1, until: now.Add(l.window)}
		return true
	}
	if e.count >= l.limit {
		return false
	}
	e.count++
	l.entries[ip] = e
	return true
}

// verifyTelegramInitData validates Telegram WebApp initData per official spec:
// secret_key = HMAC_SHA256("WebAppData", bot_token)
// hash = hex(HMAC_SHA256(secret_key, data_check_string))
func verifyTelegramInitData(initData, botToken string, now time.Time) (uid int64, name string, err error) {
	if botToken == "" {
		return 0, "", errors.New("Telegram Mini App авторизация недоступна: не задан BOT_TOKEN")
	}
	vals, err := url.ParseQuery(initData)
	if err != nil {
		return 0, "", errors.New("Некорректные данные Telegram")
	}
	gotHash := strings.ToLower(strings.TrimSpace(vals.Get("hash")))
	if len(gotHash) != 64 {
		return 0, "", errors.New("Отсутствует подпись Telegram")
	}
	authUnix, err := strconv.ParseInt(vals.Get("auth_date"), 10, 64)
	if err != nil || authUnix <= 0 {
		return 0, "", errors.New("Некорректная дата авторизации Telegram")
	}
	authTime := time.Unix(authUnix, 0)
	if now.Sub(authTime) > 24*time.Hour || authTime.After(now.Add(5*time.Minute)) {
		return 0, "", errors.New("Сессия Telegram Mini App устарела. Открой портал заново.")
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+vals.Get(k))
	}
	dataCheckString := strings.Join(lines, "\n")

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(botToken))
	secretKey := secretMAC.Sum(nil)

	checkMAC := hmac.New(sha256.New, secretKey)
	checkMAC.Write([]byte(dataCheckString))
	wantHash := hex.EncodeToString(checkMAC.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) != 1 {
		return 0, "", errors.New("Подпись Telegram не прошла проверку")
	}
	userJSON := vals.Get("user")
	if userJSON == "" {
		return 0, "", errors.New("Нет данных пользователя Telegram")
	}
	var u struct {
		ID        int64  `json:"id"`
		FirstName string `json:"first_name"`
		Username  string `json:"username"`
		IsBot     bool   `json:"is_bot"`
	}
	if err := json.Unmarshal([]byte(userJSON), &u); err != nil || u.ID <= 0 || u.IsBot {
		return 0, "", errors.New("Некорректный пользователь Telegram")
	}
	name = clean(u.FirstName)
	if name == "" {
		name = clean(u.Username)
	}
	return u.ID, name, nil
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	loginLimiter := newIPLimiter(12, time.Minute)
	radioLimiter := newIPLimiter(180, time.Minute)
	voiceLimiter := newIPLimiter(20, time.Minute)
	s.browserLoginRoutes(mux, loginLimiter)

	root, _ := fs.Sub(web, "web")
	static := http.FileServerFS(root)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".webp") || strings.HasSuffix(r.URL.Path, ".svg") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.db.PingContext(pingCtx); err != nil {
			respond(w, 503, map[string]any{"ok": false, "error": "db unavailable"})
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	})

	// Public session check — ALWAYS returns 200 so login page has ZERO 401 console errors!
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"authenticated":   false,
			"botUsername":     s.BotUsername(),
			"telegramMiniApp": s.botToken != "",
		}
		if id := s.who(sessionOf(r)); id != "" {
			resp["authenticated"] = true
			resp["state"] = s.View(id)
		}
		respond(w, 200, resp)
	})

	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if !loginLimiter.allow(clientIP(r)) {
			fail(w, 429, "Слишком много попыток входа. Подожди минуту.")
			return
		}
		var creds struct{ Code, Name string }
		if !decode(r, &creds) || !valid(creds.Code, 48) {
			fail(w, 400, errCode.Error())
			return
		}
		secret := token(32)
		id, err := s.enrol(0, creds.Name, creds.Code, secret)
		if err != nil {
			fail(w, 401, err.Error())
			return
		}
		cookie(w, r, secret)
		respond(w, 200, s.View(id))
	})

	mux.HandleFunc("POST /api/auth/telegram", func(w http.ResponseWriter, r *http.Request) {
		if !loginLimiter.allow(clientIP(r)) {
			fail(w, 429, "Слишком много попыток входа. Подожди минуту.")
			return
		}
		var req struct {
			InitData string `json:"initData"`
		}
		if !decode(r, &req) || strings.TrimSpace(req.InitData) == "" {
			fail(w, 400, "Нужны данные Telegram Mini App")
			return
		}
		uid, name, err := verifyTelegramInitData(req.InitData, s.botToken, time.Now())
		if err != nil {
			fail(w, 401, err.Error())
			return
		}
		secret := token(32)
		id, err := s.CreateSessionForTelegram(uid, name, secret)
		if err != nil {
			if errors.Is(err, errAccess) {
				fail(w, 403, "Твой Telegram ещё не в отряде. Попроси приглашение у командира.")
				return
			}
			fail(w, 500, err.Error())
			return
		}
		cookie(w, r, secret)
		respond(w, 200, s.View(id))
	})

	// Per-player Bearer radio token ingestion (for eft-radio.exe — works for ALL squadmates!)
	radio := func(w http.ResponseWriter, r *http.Request) {
		if !radioLimiter.allow(clientIP(r)) {
			fail(w, 429, "Слишком много событий радиостанции")
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
			fail(w, 401, "Требуется Bearer-токен радиостанции")
			return
		}
		id := s.whoRadio(auth[len(prefix):])
		if id == "" {
			fail(w, 401, "Недействительный токен радиостанции")
			return
		}
		if channel := voiceChannel(r.URL.Path); channel != "" {
			if !voiceLimiter.allow(clientIP(r)) {
				fail(w, 429, "Пауза в эфире")
				return
			}
			s.serveVoice(w, r, id, channel)
			return
		}
		var ev RadioEvent
		if !decode(r, &ev) || strings.TrimSpace(ev.Type) == "" {
			fail(w, 400, "Некорректное событие радиостанции")
			return
		}
		resp, err := s.IngestRadioEvent(id, ev)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, resp)
	}
	mux.HandleFunc("POST /api/radio/event", radio)
	mux.HandleFunc("POST /api/radio/voice", radio)
	mux.HandleFunc("POST /api/radio/talk", radio)

	authed := func(pattern string, handler func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			id := s.who(sessionOf(r))
			if id == "" {
				fail(w, 401, "Войди по коду из Telegram")
				return
			}
			handler(w, r, id)
		})
	}
	adminOnly := func(pattern string, handler func(http.ResponseWriter, *http.Request, string)) {
		authed(pattern, func(w http.ResponseWriter, r *http.Request, id string) {
			s.mu.RLock()
			ok := s.owners[id]
			s.mu.RUnlock()
			if !ok {
				fail(w, 403, errAccess.Error())
				return
			}
			handler(w, r, id)
		})
	}

	authed("POST /api/stash", s.scanStash)
	authed("POST /api/logout", func(w http.ResponseWriter, r *http.Request, id string) {
		if _, err := s.db.Exec("DELETE FROM sessions WHERE hash=?", digest(sessionOf(r))); err != nil {
			fail(w, 500, errStorage.Error())
			return
		}
		cookie(w, r, "")
		s.notify()
		respond(w, 200, struct{}{})
	})
	authed("GET /api/state", func(w http.ResponseWriter, r *http.Request, id string) { respond(w, 200, s.View(id)) })
	authed("GET /api/catalog", func(w http.ResponseWriter, r *http.Request, id string) { respond(w, 200, s.Catalog()) })
	authed("GET /api/status", func(w http.ResponseWriter, r *http.Request, id string) { respond(w, 200, s.Status(r.Context())) })
	authed("GET /api/cultist", func(w http.ResponseWriter, r *http.Request, id string) { respond(w, 200, s.CultistInfo()) })
	authed("GET /api/arsenal/image/{preset}", s.armImage)
	authed("POST /api/arsenal", func(w http.ResponseWriter, r *http.Request, id string) {
		f := armFilter{Level: 2, Budget: 250000}
		if !decode(r, &f) || f.Level < 1 {
			fail(w, 400, "Проверь параметры подбора")
			return
		}
		result, err := s.arsenal(id, f)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, result)
	})
	authed("GET /api/modifiers", func(w http.ResponseWriter, r *http.Request, id string) {
		respond(w, 200, map[string]any{"season": "Season 2: UNTAR Control", "modifiers": s.idx.SeasonModifiers()})
	})
	authed("GET /api/search", func(w http.ResponseWriter, r *http.Request, id string) {
		q := clean(r.URL.Query().Get("q"))
		if !valid(q, 120) {
			respond(w, 200, []Hit{})
			return
		}
		res := s.Search(q)
		if res == nil {
			res = []Hit{}
		}
		respond(w, 200, res)
	})
	authed("POST /api/action", func(w http.ResponseWriter, r *http.Request, id string) {
		var a Action
		if !decode(r, &a) {
			fail(w, 400, "Не удалось разобрать действие")
			return
		}
		state, err := s.Do(id, a)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		respond(w, 200, state)
	})
	authed("POST /api/actions", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			Actions []Action `json:"actions"`
		}
		if !decode(r, &req) || len(req.Actions) == 0 {
			fail(w, 400, "Нужен непустой массив actions")
			return
		}
		state, err := s.DoBatch(id, req.Actions)
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		respond(w, 200, state)
	})

	authed("POST /api/invite", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			Multi bool `json:"multi"`
		}
		// Allow empty body "{}" or optional {"multi":true}.
		_ = decode(r, &req)
		code, exp, err := s.mintCode(id, true, req.Multi)
		if err != nil {
			status := 403
			if !errors.Is(err, errAccess) {
				status = 500
			}
			fail(w, status, err.Error())
			return
		}
		respond(w, 200, map[string]any{
			"code":      code,
			"multi":     req.Multi,
			"expiresAt": exp.Unix(),
			"portalUrl": portalLink(s.portalURL, s.dir),
		})
	})
	adminOnly("DELETE /api/invite", func(w http.ResponseWriter, r *http.Request, id string) {
		revoked, err := s.RevokeInvites(id)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		respond(w, 200, map[string]any{"ok": true, "revoked": revoked})
	})
	authed("POST /api/pair", func(w http.ResponseWriter, r *http.Request, id string) {
		code, err := s.Pair(id)
		if err != nil {
			status := 403
			if !errors.Is(err, errAccess) {
				status = 500
			}
			fail(w, status, err.Error())
			return
		}
		respond(w, 200, map[string]string{"code": code, "portalUrl": portalLink(s.portalURL, s.dir)})
	})

	authed("POST /api/radio/token", func(w http.ResponseWriter, r *http.Request, id string) {
		tok, err := s.MintRadioToken(id)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		respond(w, 200, map[string]string{
			"token":     tok,
			"portalUrl": portalLink(s.portalURL, s.dir),
		})
	})
	authed("DELETE /api/radio/token", func(w http.ResponseWriter, r *http.Request, id string) {
		if err := s.RevokeRadioToken(id); err != nil {
			fail(w, 500, err.Error())
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	})

	authed("POST /api/sync/tarkovtracker", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			Token      string `json:"token"`
			Sync       bool   `json:"sync"`
			Disconnect bool   `json:"disconnect"`
		}
		if !decode(r, &req) {
			fail(w, 400, "Некорректный запрос TarkovTracker")
			return
		}
		// Default to syncing when saving a token or invoking sync without disconnect.
		doSync := req.Sync || (!req.Disconnect && req.Token == "")
		linked, tasks, done, st, err := s.SyncTarkovTracker(r.Context(), id, req.Token, doSync, req.Disconnect)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, map[string]any{
			"ok":          true,
			"linked":      linked,
			"syncedTasks": tasks,
			"syncedDone":  done,
			"state":       st,
		})
	})

	adminOnly("POST /api/admin/refresh", func(w http.ResponseWriter, r *http.Request, id string) {
		jobCtx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		var err error
		if refresher, ok := any(s.idx).(CatalogRefresher); ok {
			err = refresher.ForceRefresh(jobCtx)
		} else {
			err = s.idx.Refresh(jobCtx)
		}
		if updateErr := s.reloadTasks(); err == nil {
			err = updateErr
		}
		if err != nil {
			fail(w, 502, "Не удалось обновить справочник: "+err.Error())
			return
		}
		respond(w, 200, map[string]any{
			"ok":     true,
			"season": s.idx.Notice(),
			"guides": len(s.Catalog().Guides),
		})
	})
	adminOnly("POST /api/admin/wipe", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			Confirm bool `json:"confirm"`
		}
		if !decode(r, &req) || !req.Confirm {
			fail(w, 400, "Подтверди сброс сезона флагом confirm: true")
			return
		}
		st, err := s.WipeSeason(id)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		respond(w, 200, st)
	})
	adminOnly("POST /api/admin/kick", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			PlayerID string `json:"playerId"`
		}
		if !decode(r, &req) || req.PlayerID == "" {
			fail(w, 400, "Укажи playerId")
			return
		}
		st, err := s.KickPlayer(id, req.PlayerID)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		respond(w, 200, st)
	})
	adminOnly("POST /api/admin/revoke-sessions", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct {
			PlayerID string `json:"playerId"`
		}
		_ = decode(r, &req)
		n, err := s.RevokeSessions(id, req.PlayerID)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		respond(w, 200, map[string]any{"ok": true, "revoked": n})
	})

	authed("POST /api/ask", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct{ Query string }
		if !decode(r, &req) {
			fail(w, 400, "Нужен вопрос")
			return
		}
		answer, err := s.Ask(r.Context(), id, req.Query)
		if err != nil {
			code := 503
			switch {
			case errors.Is(err, errAccess):
				code = 403
			case errors.Is(err, errAskInvalid):
				code = 400
			case errors.Is(err, errAskRateLimit):
				code = 429
			}
			fail(w, code, err.Error())
			return
		}
		respond(w, 200, map[string]string{"answer": answer})
	})
	authed("GET /api/changes", s.changes)

	protected := http.NewCrossOriginProtection().Handler(mux)
	ancestors := "'none'"
	if s.botToken != "" {
		ancestors = "https://web.telegram.org"
	}
	csp := "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; frame-ancestors " + ancestors + "; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == "POST" {
			media, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
			limit := int64(8192)
			switch r.URL.Path {
			case "/api/stash":
				if media != "image/jpeg" && media != "image/png" {
					fail(w, 415, "Нужен снимок PNG или JPEG")
					return
				}
				limit = 8 << 20
			case "/api/radio/voice", "/api/radio/talk":
				if media != "application/octet-stream" {
					fail(w, 415, "Нужен звук с рации")
					return
				}
				limit = int64(voiceChannel(r.URL.Path).maxPCM())
			default:
				if media != "application/json" {
					fail(w, 415, "Ожидается JSON")
					return
				}
				if r.URL.Path == "/api/actions" || r.URL.Path == "/api/auth/telegram" {
					limit = 32768
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		// Radio event endpoint uses Bearer token auth (no cookies), so exempt it from
		// browser CrossOriginProtection only when no session cookie is present.
		if (r.URL.Path == "/api/radio/event" || voiceChannel(r.URL.Path) != "") && sessionOf(r) == "" {
			mux.ServeHTTP(w, r)
			return
		}
		protected.ServeHTTP(w, r)
	})
}

// A single long poll works both locally and over tunnels that buffer SSE.
// Subscribe before reading the revision so a concurrent edit cannot be lost.
func (s *server) changes(w http.ResponseWriter, r *http.Request, id string) {
	q := r.URL.Query()
	rev, err := strconv.ParseInt(q.Get("since"), 10, 64)
	ai, aiErr := strconv.ParseBool(q.Get("ai"))
	if err != nil || aiErr != nil {
		fail(w, 400, "Нет версии отряда")
		return
	}
	s.mu.RLock()
	changed, current := s.changed, s.state.Revision
	s.mu.RUnlock()
	if current == rev && ai == s.ai.available() {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(22 * time.Second):
		case <-changed:
		}
		if s.who(sessionOf(r)) != id {
			fail(w, 401, "Войди по коду из Telegram")
			return
		}
	}
	respond(w, 200, s.View(id))
}
