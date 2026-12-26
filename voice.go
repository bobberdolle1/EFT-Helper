package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

type speechChannel string

const (
	quickVoice  speechChannel = "voice"
	chatVoice   speechChannel = "talk"
	voiceWAVMax               = 5 << 20
)

func voiceChannel(path string) speechChannel {
	switch path {
	case "/api/radio/voice":
		return quickVoice
	case "/api/radio/talk":
		return chatVoice
	}
	return ""
}

func (ch speechChannel) maxPCM() int {
	if ch == chatVoice {
		return 18 * 32000
	}
	return 6 * 32000 // mono PCM16 LE at 16 kHz
}

func (ch speechChannel) timeout() time.Duration {
	if ch == chatVoice {
		return 20 * time.Second
	}
	return 22 * time.Second
}

var (
	voiceSlots    = make(chan struct{}, 2)
	errVoiceInput = errors.New("invalid PCM")
	errVoiceBusy  = errors.New("Радиоканал занят")
)

func (s *server) serveVoice(w http.ResponseWriter, r *http.Request, id string, ch speechChannel) {
	wav, err := s.voiceReply(r.Context(), id, r.Body, ch)
	switch {
	case errors.Is(err, errVoiceInput):
		fail(w, 400, fmt.Sprintf("Нужна запись от 0,25 до %d секунд", ch.maxPCM()/32000))
	case errors.Is(err, errVoiceBusy):
		fail(w, 429, errVoiceBusy.Error())
	case err != nil:
		fail(w, 503, "Голосовой канал недоступен")
	default:
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(wav)
	}
}

func voiceAudio(data []byte) bool {
	return len(data) >= 44 && len(data) <= voiceWAVMax && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE"
}

// A private Unix socket, never the portal proxy, carries audio to local speech engines.
func (s *server) voiceReply(ctx context.Context, id string, input io.Reader, ch speechChannel) ([]byte, error) {
	if id == "" {
		return nil, errAccess
	}
	select {
	case voiceSlots <- struct{}{}:
		defer func() { <-voiceSlots }()
	default:
		return nil, errVoiceBusy
	}
	pcm, err := io.ReadAll(io.LimitReader(input, int64(ch.maxPCM()+1)))
	if err != nil || len(pcm) < 8000 || len(pcm) > ch.maxPCM() || len(pcm)%2 != 0 {
		return nil, errVoiceInput
	}
	ctx, cancel := context.WithTimeout(ctx, ch.timeout())
	defer cancel()
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(s.dir, "voice.sock"))
		},
	}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	post := func(path, typ string, body []byte, limit int64) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/"+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", typ)
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("speech service: %d", res.StatusCode)
		}
		return io.ReadAll(io.LimitReader(res.Body, limit+1))
	}
	path := "recognize"
	if ch == chatVoice {
		path = "transcribe"
	}
	data, err := post(path, "application/octet-stream", pcm, 4096)
	if err != nil {
		return nil, err
	}
	var transcript struct {
		Text string `json:"text"`
	}
	if err = json.Unmarshal(data, &transcript); err != nil {
		return nil, err
	}
	v := s.View(id)
	if player(v, id) == nil {
		return nil, errAccess
	}
	var line string
	if ch == chatVoice {
		line = s.talk(ctx, v, transcript.Text)
	} else {
		line = voiceBrief(v, transcript.Text)
		if line == "" {
			line = "Не разобрал. Скажи: куда идти дальше, какой выход, что собрать, у кого ключи или итоги рейда."
		}
		line = tgClip(clean(line), 175)
	}
	line = tgClip(spokenTerms.Replace(line), 480)
	data, err = post("speak", "text/plain; charset=utf-8", []byte(line), voiceWAVMax)
	if err != nil {
		return nil, err
	}
	if !voiceAudio(data) {
		return nil, errors.New("invalid voice response")
	}
	return data, nil
}

var spokenTerms = strings.NewReplacer("FIR", "из рейда", "×", " — ", " · ", ". ", "→", ", ")

