package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type geminiGateway struct {
	endpoint string
	key      string
	model    string
}

var (
	errGeminiAccount = errors.New("Google не разрешил запрос. Владельцу нужно проверить первый запуск и условия в приложении Gemini на подключённом аккаунте.")
	errGeminiKey     = errors.New("ключ шлюза отклонён")
	gatewayKey       = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	gatewayModel     = regexp.MustCompile(`^gemini-[A-Za-z0-9._-]+$`)
	gatewayHTTP      = &http.Client{
		Timeout: 25 * time.Second,
		// No ProxyFromEnvironment, connection retries or redirect hops with the bearer key.
		Transport:     &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
)

// Only an explicit numeric loopback socket is trusted. Never resolve hostnames
// or accept a path/query that can route the key to a different API.
func configuredGateway() *geminiGateway {
	endpoint := strings.TrimSpace(os.Getenv("EFT_FALLBACK_URL"))
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.EscapedPath() != "/v1/chat/completions" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	addr, err := netip.ParseAddrPort(u.Host)
	if err != nil || !addr.Addr().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return nil
	}
	key := strings.TrimSpace(os.Getenv("EFT_FALLBACK_KEY"))
	if key == "" {
		path := strings.TrimSpace(os.Getenv("EFT_FALLBACK_KEY_FILE"))
		if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		key = strings.TrimSpace(string(data))
	}
	model := strings.TrimSpace(env("EFT_FALLBACK_MODEL", "gemini-auto"))
	if len(key) > 4096 || !gatewayKey.MatchString(key) || !gatewayModel.MatchString(model) {
		return nil
	}
	return &geminiGateway{endpoint: endpoint, key: key, model: model}
}

// Keep this boundary independent of State and the PC payload. In particular,
// neither a provider error nor a reasoning/tool message is a player answer.
func (g *geminiGateway) complete(ctx context.Context, question, mode, mapName string, guides []Hit, dialog *radioDialog) (string, error) {
	fields := map[string]any{"question": question, "mode": mode, "map": mapName, "guides": guides}
	if dialog != nil {
		fields["conversation"] = dialog.reserveTurns()
	}
	prompt, _ := json.Marshal(fields)
	body, _ := json.Marshal(map[string]any{
		"model": g.model,
		"messages": []map[string]string{
			{"role": "system", "content": responseInstructions(dialog != nil)},
			{"role": "user", "content": string(prompt)},
		},
		"stream": false,
		"store":  false,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", errOffline
	}
	req.Header.Set("Authorization", "Bearer "+g.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := gatewayHTTP.Do(req)
	if err != nil {
		return "", errOffline
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errGeminiKey
	}
	if resp.StatusCode != http.StatusOK {
		// Login alone may succeed while the provider still requires consent.
		// Never forward the response body or accept terms on a player's behalf.
		var detail struct{ Error struct{ Code string } }
		if resp.StatusCode == http.StatusBadGateway && json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&detail) == nil &&
			detail.Error.Code == "NATIVE_PRECONDITION_REQUIRED" {
			return "", errGeminiAccount
		}
		return "", errOffline
	}
	const maxResponse = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return "", errOffline
	}
	var result struct {
		Error      *json.RawMessage `json:"error"`
		Incomplete bool             `json:"incomplete"`
		Choices    []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Role      string            `json:"role"`
				Content   string            `json:"content"`
				ToolCalls []json.RawMessage `json:"tool_calls"`
				Refusal   string            `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &result) != nil || result.Error != nil || result.Incomplete || len(result.Choices) == 0 {
		return "", errOffline
	}
	choice := result.Choices[0]
	msg := choice.Message
	if (choice.Finish != "" && choice.Finish != "stop") || (msg.Role != "" && msg.Role != "assistant") ||
		len(msg.ToolCalls) != 0 || msg.Refusal != "" || strings.Contains(msg.Content, g.key) {
		return "", errOffline
	}
	return shortAnswer(msg.Content), nil
}
