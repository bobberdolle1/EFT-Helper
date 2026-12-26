package main

import (
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
)

const (
	browserLoginTTL  = 2 * time.Minute
	maxBrowserLogins = 256
	browserLoginPath = "/api/auth/browser/"
)

type browserLogin struct {
	expires time.Time
	check   string
	status  string
	uid     int64
	player  string
}

type browserLogins struct {
	mu      sync.Mutex
	entries map[string]*browserLogin
}

// Only the browser has the random secret. Its digest gives us a public
// Telegram lookup key and, from separate bytes, the comparison number.
func browserLoginID(hash []byte) string { return hex.EncodeToString(hash[:16]) }

func (l *browserLogins) start(previous, id, check string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.entries == nil {
		l.entries = make(map[string]*browserLogin)
	}
	delete(l.entries, previous)
	if len(l.entries) >= maxBrowserLogins {
		for k, entry := range l.entries {
			if !now.Before(entry.expires) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= maxBrowserLogins {
			return false
		}
	}
	l.entries[id] = &browserLogin{expires: now.Add(browserLoginTTL), check: check, status: "pending"}
	return true
}

// Caller holds l.mu. Expiry applies even after approval, until consumption.
func (l *browserLogins) lookup(id string) *browserLogin {
	entry := l.entries[id]
	if entry != nil && !time.Now().Before(entry.expires) {
		delete(l.entries, id)
		return nil
	}
	return entry
}

func (l *browserLogins) poll(id string, cancel bool) browserLogin {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.lookup(id)
	if entry == nil {
		return browserLogin{status: "expired"}
	}
	if cancel || entry.status != "pending" {
		delete(l.entries, id)
	}
	return *entry
}

func (s *server) claimBrowserLogin(id string, uid int64) (string, error) {
	// Telegram() also creates players for configured admins. This flow must
	// only recognize accounts that already exist, even for an administrator.
	var player string
	err := s.db.QueryRow("SELECT id FROM member WHERE telegram=?", uid).Scan(&player)
	if err == sql.ErrNoRows {
		return "", errAccess
	}
	if err != nil {
		return "", storage(err)
	}
	l := &s.browserLogins
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.lookup(id)
	if entry == nil || entry.status != "pending" || (entry.uid != 0 && (entry.uid != uid || entry.player != player)) {
		return "", errCode
	}
	entry.uid, entry.player = uid, player
	return entry.check, nil
}

func (s *server) decideBrowserLogin(id string, uid int64, approve bool) bool {
	l := &s.browserLogins
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.lookup(id)
	if entry == nil || entry.uid != uid || entry.status != "pending" {
		return false
	}
	entry.status = "denied"
	if approve {
		entry.status = "approved"
	}
	return true
}

func (s *server) browserSession(entry browserLogin, secret string) (State, error) {
	// Recheck the exact binding in the insert itself. A kick and subsequent
	// re-enrolment of the same Telegram account cannot revive a stale grant.
	s.mu.RLock()
	defer s.mu.RUnlock()
	var owner string
	err := s.db.QueryRow(`INSERT INTO sessions(hash,owner,expires)
		SELECT ?,id,? FROM member WHERE id=? AND telegram=? RETURNING owner`,
		digest(secret), time.Now().Add(sessionLifetime).Unix(), entry.player, entry.uid).Scan(&owner)
	if err == sql.ErrNoRows {
		return State{}, errAccess
	}
	if err != nil {
		return State{}, storage(err)
	}
	return s.viewLocked(owner), nil
}

func browserLoginCookie(r *http.Request) http.Cookie {
	c := http.Cookie{Name: "shtab_login", Path: browserLoginPath, MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)}
	if c.Secure {
		// Prevent sibling subdomains from planting another browser's secret.
		c.Name, c.Path = "__Host-shtab_login", "/"
	}
	return c
}

func (s *server) browserLoginRoutes(mux *http.ServeMux, starts *ipLimiter) {
	polls := newIPLimiter(360, time.Minute)
	route := func(action string, limiter *ipLimiter, handler func(http.ResponseWriter, *http.Request, string)) {
		mux.HandleFunc("POST "+browserLoginPath+action, func(w http.ResponseWriter, r *http.Request) {
			if !limiter.allow(clientIP(r)) {
				fail(w, 429, "Слишком много попыток входа. Подожди минуту.")
				return
			}
			var body *struct{}
			if !decode(r, &body) || body == nil {
				fail(w, 400, "Ожидается пустой объект JSON")
				return
			}
			var id string
			if c, err := r.Cookie(browserLoginCookie(r).Name); err == nil {
				id = browserLoginID(digest(c.Value))
			}
			handler(w, r, id)
		})
	}
	route("start", starts, func(w http.ResponseWriter, r *http.Request, previous string) {
		bot := s.BotUsername()
		if s.botToken == "" || bot == "" {
			fail(w, 503, "Вход через Telegram недоступен. Используй код приглашения.")
			return
		}
		c := browserLoginCookie(r)
		c.Value = token(32)
		c.MaxAge = int(browserLoginTTL.Seconds())
		hash := digest(c.Value)
		id := browserLoginID(hash)
		check := fmt.Sprintf("%04d", binary.BigEndian.Uint16(hash[16:18])%10000)
		if !s.browserLogins.start(previous, id, check) {
			fail(w, 429, "Слишком много запросов входа. Попробуй позже.")
			return
		}
		link := "https://t.me/" + bot + "?start=login_" + id
		png, err := qrcode.Encode(link, qrcode.Medium, -4)
		if err != nil {
			s.browserLogins.poll(id, true)
			fail(w, 500, "Не удалось создать QR-код для входа.")
			return
		}
		http.SetCookie(w, &c)
		respond(w, 200, map[string]any{
			"url":       link,
			"qr":        "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
			"check":     check,
			"expiresIn": c.MaxAge,
		})
	})
	route("cancel", polls, func(w http.ResponseWriter, r *http.Request, id string) {
		s.browserLogins.poll(id, true)
		c := browserLoginCookie(r)
		http.SetCookie(w, &c)
		respond(w, 200, struct{}{})
	})
	route("status", polls, func(w http.ResponseWriter, r *http.Request, id string) {
		entry := s.browserLogins.poll(id, false)
		// An expired request may be an old poll arriving after a replacement
		// start. Don't overwrite a newer cookie in that case.
		if entry.status == "approved" || entry.status == "denied" {
			c := browserLoginCookie(r)
			http.SetCookie(w, &c)
		}
		if entry.status == "approved" {
			secret := token(32)
			state, err := s.browserSession(entry, secret)
			switch err {
			case nil:
				cookie(w, r, secret)
				respond(w, 200, map[string]any{"status": "approved", "state": state})
				return
			case errAccess:
				entry.status = "denied"
			default:
				fail(w, 500, err.Error())
				return
			}
		}
		respond(w, 200, map[string]string{"status": entry.status})
	})
}
