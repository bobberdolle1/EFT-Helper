package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func squad(t *testing.T) (*server, string, string) {
	t.Helper()
	s, err := openServer(t.TempDir(), map[int64]bool{99: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	lead, ok := s.Telegram(99, "Ветер")
	if !ok {
		t.Fatal("admin")
	}
	invite, err := s.Invite(lead)
	if err != nil {
		t.Fatal(err)
	}
	buddy, err := s.Redeem(100, "Дым", invite)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Redeem(101, "Третий", invite); err == nil {
		t.Fatal("one invite accepted twice")
	}
	if _, err = s.Invite(buddy); err == nil {
		t.Fatal("non-owner issued invite")
	}
	return s, lead, buddy
}
func move(t *testing.T, s *server, id string, a Action) State {
	t.Helper()
	a.Raid = s.View(id).Raid.Number
	v, err := s.Do(id, a)
	if err != nil {
		t.Fatalf("%s: %v", a.Kind, err)
	}
	return v
}
func TestSquadExits(t *testing.T) {
	s, a, b := squad(t)
	do := func(id, kind, value, extra string) State {
		return move(t, s, id, Action{Kind: kind, Value: value, Extra: extra, On: true})
	}
	do(a, "join", "", "")
	do(b, "join", "", "")
	for _, k := range []string{"un", "solo", "car", "normal"} {
		do(a, "addExit", k, k)
	}
	do(a, "launch", "", "")
	for _, k := range []string{"un", "solo", "car", "normal"} {
		do(a, "confirm", k, "")
	}
	verdict := func(k, want string) {
		t.Helper()
		for _, e := range s.View(a).Raid.Exits {
			if e.Name == k {
				if e.Verdict != want {
					t.Errorf("%s: %s (%s), want %s", k, e.Verdict, e.Reason, want)
				}
				return
			}
		}
		t.Fatal("missing exit")
	}
	verdict("un", "check")
	verdict("solo", "no")
	for _, k := range []string{"un", "solo", "car"} {
		do(b, "confirm", k, "")
	}
	verdict("un", "yes")
	verdict("solo", "no")
	verdict("car", "yes")
	do(a, "hostile", "", "")
	do(a, "closeExit", "car", "")
	verdict("un", "no")
	verdict("car", "no")
	if !strings.Contains(s.View(a).Plan[0], "Нет подтверждённого") {
		t.Fatal("recommended an exit with no overlap")
	}
	do(b, "status", "dead", "")
	verdict("solo", "no")
	verdict("normal", "yes")
	do(a, "addExit", "normal", "un")
	verdict("normal", "no")
	v := do(a, "next", "", "")
	if v.Raid.Group || v.Raid.Active || len(player(v, a).Exits) != 0 || player(v, a).Hostile {
		t.Fatal("raid-specific conditions leaked")
	}
	if _, err := s.Do(a, Action{Kind: "status", Raid: 1, Value: "dead"}); err != errStale {
		t.Fatal("old card still active")
	}
}
func TestLootUndoBackup(t *testing.T) {
	s, a, b := squad(t)
	for _, id := range []string{a, b} {
		move(t, s, id, Action{Kind: "join", On: true})
		move(t, s, id, Action{Kind: "need", Value: "Salewa", Count: 3, On: true})
	}
	move(t, s, a, Action{Kind: "launch"})
	v := move(t, s, a, Action{Kind: "found", Value: "Salewa", Count: 2})
	if player(v, a).Needs[0].Count != 3 {
		t.Fatal("loot counted before exit")
	}
	settle := Action{Kind: "settle", Value: "Salewa", Count: 1, Raid: 1, Revision: &v.Revision}
	move(t, s, a, settle)
	if _, err := s.Do(a, settle); err == nil {
		t.Fatal("double application from second device")
	}
	if _, err := s.Do(b, Action{Kind: "undo", Raid: 1}); err == nil {
		t.Fatal("rolled back another person's change")
	}
	v = move(t, s, a, Action{Kind: "undo"})
	if n := player(v, a).Needs[0]; n.Count != 3 || n.Found != 2 {
		t.Fatal(n)
	}
	move(t, s, a, settle)
	if err := s.maintain(); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "backup", "*.db"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	dir := t.TempDir()
	if err := os.Rename(files[0], filepath.Join(dir, "shtab.db")); err != nil {
		t.Fatal(err)
	}
	restored, err := openServer(dir, s.admins)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	v = restored.View(a)
	if !v.Admin || !v.Raid.Group || player(v, a).Needs[0].Count != 2 || player(v, b).Needs[0].Count != 3 {
		t.Fatal("lost or misapplied progress on restore")
	}
}
func TestQuestionWithQuestTitle(t *testing.T) {
	s, _, _ := squad(t)
	hits := s.evidence("Что проверять перед выполнением «По коням», если машина уехала?")
	if len(hits) == 0 || hits[0].Title != "По коням" || !strings.Contains(hits[0].Text, "кордон") {
		t.Fatalf("missing quest instructions: %v", hits)
	}
}
func TestPrivatePortal(t *testing.T) {
	s, a, _ := squad(t)
	h := s.handler()
	request := func(path, body, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "http://eft.test/api/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if request("state", "", "", nil).Code != 401 {
		t.Fatal("anonymous read")
	}
	code, _ := s.Pair(a)
	body := `{"code":"` + code + `"}`
	w := request("login", body, "", nil)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	c := w.Result().Cookies()[0]
	update := request("changes?since=0&ai=true", "", "", c)
	var latest State
	if update.Code != 200 || json.Unmarshal(update.Body.Bytes(), &latest) != nil || latest.Me != a || latest.Revision != s.View(a).Revision {
		t.Fatal("late listener missed current squad state")
	}
	if request("changes?since=0&ai=false", "", "", nil).Code != 401 {
		t.Fatal("anonymous subscription")
	}
	if request("login", body, "", nil).Code != 401 {
		t.Fatal("replay")
	}
	action := `{"kind":"join","raid":1,"on":true}`
	if request("action", action, "https://other.invalid", c).Code != 403 {
		t.Fatal("cross-origin action")
	}
	if request("action", action, "http://eft.test", c).Code != 200 || !player(s.View(a), a).Joined {
		t.Fatal("authenticated user not enrolled in raid")
	}
	request("logout", "{}", "", c)
	if request("state", "", "", c).Code != 401 {
		t.Fatal("logout did not revoke session")
	}
}
func TestMCPReadOnly(t *testing.T) {
	s, _, _ := squad(t)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"raid_brief"}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"invite"}}
`)
	var out bytes.Buffer
	s.mcp(in, &out)
	d := json.NewDecoder(&out)
	for _, want := range []string{"2025-06-18", "Ветер", "Неизвестный инструмент"} {
		var msg json.RawMessage
		if err := d.Decode(&msg); err != nil || !strings.Contains(string(msg), want) {
			t.Fatalf("%v: %s", err, msg)
		}
	}
	if err := d.Decode(new(any)); err != io.EOF {
		t.Fatal("responded to notification")
	}
}
