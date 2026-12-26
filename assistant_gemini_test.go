package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testGeminiReply = `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Проверь в клиенте."}}]}`

func TestGeminiExplicitLoopbackConfig(t *testing.T) {
	const local = "http://127.0.0.1:18989/v1/chat/completions"
	t.Setenv("EFT_FALLBACK_KEY", "")
	t.Setenv("EFT_FALLBACK_KEY_FILE", "")
	t.Setenv("EFT_FALLBACK_MODEL", "")
	t.Setenv("EFT_FALLBACK_URL", local)
	if configuredGateway() != nil {
		t.Fatal("URL without credentials enabled the reserve")
	}
	t.Setenv("EFT_FALLBACK_KEY", "one\ntwo")
	if configuredGateway() != nil {
		t.Fatal("accepted a multiline key")
	}
	t.Setenv("EFT_FALLBACK_KEY", "local-key")
	for _, endpoint := range []string{
		"", "http://127.0.0.1:18989/admin/", local + "?secret=value", local + "#fragment",
		"http://user@127.0.0.1:18989/v1/chat/completions", "http://192.168.1.1:80/v1/chat/completions",
		"http://127.0.0.1.example.org:18989/v1/chat/completions", "http://[::]:18989/v1/chat/completions",
	} {
		t.Setenv("EFT_FALLBACK_URL", endpoint)
		if configuredGateway() != nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
}

func TestGeminiWithoutPC(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-key" {
			t.Error("wrong chat completion route or authorization")
		}
		var req struct {
			Model    string
			Tools    json.RawMessage
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "gemini-auto" || req.Tools != nil ||
			len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
			t.Error("expected one text-only temporary-mode question")
			return
		}
		prompt := req.Messages[1].Content
		var input struct{ Question, Mode, Map string }
		if json.Unmarshal([]byte(prompt), &input) != nil || input.Question != "Дефицит" || input.Mode == "" ||
			input.Map != "Лес" || !strings.Contains(prompt, "3 Salewa") {
			t.Error("missing question, map, mode or public evidence")
		}
		if strings.Contains(prompt, "PRIVATE") || strings.Contains(prompt, "local-key") {
			t.Error("private context reached Gemini")
		}
		io.WriteString(w, testGeminiReply)
	}))
	defer h.Close()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("local-key\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EFT_FALLBACK_URL", h.URL+"/v1/chat/completions")
	t.Setenv("EFT_FALLBACK_KEY", "")
	t.Setenv("EFT_FALLBACK_KEY_FILE", path)
	t.Setenv("EFT_FALLBACK_MODEL", "")
	s, lead, buddy := squad(t)
	s.state.Plan = []string{"PRIVATE plan"}
	s.state.Raid.Map = "woods"
	s.state.Raid.Pins = []Pin{{Label: "PRIVATE marker"}}
	s.state.Raid.Exits = []Exit{{Name: "PRIVATE exit"}}
	player(s.state, lead).Goal = "PRIVATE goal"
	player(s.state, buddy).Name = "PRIVATE member"
	player(s.state, buddy).Needs = []Need{{Item: "Дефицит", Count: 3}}
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	if err := s.control(ctx, &wg); err != nil {
		t.Fatal(err)
	}
	if !s.View(lead).AI || s.ai.online.Load() {
		t.Fatal("reserve availability should not mark the PC connected")
	}
	text, err := s.Ask(ctx, lead, "Дефицит")
	if err != nil || !strings.HasPrefix(text, "Gemini (резерв):\nПроверь") || !strings.Contains(text, "https://") {
		t.Fatalf("missing reserve answer or public sources: %q, %v", text, err)
	}
	if _, err := s.Ask(ctx, lead, "Дефицит"); !errors.Is(err, errAskRateLimit) || calls.Load() != 1 {
		t.Fatal("reserve bypassed the cooldown")
	}
}

