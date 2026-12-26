package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

func (s *server) Search(query string) []Hit {
	q := norm(query)
	if q == "" {
		return nil
	}
	var result []Hit
	alias := func(name string) string {
		switch norm(name) {
		case "салева", "салевы", "салеву", "salewa":
			return "salewa"
		case "газан", "газоанализатор", "gasanalyzer", "gasan":
			return "gasanalyzer"
		case "флешка", "флэшка", "flashdrive", "secureflashdrive":
			return "flashdrive"
		}
		return norm(name)
	}
	s.mu.RLock()
	players := s.state.Players
	s.mu.RUnlock()
	for _, p := range players {
		for _, n := range p.Needs {
			if !strings.Contains(norm(n.Item), q) && alias(n.Item) != alias(q) {
				continue
			}
			text := fmt.Sprintf("Нужно ещё %d · в рейде отмечено %d", n.Count, n.Found)
			if n.FIR {
				text += " · проверь FIR перед сдачей"
			}
			result = append(result, Hit{Title: n.Item + " → " + p.Name, Text: text})
		}
	}
	var secondary []Hit
	for _, g := range s.Catalog().Guides {
		if strings.HasPrefix(g.ID, "eft:") {
			continue
		} // ranked by the index
		h := Hit{g.Title, g.Text, g.URL}
		if strings.Contains(norm(g.Title), q) {
			result = append(result, h)
		} else if strings.Contains(norm(g.Tags), q) || strings.Contains(norm(g.Text), q) {
			secondary = append(secondary, h)
		}
	}
	result = append(result, s.idx.Search(query)...)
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
func cookie(w http.ResponseWriter, r *http.Request, value string) {
	age := int(sessionLifetime.Seconds())
	if value == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: "shtab", Value: value, Path: "/", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
}
func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	root, _ := fs.Sub(web, "web")
	static := http.FileServerFS(root)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".webp") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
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
	for path, mint := range map[string]func(string) (string, error){"invite": s.Invite, "pair": s.Pair} {
		authed("POST /api/"+path, func(w http.ResponseWriter, r *http.Request, id string) {
			code, err := mint(id)
			if err != nil {
				fail(w, 403, err.Error())
				return
			}
			respond(w, 200, map[string]string{"code": code})
		})
	}
	authed("POST /api/ask", func(w http.ResponseWriter, r *http.Request, id string) {
		var req struct{ Query string }
		if !decode(r, &req) {
			fail(w, 400, "Нужен вопрос")
			return
		}
		answer, err := s.Ask(r.Context(), id, req.Query)
		if err != nil {
			fail(w, 503, err.Error())
			return
		}
		respond(w, 200, map[string]string{"answer": answer})
	})
	authed("GET /api/changes", s.changes)
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == "POST" {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				fail(w, 415, "Ожидается JSON")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 8192)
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
	if current == rev && ai == s.ai.online.Load() {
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
