package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestRadioDialogFollowUpAndPrivacy(t *testing.T) {
	s, a, b := squad(t)
	v := move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "pin", Extra: "rally", Value: "Сбор у метро", X: 40, Y: 30})
	v = s.View(a)
	s.ai.online.Store(true)
	s.ai.jobs = make(chan request)
	ask := func(q, answerText string) string {
		t.Helper()
		reply := make(chan string, 1)
		go func() { reply <- s.talk(t.Context(), v, q) }()
		select {
		case req := <-s.ai.jobs:
			s.ai.bridgeBusy.Store(false)
			req.done <- answer{Text: answerText}
			line := <-reply
			if strings.Contains(line, "https://") || !strings.Contains(answerText, line) {
				t.Fatalf("unexpected spoken text: %q", line)
			}
			return string(req.payload)
		case msg := <-reply:
			t.Fatalf("model did not receive question: %s", msg)
		case <-time.After(4 * time.Second):
			t.Fatal("model call timed out")
		}
		return ""
	}
	first := ask("штаб какой ключ нужен для операции водолей", "Нужен ключ от комнаты 206.\n\nДля сверки:\nhttps://example.com/")
	if !strings.Contains(first, "Сбор у метро") || !strings.Contains(first, "какой ключ нужен") || !strings.Contains(first, `"voice":true`) {
		t.Fatalf("missing route: %s", first)
	}
	if got := s.talk(t.Context(), v, "повтори"); got != "Нужен ключ от комнаты 206." || s.ai.used != 1 {
		t.Fatalf("repeat spent a question or read links: %s", got)
	}
	if got := s.talk(t.Context(), s.View(b), "повтори"); !strings.Contains(got, "нечего") {
		t.Fatal("cross-player leak", got)
	}
	s.ai.last[a] = time.Time{}
	follow := ask("а если его нет", "Спроси у отряда.")
	if !strings.Contains(follow, "Нужен ключ от комнаты 206.") || !strings.Contains(follow, "а если его нет") {
		t.Fatal("previous exchange missing", follow)
	}
	s.talk(t.Context(), v, "новый разговор")
	if got := s.talk(t.Context(), v, "повтори"); !strings.Contains(got, "нечего") || s.ai.used != 2 {
		t.Fatal("reset failed", got)
	}
}

func TestRadioDialogLifetimeAndTokenChange(t *testing.T) {
	s, a, _ := squad(t)
	v := move(t, s, a, Action{Kind: "join", On: true})
	book := &s.ai.dialogs
	remember := func(q string) {
		t.Helper()
		if !book.remember(a, book.get(v), radioTurn{Question: q, Answer: q}) {
			t.Fatal("lost turn")
		}
	}
	for _, q := range []string{"первая", "вторая", "третья", "четвёртая", "пятая"} {
		remember(q)
	}
	if turns := book.get(v).turns; len(turns) != 4 || turns[0].Question != "вторая" {
		t.Fatal(turns)
	}
	old := book.get(v)
	if _, err := s.MintRadioToken(a); err != nil {
		t.Fatal(err)
	}
	if book.remember(a, old, radioTurn{Answer: "late answer"}) || len(book.get(v).turns) != 0 {
		t.Fatal("reconnected a stale radio conversation")
	}
	remember("в лобби")
	v = move(t, s, a, Action{Kind: "map", Value: "customs"})
	if len(book.get(v).turns) != 0 {
		t.Fatal("old map")
	}
	v = move(t, s, a, Action{Kind: "launch"})
	remember("в рейде")
	v = move(t, s, a, Action{Kind: "next"})
	if len(book.get(v).turns) != 0 {
		t.Fatal("old raid")
	}
	remember("личное")
	s.talk(t.Context(), v, "штаб новые разговор")
	if got := s.talk(t.Context(), v, "повтори"); !strings.Contains(got, "нечего") {
		t.Fatal("voice reset with an unstressed ending retained previous response", got)
	}
	remember("личное")
	if err := s.RevokeRadioToken(a); err != nil {
		t.Fatal(err)
	}
	if len(book.get(v).turns) != 0 {
		t.Fatal("revoked token retained history")
	}
}