func TestGeminiBridgeFailover(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response answer
		reserve  bool
	}{
		{"success", answer{Text: "Основной ответ"}, false},
		{"moderation", answer{Error: "content_policy_violation"}, false},
		{"model failure", answer{Error: "model unavailable"}, true},
		{"disconnect", answer{}, true},
		{"cancel", answer{}, false},
		{"timeout", answer{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				data, _ := io.ReadAll(r.Body)
				if strings.Contains(string(data), "PRIVATE") {
					t.Error("reused primary payload after failover")
				}
				io.WriteString(w, testGeminiReply)
			}))
			defer h.Close()
			s, lead, buddy := squad(t)
			player(s.state, lead).Name = "PRIVATE player"
			s.ai.fallback.Store(&geminiGateway{h.URL, "local-key", "gemini-auto"})
			s.ai.jobs = make(chan request)
			serverConn, pc := net.Pipe()
			changed, stopped := s.Updates(), make(chan struct{})
			go func() {
				defer close(stopped)
				defer serverConn.Close()
				s.serveBridge(t.Context(), serverConn, serverConn)
			}()
			defer func() { pc.Close(); <-stopped }()
			<-changed
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			type result struct {
				text string
				err  error
			}
			done := make(chan result, 1)
			go func() {
				text, err := s.Ask(ctx, lead, "Дефицит")
				done <- result{text, err}
			}()
			pc.SetDeadline(time.Now().Add(4 * time.Second))
			var payload struct{ Me string }
			if json.NewDecoder(pc).Decode(&payload) != nil || payload.Me != "PRIVATE player" {
				t.Fatal("PC did not receive primary context")
			}
			switch tc.name {
			case "cancel":
				cancel()
			case "disconnect":
				pc.Close()
			case "timeout": // No PC response within its share of the deadline.
			default:
				if err := json.NewEncoder(pc).Encode(tc.response); err != nil {
					t.Fatal(err)
				}
			}
			got := <-done
			if tc.reserve {
				if got.err != nil || !strings.HasPrefix(got.text, "Gemini") || calls.Load() != 1 {
					t.Fatalf("missing failover: %+v", got)
				}
			} else if calls.Load() != 0 || (tc.name == "success") != (got.err == nil) {
				t.Fatalf("unexpected result or reserve attempt: %+v", got)
			}
			if tc.name == "timeout" || tc.name == "cancel" {
				if _, err := s.Ask(t.Context(), buddy, "Дефицит"); !errors.Is(err, errAskBusy) {
					t.Fatal("accepted another question before draining the PC response")
				}
			}
			if s.ai.used != 1 {
				t.Fatalf("one question charged %d times", s.ai.used)
			}
		})
	}
}

func TestGeminiFirstRunRequiresOwnerConsent(t *testing.T) {
	var ready atomic.Bool
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if ready.Load() {
			io.WriteString(w, testGeminiReply)
			return
		}
		w.WriteHeader(502)
		io.WriteString(w, `{"error":{"code":"NATIVE_PRECONDITION_REQUIRED","message":"private diagnostic"}}`)
	}))
	defer h.Close()
	s, lead, buddy := squad(t)
	s.ai.fallback.Store(&geminiGateway{h.URL, "local-key", "gemini-auto"})
	if _, err := s.Ask(t.Context(), lead, "Дефицит"); err != errGeminiAccount {
		t.Fatalf("commander must see the consent hint, got %v", err)
	}
	if _, err := s.Ask(t.Context(), buddy, "Дефицит"); err != errOffline {
		t.Fatalf("account issue leaked to a player: %v", err)
	}
	ready.Store(true)
	s.ai.last[lead] = time.Time{}
	if text, err := s.Ask(t.Context(), lead, "Дефицит"); err != nil || !strings.Contains(text, "Проверь в клиенте") {
		t.Fatalf("reserve did not recover without re-pairing: %q, %v", text, err)
	}
}

func TestGeminiRejectsRedirectAndRevokedKey(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "local-key: private diagnostic", http.StatusUnauthorized)
	}))
	defer h.Close()
	s, lead, buddy := squad(t)
	s.ai.fallback.Store(&geminiGateway{h.URL, "local-key", "gemini-auto"})
	if _, err := s.Ask(t.Context(), lead, "Дефицит"); err != errOffline || calls.Load() != 1 {
		t.Fatal("redirect followed or provider error exposed")
	}
	if _, err := s.Ask(t.Context(), buddy, "Дефицит"); err != errOffline || calls.Load() != 2 || s.ai.available() {
		t.Fatal("rejected credentials should disable the reserve without exposing diagnostics")
	}
}