// The quick channel never contacts a model.
func voiceBrief(s State, text string) string {
	q := strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(q, word) {
				return true
			}
		}
		return false
	}
	var lines []string
	switch {
	case has("итог", "результат", "разбор", "потерял", "после рейда"):
		if len(s.After) == 0 {
			return "Завершённых рейдов пока нет."
		}
		return strings.Join(s.After, ". ")
	case has("выход", "выйти", "эваку", "экстракт", "план б", "план бы", "запасн"):
		if !s.Raid.Active {
			return "Рейд ещё не начался. Сверьте выходы после появления."
		}
		for _, e := range s.Raid.Exits {
			if e.Verdict == "yes" {
				lines = append(lines, e.Name)
			}
		}
		if len(lines) == 0 {
			return "Нет общего подтверждённого выхода. Дважды нажмите О и сверьте список."
		}
		// Use the same backup and UN failure warnings as Plan B.
		if len(s.Plan) >= 2 {
			return strings.Join(s.Plan[:2], ". ")
		}
		return "Подтверждён: " + lines[0]
	case has("лут", "собир", "собрат", "брать", "нужн", "искать", "найти", "подбират") && !has("ключ"):
		for _, p := range s.Players {
			if !p.Joined || p.Status != "alive" {
				continue
			}
			for _, n := range p.Needs {
				if n.Found >= n.Count {
					continue
				}
				line := fmt.Sprintf("%s: %s, ещё %d", p.Name, n.Item, n.Count-n.Found)
				if n.FIR {
					line += " из рейда"
				}
				lines = append(lines, line)
				if len(lines) == 4 {
					return strings.Join(lines, ". ")
				}
			}
		}
		if len(lines) == 0 {
			return "В списке отряда нет недостающих предметов."
		}
	case has("ключ"):
		for _, p := range s.Players {
			if p.Joined && p.Status == "alive" && p.Keys != "" {
				lines = append(lines, p.Name+": "+p.Keys)
			}
		}
		if len(lines) == 0 {
			return "У отряда не отмечено ключей."
		}
	case has("жив", "отряд", "состав"):
		for _, p := range s.Players {
			if p.Joined && p.Status == "alive" {
				lines = append(lines, p.Name)
			}
		}
		if len(lines) == 0 {
			return "На карте никого не осталось."
		}
		return "В строю: " + strings.Join(lines, ", ")
	case has("куда", "дальше", "задач", "задан", "маршрут", "цель", "цели", "квест", "план", "делать", "идти", "точка"):
		if me := player(s, s.Me); me != nil && s.Raid.Active && me.Joined && me.Status != "alive" && len(s.After) > 0 {
			return strings.Join(s.After, ". ")
		}
		if i := nextStop(s.Route); i >= 0 {
			stop := s.Route[i]
			return fmt.Sprintf("Пункт %d. %s. %s", i+1, stop.Title, stop.Detail)
		}
		for _, stop := range s.Route {
			if stop.Visited || stop.Kind == "exit" || stop.Kind == "backup" {
				continue
			}
			return "Без привязки к карте: " + stop.Title + ". " + stop.Detail
		}
		return strings.Join(s.Plan[:min(len(s.Plan), 2)], ". ")
	}
	return strings.Join(lines, ". ")
}

func (cfg radioConfig) requestVoice(ctx context.Context, pcm []byte, ch speechChannel) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, ch.timeout()+6*time.Second)
	defer cancel()
	if cfg.Token == "" || cfg.PortalURL == "" {
		return nil, errors.New("voice requires a portal and radio token")
	}
	u := strings.TrimRight(cfg.PortalURL, "/") + "/api/radio/" + string(ch)
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(pcm))
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" && req.URL.Hostname() != "127.0.0.1" && req.URL.Hostname() != "localhost" {
		return nil, errors.New("voice requires HTTPS")
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "application/octet-stream")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("voice HTTP %d", res.StatusCode)
	}
	audio, err := io.ReadAll(io.LimitReader(res.Body, voiceWAVMax+1))
	if err != nil {
		return nil, err
	}
	if !voiceAudio(audio) {
		return nil, errors.New("voice unavailable")
	}
	return audio, nil
}
