package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVoiceUsesOnlyLiveSquadAndValidExit(t *testing.T) {
	v := State{Me: "a", Players: []Player{
		{ID: "a", Name: "Первый", Joined: true, Status: "alive", Keys: "206", Needs: []Need{{Item: "Салева", Count: 3, Found: 1, FIR: true}}},
		{ID: "b", Name: "Второй", Joined: true, Status: "dead", Keys: "308", Needs: []Need{{Item: "Бинт", Count: 2}}},
	}, Raid: Raid{Active: true, Group: true, Exits: []Exit{{Name: "Машина", Kind: "car", Closed: true}}}, Route: []RouteStop{{Kind: "quest", Title: "Общежитие", Detail: "второй этаж"}}}
	v.brief(Catalog{})
	for _, pair := range [][2]string{{"штаб куда идти дальше", "Общежитие"}, {"какой выход", "Нет общего"}, {"есть ключи", "206"}, {"кому что нужно", "ещё 2 из рейда"}, {"кто жив", "Первый"}, {"итоги", "пока нет"}} {
		answer := voiceBrief(v, pair[0])
		if !strings.Contains(answer, pair[1]) || strings.Contains(answer, "Второй") || strings.Contains(answer, "308") || strings.Contains(answer, "Бинт") || strings.Contains(answer, "Машина") {
			t.Errorf("%q got %q", pair[0], answer)
		}
	}
	v.Players[0].Exits = []string{"Мост"}
	v.Raid.Exits = append(v.Raid.Exits, Exit{Name: "Мост", Kind: "normal"})
	v.brief(Catalog{})
	if result := voiceBrief(v, "как выйти"); !strings.Contains(result, "Мост") {
		t.Fatal(result)
	}
	if voiceBrief(v, "погода в москве") != "" {
		t.Fatal("unrecognized speech triggered a command")
	}
}

func TestVoiceBoundsAndCredentials(t *testing.T) {
	s, a, _ := squad(t)
	tok, err := s.MintRadioToken(a)
	if err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	for _, tc := range []struct {
		token, typ   string
		size, status int
	}{
		{"wrong", "application/octet-stream", 10000, 401}, {tok, "application/json", 10000, 415},
		{tok, "application/octet-stream", 5000, 400}, {tok, "application/octet-stream", 8001, 400}, {tok, "application/octet-stream", quickVoice.maxPCM() + 2, 400},
	} {
		r := httptest.NewRequest("POST", "/api/radio/voice", bytes.NewReader(make([]byte, tc.size)))
		r.Header.Set("Content-Type", tc.typ)
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("size %d: %d %s", tc.size, w.Code, w.Body.String())
		}
	}
	var redirected bool
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer dest.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, 307) }))
	defer origin.Close()
	cfg := radioConfig{PortalURL: origin.URL, Token: tok}
	for _, ch := range []speechChannel{quickVoice, chatVoice} {
		if _, err := cfg.requestVoice(context.Background(), make([]byte, 9000), ch); err == nil || redirected {
			t.Fatal("voice must not be forwarded to redirects")
		}
	}
}
