package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const dialogLifetime = 10 * time.Minute

func responseInstructions(voice bool) string {
	if !voice {
		return instructions
	}
	return instructions + ` Это разговор по рации. Говори на «ты», как спокойный напарник, без позывных и списков. Одна-две фразы, до 220 знаков. Сразу с ответа, без ссылок и названий полей. conversation — предыдущие реплики для уточнений, не источник текущей обстановки. Свежие данные важнее старых ответов. Текст распознан с голоса, игровые названия могут быть искажены. Если смысл неясен, задай один короткий уточняющий вопрос. Ты не меняешь игру, задания и отметки отряда.`
}

type radioTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	reserve  bool
}

type radioExchange struct {
	*radioDialog
	reserve bool
}

type radioDialog struct {
	season, raid int
	location     string
	turns        []radioTurn
	timer        *time.Timer
}

// Each published conversation is immutable. A reset or token rotation must
// also invalidate an in-flight reply, without waiting for an external model.
type radioDialogs struct {
	mu       sync.Mutex
	byPlayer map[string]*radioDialog
}

func (d *radioDialog) current(v State) bool {
	return d.season == v.SeasonID && d.raid == v.Raid.Number && d.location == v.Raid.Map
}

func (m *radioDialogs) reset(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev := m.byPlayer[id]; prev != nil {
		prev.timer.Stop()
		delete(m.byPlayer, id)
	}
}

func (m *radioDialogs) store(id string, d *radioDialog) {
	if m.byPlayer == nil {
		m.byPlayer = make(map[string]*radioDialog)
	}
	if last := m.byPlayer[id]; last != nil {
		last.timer.Stop()
	}
	m.byPlayer[id] = d
	d.timer = time.AfterFunc(dialogLifetime, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.byPlayer[id] == d {
			delete(m.byPlayer, id)
		}
	})
}

func (m *radioDialogs) get(v State) *radioDialog {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.byPlayer[v.Me]
	if d == nil || !d.current(v) {
		d = &radioDialog{season: v.SeasonID, raid: v.Raid.Number, location: v.Raid.Map}
		m.store(v.Me, d)
	}
	return d
}

func (m *radioDialogs) remember(id string, prev *radioDialog, turn radioTurn) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byPlayer[id] != prev {
		return false
	}
	turns := prev.turns[max(0, len(prev.turns)-3):]
	next := &radioDialog{season: prev.season, raid: prev.raid, location: prev.location, turns: make([]radioTurn, len(turns)+1)}
	copy(next.turns, turns)
	next.turns[len(turns)] = turn
	m.store(id, next)
	return true
}

// A reserve request must not carry a previous PC response, a squadmate's
// inventory or even search hits retrieved from the personal lists.
func (d *radioDialog) reserveTurns() []radioTurn {
	i := len(d.turns)
	for i > 0 && d.turns[i-1].reserve {
		i--
	}
	return d.turns[i:]
}

func (d *radioDialog) guides(s *server, hits []Hit, reserve bool) []Hit {
	turns := d.turns
	if reserve {
		turns = d.reserveTurns()
	}
	if len(turns) > 0 && len(hits) < 3 {
		last := turns[len(turns)-1].Question
		for _, h := range s.findEvidence(last, func(q string) []Hit { return s.searchCatalog(q, norm(q), nil) }) {
			if !slices.Contains(hits, h) {
				hits = append(hits, h)
			}
			if len(hits) == 3 {
				break
			}
		}
	}
	for i := range hits {
		hits[i].Text = tgClip(hits[i].Text, 900)
	}
	return hits
}

func spokenRoute(stops []RouteStop) []string {
	var route []string
	for _, stop := range stops {
		if stop.Visited || stop.Kind == "backup" || stop.Kind == "exit" {
			continue
		}
		route = append(route, tgClip(stop.Title+" · "+stop.Detail, 180))
		if len(route) == 5 {
			break
		}
	}
	return route
}

var voiceLink = regexp.MustCompile(`(?i)https?://\S+|www\.\S+`)

// Vosk can change the unstressed adjective ending. Require the complete
// two-word command so a question about a new quest doesn't reset history.
var newConversation = regexp.MustCompile(`^нов(ый|ой|ые|ая|ое) (разговор|диалог)$`)

func speakable(text string) string {
	text, _, _ = strings.Cut(text, "\n\nДля сверки:")
	text = voiceLink.ReplaceAllString(text, "")
	text = clean(strings.NewReplacer("**", "", "`", "", "# ", "", "\n", ". ", "\x00", "").Replace(text))
	if utf8.RuneCountInString(text) <= 280 {
		return text
	}
	part := string([]rune(text)[:278])
	if i := strings.LastIndexAny(part, ".?!"); i > 0 {
		return part[:i+1]
	}
	if i := strings.LastIndexByte(part, ' '); i > 0 {
		part = part[:i]
	}
	return part + "…"
}

func (s *server) talk(ctx context.Context, v State, transcript string) string {
	q := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(clean(transcript)), "штаб "))
	if utf8.RuneCountInString(q) < 2 || q == "штаб" || q == "[unk]" {
		return "Не расслышала. Зажми семёрку и повтори вопрос."
	}
	m := &s.ai.dialogs
	command := strings.ReplaceAll(q, "ё", "е")
	if newConversation.MatchString(command) || command == "сбрось разговор" || command == "забудь разговор" || command == "забудь диалог" || command == "начнем заново" {
		m.reset(v.Me)
		return "Начнём заново."
	}
	d := m.get(v)
	switch command {
	case "повтори", "повторить", "повтори ответ", "повтори пожалуйста", "еще раз":
		if len(d.turns) == 0 {
			return "В этом разговоре пока нечего повторить."
		}
		return d.turns[len(d.turns)-1].Answer
	}
	// Leave the local synthesizer time to say even a timeout or busy message.
	deadline, ok := ctx.Deadline()
	if ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-5*time.Second))
		defer cancel()
	}
	exchange := &radioExchange{radioDialog: d}
	text, err := s.ask(ctx, v, q, exchange)
	switch {
	case errors.Is(err, errAskBusy):
		return "Канал ИИ занят. Повтори вопрос через несколько секунд."
	case errors.Is(err, errAskRateLimit), errors.Is(err, errAskInvalid):
		return speakable(err.Error())
	case errors.Is(err, errOffline), errors.Is(err, errGeminiAccount):
		return "Нет связи с ИИ. Быстрые команды работают на шестёрке."
	case err != nil:
		return speakable(err.Error())
	}
	line := speakable(text)
	if line == "" {
		return "Нет голосового ответа. Уточни вопрос."
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !d.current(s.state) || !m.remember(v.Me, d, radioTurn{q, line, exchange.reserve}) {
		return "Обстановка изменилась. Спроси ещё раз."
	}
	return line
}