func TestRadioDialogGeminiOnlyGetsOwnTurns(t *testing.T) {
	s, a, _ := squad(t)
	v := s.View(a)
	v.Plan = []string{"PRIVATE plan"}
	book := &s.ai.dialogs
	book.remember(a, book.get(v), radioTurn{Question: "PRIVATE query", Answer: "Gemini (резерв):\nPRIVATE primary"})
	requests := make(chan string, 2)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 {
			t.Error("bad payload")
			return
		}
		requests <- req.Messages[1].Content
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Сверь комнату в общежитии."}}]}`)
	}))
	defer h.Close()
	s.ai.fallback.Store(&geminiGateway{h.URL, "test-token", "gemini-auto"})
	for _, q := range []string{"где искать воду", "а этаж какой"} {
		if text := s.talk(t.Context(), v, q); !strings.Contains(text, "общежитии") {
			t.Fatal(text)
		}
		s.ai.last[a] = time.Time{}
	}
	first, next := <-requests, <-requests
	if strings.Contains(first+next, "PRIVATE") || !strings.Contains(next, "где искать воду") || !strings.Contains(next, "общежитии") {
		t.Fatalf("reserve context: %q", next)
	}
}

func TestRadioLocalAnswerAndReserveFollowUp(t *testing.T) {
	s, a, _ := squad(t)
	v := move(t, s, a, Action{Kind: "join", On: true})
	g := s.cat.guide("aquarius")
	g.Stops = []QuestStop{{
		Title:  "Найти воду в общежитии на локации Таможня",
		Points: []questPoint{{Floor: "2 этаж"}},
		Keys:   []string{"Ключ от комнаты 206"},
	}}
	s.ai.bridgeBusy.Store(true) // a previous request is still draining
	if got := s.talk(t.Context(), v, "штаб кто жив"); !strings.Contains(got, "Ветер") {
		t.Fatal(got)
	}
	for _, q := range []string{"где найти часы по заданию водолей", "где найти воду по заданию водолей и дефицит", "какой выход нужен для задания"} {
		if got, _ := s.radioFact(v, q); got != "" {
			t.Fatal(q, got)
		}
	}
	q := "где найти воду по задание водолей"
	line := s.talk(t.Context(), v, q)
	if !strings.Contains(line, "Таможня") || !strings.Contains(line, "2 этаж") || !strings.Contains(line, "206") || s.ai.used != 0 || s.talk(t.Context(), v, "повтори") != line {
		t.Fatal("local objective or repeat failed", line)
	}
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(body, []byte("Водолей")) || bytes.Contains(body, []byte(q)) || bytes.Contains(body, []byte("Ветер")) {
			t.Error("reserve needs the public quest but no local utterances", err)
		}
		io.WriteString(w, testGeminiReply)
	}))
	defer h.Close()
	s.ai.fallback.Store(&geminiGateway{h.URL, "test-token", "gemini-auto"})
	if got := s.talk(t.Context(), v, "а если ключа нет"); !strings.Contains(got, "Проверь в клиенте") || s.ai.used != 1 {
		t.Fatal(got)
	}
}

func TestRadioModelStall(t *testing.T) {
	s, a, _ := squad(t)
	v := s.View(a)
	synctest.Test(t, func(t *testing.T) {
		s.ai.jobs = make(chan request, 1)
		s.ai.online.Store(true)
		start := time.Now()
		got := s.talk(t.Context(), v, "как пройти таможню без брони")
		if waited := time.Since(start); waited > 10*time.Second || !strings.Contains(got, "Нет связи") || s.ai.used != 1 {
			t.Fatalf("stalled PC: %q after %s", got, waited)
		}
		if line := s.talk(t.Context(), v, "повтори"); !strings.Contains(line, "нечего") {
			t.Fatal("remembered a timed out reply", line)
		}
	})
}

func TestRadioDialogSilenceAndLimits(t *testing.T) {
	s, a, _ := squad(t)
	if reply := s.talk(t.Context(), s.View(a), " "); !strings.Contains(reply, "расслышала") || s.ai.used != 0 {
		t.Fatal(reply)
	}
	tok, err := s.MintRadioToken(a)
	if err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	for _, tc := range []struct {
		tok          string
		length, code int
	}{{"wrong", 9000, 401}, {tok, chatVoice.maxPCM() + 2, 400}, {tok, 5000, 400}, {tok, 12345, 400}} {
		r := httptest.NewRequest("POST", "/api/radio/talk", bytes.NewReader(make([]byte, tc.length)))
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("Authorization", "Bearer "+tc.tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("size %d: %d %s", tc.length, w.Code, w.Body.String())
		}
	}
}
