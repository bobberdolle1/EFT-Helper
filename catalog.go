package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

const season1ID = "69e232a764dfe95549003f0f"

var (
	_ CatalogRefresher   = (*index)(nil)
	_ TaskDetailProvider = (*index)(nil)
	_ CultistProvider    = (*index)(nil)
	_ ModifiersProvider  = (*index)(nil)
	_ StatusProvider     = (*index)(nil)
)

var activeIndex atomic.Pointer[index]

func init() {
	taskDetailsHook = func(questID string) ([]GuideNeed, []string) {
		if idx := activeIndex.Load(); idx != nil {
			return idx.TaskDetails(questID)
		}
		return nil, nil
	}
}

// Refresh builds a replacement privately. Searches only see complete, immutable snapshots.
type index struct {
	path         string
	apiBase      string
	statusURL    string
	bsgStatusURL string
	httpClient   *http.Client

	refresh sync.Mutex
	current atomic.Pointer[catalogSnapshot]

	// Conditional HTTP cache for pvp-season/season (guarded by refresh mutex).
	seasonETag     string
	seasonMod      string
	cachedSeason   catalogSeason
	cachedMods     []Modifier
	hasSeasonCache bool

	statusMu    sync.Mutex
	statusCache struct {
		status  string
		message string
		checked time.Time
	}
}

type catalogSeason struct {
	ID, Name   string
	NameEn     string `json:",omitempty"`
	Start, End int64  // Unix milliseconds in the JSON API; End == 0 allowed when BSG hasn't set end date yet
}

func isSeason1Name(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(low, "kord") || strings.Contains(low, "корд")
}

func (s catalogSeason) active(now time.Time) bool {
	if s.ID == "" || s.ID == season1ID {
		return false
	}
	if isSeason1Name(s.Name) || isSeason1Name(s.NameEn) {
		return false
	}
	nowMs := now.UnixMilli()
	if s.Start <= 0 || nowMs < s.Start {
		return false
	}
	if s.End > 0 && nowMs >= s.End {
		return false
	}
	return true
}

func (s catalogSeason) label() string {
	if s.ID == "" {
		return ""
	}
	name := strings.TrimSpace(s.Name)
	en := strings.TrimSpace(s.NameEn)
	if strings.Contains(strings.ToLower(name), "untar") {
		return name
	}
	if strings.Contains(strings.ToLower(en), "untar") {
		if name != "" && !strings.EqualFold(name, en) {
			return name + " (" + en + ")"
		}
		return en
	}
	if name != "" {
		return name
	}
	if en != "" {
		return en
	}
	return "Сезонный PvP"
}

type catalogMapExtract struct {
	Name   string  `json:"name"`
	Kind   string  `json:"kind,omitempty"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	HasPos bool    `json:"hasPos,omitempty"`
	Side   string  `json:"side,omitempty"`
}

type catalogHeader struct {
	Season      catalogSeason // zero value means regular, never a previous season
	Fetched     time.Time
	Count       int
	MapIDs      map[string]string              `json:",omitempty"`
	MapExtracts map[string][]catalogMapExtract `json:",omitempty"`
	Modifiers   []Modifier                     `json:",omitempty"`
	ItemsETag   string                         `json:",omitempty"`
	ItemsMod    string                         `json:",omitempty"`
	TasksETag   string                         `json:",omitempty"`
	TasksMod    string                         `json:",omitempty"`
}

type catalogSnapshot struct {
	catalogHeader
	rows []catalogEntry
}

type catalogEntry struct {
	Hit
	ItemID        string      `json:",omitempty"`
	QuestID       string      `json:",omitempty"`
	MapID         string      `json:",omitempty"`
	Names         string      // searchable RU/EN names, abbreviations and synonyms
	Details       string      `json:",omitempty"` // normalized objectives or ingredients
	Prices        string      `json:",omitempty"`
	FleaLow       int         `json:",omitempty"`
	FleaAvg       int         `json:",omitempty"`
	FleaCurrency  string      `json:",omitempty"`
	BasePrice     int         `json:",omitempty"`
	CultistOK     bool        `json:",omitempty"`
	Updated       int64       `json:",omitempty"`
	Trader        string      `json:",omitempty"`
	MinLevel      int         `json:",omitempty"`
	Needs         []GuideNeed `json:",omitempty"`
	Keys          []string    `json:",omitempty"`
	Prerequisites []string    `json:",omitempty"`
	Unlocks       []string    `json:",omitempty"`
}

func (s *catalogSnapshot) usable(now time.Time) bool {
	if s == nil || s.Fetched.After(now.Add(time.Minute)) {
		return false
	}
	if s.Season.ID == "" {
		return true
	}
	return s.Season.active(now) && s.Fetched.UnixMilli() >= s.Season.Start && now.Sub(s.Fetched) < 24*time.Hour
}

func (i *index) client() *http.Client {
	if i != nil && i.httpClient != nil {
		return i.httpClient
	}
	return http.DefaultClient
}

func (i *index) apiURL(path string) string {
	base := catalogAPI
	if i != nil && i.apiBase != "" {
		base = i.apiBase
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + strings.TrimPrefix(path, "/")
}

func loadIndex(dataDir string) *index {
	i := &index{path: filepath.Join(dataDir, "catalog-v1.jsonl")}
	activeIndex.Store(i)
	f, err := os.Open(i.path)
	if err != nil {
		return i
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 48<<20))
	s := &catalogSnapshot{}
	if d.Decode(&s.catalogHeader) != nil || !s.usable(time.Now()) || s.Count <= 0 || s.Count > 100000 {
		return i
	}
	s.rows = make([]catalogEntry, 0, s.Count)
	for n := 0; n < s.Count; n++ {
		var r catalogEntry
		if d.Decode(&r) != nil {
			return i
		}
		if r.Title == "" || r.Names == "" || !catalogLink(r.URL) {
			return i
		}
		s.rows = append(s.rows, r)
	}
	i.current.Store(s)
	return i
}

func (i *index) save(s *catalogSnapshot) error {
	dir := filepath.Dir(i.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "catalog-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	defer os.Remove(tmpPath)
	w := bufio.NewWriterSize(f, 64<<10)
	encoder := json.NewEncoder(w)
	header := s.catalogHeader
	header.Count = len(s.rows)
	err = encoder.Encode(header)
	for n := 0; err == nil && n < len(s.rows); n++ {
		err = encoder.Encode(&s.rows[n])
	}
	if err == nil {
		err = w.Flush()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmpPath, i.path)
}

func (i *index) Refresh(ctx context.Context) error {
	if !i.refresh.TryLock() {
		return nil
	}
	defer i.refresh.Unlock()
	return i.refreshLocked(ctx, false)
}

// ForceRefresh bypasses the TTL and conditional 304 cache to rebuild immediately.
func (i *index) ForceRefresh(ctx context.Context) error {
	i.refresh.Lock()
	defer i.refresh.Unlock()
	return i.refreshLocked(ctx, true)
}

func (i *index) refreshLocked(ctx context.Context, force bool) error {
	season, liveMods, metaErr := i.fetchSeason(ctx, force)
	now := time.Now()
	old := i.current.Load()
	if metaErr != nil && !force && old.usable(now) && old.Season.ID != "" {
		// A network outage is not evidence that the season changed.
		return metaErr
	}
	if !season.active(now) {
		season = catalogSeason{}
		liveMods = nil
	}
	// Never delete old catalog-v1.jsonl or clear i.current before the new snapshot succeeds!
	ttl := 24 * time.Hour
	if season.ID != "" {
		ttl = 3 * time.Hour
	}
	if !force && old.usable(now) && old.Season == season && now.Sub(old.Fetched) < ttl {
		if len(liveMods) > 0 && len(old.Modifiers) == 0 {
			updated := *old
			updated.Modifiers = slices.Clone(liveMods)
			i.current.Store(&updated)
			_ = i.save(&updated)
		}
		return metaErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	mode := "regular"
	if season.ID != "" {
		mode = "pvp-season"
	}

	// Conditional ETag/Last-Modified check on items+tasks when refreshing an already-usable same-season snapshot.
	var preItems, preTasks *http.Response
	defer func() {
		if preItems != nil {
			preItems.Body.Close()
		}
		if preTasks != nil {
			preTasks.Body.Close()
		}
	}()
	if !force && old.usable(now) && old.Season == season &&
		(old.ItemsETag != "" || old.ItemsMod != "") &&
		(old.TasksETag != "" || old.TasksMod != "") {
		itemsRes, itemsNotMod, err1 := i.conditionalGet(ctx, mode+"/items", old.ItemsETag, old.ItemsMod)
		if err1 == nil && itemsNotMod {
			tasksRes, tasksNotMod, err2 := i.conditionalGet(ctx, mode+"/tasks", old.TasksETag, old.TasksMod)
			if err2 == nil && tasksNotMod {
				updated := *old
				updated.Fetched = now.UTC()
				if len(liveMods) > 0 {
					updated.Modifiers = slices.Clone(liveMods)
				}
				i.current.Store(&updated)
				return errors.Join(metaErr, i.save(&updated))
			}
			preTasks = tasksRes
		} else {
			preItems = itemsRes
		}
	}

	s, err := i.fetchCatalog(ctx, season, liveMods, preItems, preTasks)
	// Ownership of preItems/preTasks bodies was transferred to fetchCatalog if non-nil.
	preItems, preTasks = nil, nil

	if err != nil && season.ID != "" && !old.usable(now) && ctx.Err() == nil {
		// During a rollover the seasonal endpoints can appear staggered; fall back to regular.
		metaErr = errors.Join(metaErr, err)
		s, err = i.fetchCatalog(ctx, catalogSeason{}, nil, nil, nil)
	}
	if err != nil {
		// Keep old snapshot & old catalog-v1.jsonl intact on failure!
		return errors.Join(metaErr, err)
	}
	i.current.Store(s)
	return errors.Join(metaErr, i.save(s))
}

func (i *index) Notice() string {
	s := i.current.Load()
	if !s.usable(time.Now()) {
		return "Только местные памятки. Данные UNTAR пока не подтверждены."
	}
	label := "Обычный PvP (regular), не UNTAR"
	if s.Season.ID != "" {
		label = s.Season.label()
	}
	return fmt.Sprintf("%s · справочник tarkov.dev от %s. Условия рейда сверяйте в игре.", label, s.Fetched.UTC().Format("02.01.2006 15:04 UTC"))
}

// SeasonModifiers implements ModifiersProvider.
// Prefers live perks.personal[] from active pvp-season/season, falling back to builtin Season 2 list.
func (i *index) SeasonModifiers() []Modifier {
	s := i.current.Load()
	if s != nil && s.usable(time.Now()) && s.Season.ID != "" && len(s.Modifiers) > 0 {
		return slices.Clone(s.Modifiers)
	}
	return slices.Clone(season2Modifiers)
}

// TaskDetails implements TaskDetailProvider.
func (i *index) TaskDetails(questID string) ([]GuideNeed, []string) {
	raw := strings.TrimPrefix(strings.TrimSpace(questID), "eft:")
	if raw == "" {
		return nil, nil
	}
	if s := i.current.Load(); s != nil && s.usable(time.Now()) {
		for n := range s.rows {
			r := &s.rows[n]
			if r.QuestID == "" {
				continue
			}
			if r.QuestID == raw || matchCuratedQuestID(r) == questID {
				if len(r.Needs) > 0 || len(r.Keys) > 0 {
					return slices.Clone(r.Needs), slices.Clone(r.Keys)
				}
			}
		}
	}
	if b, ok := builtinQuestBundles[questID]; ok {
		return slices.Clone(b.needs), slices.Clone(b.keys)
	}
	return nil, nil
}

// CultistCandidates implements CultistProvider using live item basePrice (RUB) for 350k / 400k rituals.
func (i *index) CultistCandidates() []CultistCandidate {
	const (
		thresh350k = 350001
		thresh400k = 400000
	)
	s := i.current.Load()
	if s == nil || !s.usable(time.Now()) {
		return fallbackCultistCandidates()
	}

	budgetPatterns := []string{
		"mp5", "mp5sd", "g28", "slimdiary", "дневник", "ssd", "sas", "smt",
		"moonshine", "самогон", "bitcoin", "биткоин", "stm9",
	}
	isBudgetPick := func(r *catalogEntry) bool {
		for _, p := range budgetPatterns {
			if strings.Contains(r.Names, p) {
				return true
			}
		}
		return false
	}

	var budget, high []catalogEntry
	for n := range s.rows {
		r := s.rows[n]
		if r.ItemID == "" || r.BasePrice <= 0 {
			continue
		}
		if !r.CultistOK {
			continue
		}
		if isBudgetPick(&r) && r.BasePrice*5 >= thresh350k {
			budget = append(budget, r)
		} else if r.BasePrice >= 70001 {
			high = append(high, r)
		}
	}
	if len(budget) == 0 && len(high) == 0 {
		// Small test/live snapshots: include any valid items with BasePrice > 0.
		for n := range s.rows {
			r := s.rows[n]
			if r.ItemID != "" && r.BasePrice > 0 && r.CultistOK {
				high = append(high, r)
			}
		}
	}
	if len(budget) == 0 && len(high) == 0 {
		return fallbackCultistCandidates()
	}

	// Sort budget picks by closest reasonable basePrice to 80k-200k, then title.
	slices.SortStableFunc(budget, func(a, b catalogEntry) int {
		if a.BasePrice != b.BasePrice {
			return b.BasePrice - a.BasePrice
		}
		return strings.Compare(a.Title, b.Title)
	})
	// Sort high-value items by highest BasePrice descending, then title.
	slices.SortStableFunc(high, func(a, b catalogEntry) int {
		if a.BasePrice != b.BasePrice {
			return b.BasePrice - a.BasePrice
		}
		return strings.Compare(a.Title, b.Title)
	})

	formatCandidate := func(r catalogEntry) CultistCandidate {
		qty := (thresh400k + r.BasePrice - 1) / r.BasePrice
		if qty < 1 {
			qty = 1
		}
		var parts []string
		if qty <= 5 {
			parts = append(parts, fmt.Sprintf("%d шт. = %d ₽ (порог 400k)", qty, qty*r.BasePrice))
		} else if r.BasePrice*5 >= thresh350k {
			parts = append(parts, fmt.Sprintf("5 шт. = %d ₽ (порог 350k)", 5*r.BasePrice))
		} else {
			parts = append(parts, fmt.Sprintf("5 шт. = %d ₽", 5*r.BasePrice))
		}
		if r.Prices != "" {
			first, _, _ := strings.Cut(r.Prices, ";")
			parts = append(parts, strings.TrimSpace(first))
		} else if r.FleaLow > 0 {
			cur := r.FleaCurrency
			if cur == "" {
				cur = "RUB"
			}
			parts = append(parts, fmt.Sprintf("Барахолка ~%d %s", r.FleaLow, cur))
		}
		return CultistCandidate{
			Title:     r.Title,
			BaseValue: r.BasePrice,
			Price:     strings.Join(parts, " · "),
			URL:       r.URL,
		}
	}

	seen := make(map[string]bool, 12)
	out := make([]CultistCandidate, 0, 12)
	for _, r := range budget {
		if len(out) >= 6 {
			break
		}
		if seen[r.ItemID] {
			continue
		}
		seen[r.ItemID] = true
		out = append(out, formatCandidate(r))
	}
	for _, r := range high {
		if len(out) >= 12 {
			break
		}
		if seen[r.ItemID] {
			continue
		}
		seen[r.ItemID] = true
		out = append(out, formatCandidate(r))
	}
	return out
}

func fallbackCultistCandidates() []CultistCandidate {
	return []CultistCandidate{
		{Title: "5 × MP5 (от Миротворца) или 5 × Slim Diary", BaseValue: 400000, Price: "Порог 400k базовой цены"},
		{Title: "2 × Самогон / SSD + SAS (200k база)", BaseValue: 400000, Price: "Стабильный 400k сет на 6ч / 14ч"},
		{Title: "2 × MP5SD + 1 × Slim Diary / SMT", BaseValue: 400000, Price: "Бюджетный вариант от торговцев"},
		{Title: "G28 Patrol (бартер Миротворца за Labs Keycard)", BaseValue: 400000, Price: "1 предмет сразу даёт 400k+"},
	}
}

// BSGStatus implements StatusProvider with ~60s caching:
// primary json.tarkov.dev/status, fallback status.escapefromtarkov.com/api/global/status.
func (i *index) BSGStatus(ctx context.Context) (string, string, int64) {
	i.statusMu.Lock()
	if !i.statusCache.checked.IsZero() && time.Since(i.statusCache.checked) < 60*time.Second {
		st, msg, ts := i.statusCache.status, i.statusCache.message, i.statusCache.checked.Unix()
		i.statusMu.Unlock()
		return st, msg, ts
	}
	i.statusMu.Unlock()

	primary := i.statusURL
	if primary == "" {
		primary = env("TARKOV_STATUS_URL", "https://json.tarkov.dev/status")
	}
	fallback := i.bsgStatusURL
	if fallback == "" {
		fallback = env("BSG_STATUS_URL", "https://status.escapefromtarkov.com/api/global/status")
	}

	status, message := "unknown", "Статус серверов BSG недоступен"
	mapCode := func(code int, msg string, affected []string) (string, string) {
		var st, m string
		switch code {
		case 0:
			st, m = "online", "Серверы работают штатно"
		case 1:
			st, m = "updating", "Идёт установка обновления"
		case 2:
			st, m = "unstable", "Проблемы на серверах"
		case 3:
			st, m = "offline", "Технические работы"
		default:
			st = fmt.Sprintf("code-%d", code)
			m = "Нестандартный статус серверов"
		}
		if cleanMsg := clean(msg); cleanMsg != "" {
			m = cleanMsg
		} else if code != 0 && len(affected) > 0 {
			if len(affected) > 3 {
				affected = affected[:3]
			}
			m += " (" + strings.Join(affected, ", ") + ")"
		}
		return st, m
	}

	for _, u := range []string{primary, fallback} {
		if u == "" {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "Shtab/2.1 (private EFT squad tool)")
		res, err := i.client().Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, 256<<10))
		res.Body.Close()
		cancel()
		if readErr != nil || res.StatusCode != http.StatusOK {
			continue
		}
		var tarkovDev struct {
			Data struct {
				GeneralStatus *struct {
					Status  int    `json:"status"`
					Message string `json:"message"`
				} `json:"generalStatus"`
				CurrentStatuses []struct {
					Name   string `json:"name"`
					Status int    `json:"status"`
				} `json:"currentStatuses"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &tarkovDev) == nil && tarkovDev.Data.GeneralStatus != nil {
			var affected []string
			for _, svc := range tarkovDev.Data.CurrentStatuses {
				if svc.Status != 0 && svc.Name != "" && !strings.EqualFold(svc.Name, "Global") {
					affected = append(affected, svc.Name)
				}
			}
			status, message = mapCode(tarkovDev.Data.GeneralStatus.Status, tarkovDev.Data.GeneralStatus.Message, affected)
			break
		}
		var direct struct {
			Status  *int   `json:"status"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &direct) == nil && direct.Status != nil {
			status, message = mapCode(*direct.Status, direct.Message, nil)
			break
		}
	}

	now := time.Now()
	i.statusMu.Lock()
	i.statusCache.status = status
	i.statusCache.message = message
	i.statusCache.checked = now
	i.statusMu.Unlock()
	return status, message, now.Unix()
}

func endsWithDigit(s string) bool {
	var last rune
	for _, r := range s {
		last = r
	}
	return last != 0 && unicode.IsDigit(last)
}

func startsWithDigit(s string) bool {
	for _, r := range s {
		return unicode.IsDigit(r)
	}
	return false
}

// normalizeCatalogToken applies Cyrillic->Latin weapon/item aliases ONLY on whole-token
// boundaries (never inside words like "лампа", "компас", "комплект").
func normalizeCatalogToken(tok string, prevDigits, nextDigits bool) string {
	tok = strings.ReplaceAll(tok, "ё", "е")
	tok = strings.ReplaceAll(tok, "×", "x")
	switch tok {
	case "салева", "салеву", "салевы":
		return "salewa"
	case "ледекс", "ледх":
		return "ledx"
	case "аксу", "ак74у", "акс74у":
		return "aks74u"
	case "скс":
		return "sks"
	case "мп", "мр":
		return "mp"
	case "х":
		if prevDigits && nextDigits {
			return "x"
		}
		return tok
	}
	runes := []rune(tok)
	// Model prefixes like "мп133", "мр133", "мп5", "мп7а1" -> "mp133", "mp5", "mp7a1".
	if len(runes) >= 3 && runes[0] == 'м' && (runes[1] == 'п' || runes[1] == 'р') && unicode.IsDigit(runes[2]) {
		rest := strings.ReplaceAll(string(runes[2:]), "а", "a")
		return "mp" + rest
	}
	// Model/ammo prefixes like "м4", "м4а1", "м8", "м9", "м855", "м995" -> "m4", "m4a1", "m855", "m995".
	if len(runes) >= 2 && runes[0] == 'м' && unicode.IsDigit(runes[1]) {
		rest := strings.ReplaceAll(string(runes[1:]), "а", "a")
		return "m" + rest
	}
	// Replace Cyrillic 'х' with Latin 'x' ONLY between digits (calibers: 5,45х39 -> 545x39, 12х70 -> 12x70).
	for idx := 1; idx < len(runes)-1; idx++ {
		if runes[idx] == 'х' && unicode.IsDigit(runes[idx-1]) && unicode.IsDigit(runes[idx+1]) {
			runes[idx] = 'x'
		}
	}
	return string(runes)
}

// Ignore punctuation in model names and calibres: MP-133 / мр133, 5,45х39 / 5.45x39,
// without corrupting substrings inside Russian words (лампа, компас, комплект).
func catalogKey(text string) string {
	lower := strings.ToLower(text)
	rawTokens := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '×'
	})
	if len(rawTokens) == 0 {
		return ""
	}
	normTokens := make([]string, 0, len(rawTokens))
	for idx, tok := range rawTokens {
		// Split on '×' inside tokens like "5×45" or "12×70" cleanly.
		if strings.ContainsRune(tok, '×') && tok != "×" {
			tok = strings.ReplaceAll(tok, "×", "x")
		}
		prevDigits := idx > 0 && endsWithDigit(rawTokens[idx-1])
		nextDigits := idx+1 < len(rawTokens) && startsWithDigit(rawTokens[idx+1])
		normTokens = append(normTokens, normalizeCatalogToken(tok, prevDigits, nextDigits))
	}
	// Combine split Russian model tokens like "акс" + "74у" -> "aks74u".
	var b strings.Builder
	for idx := 0; idx < len(normTokens); idx++ {
		if idx+1 < len(normTokens) && (normTokens[idx] == "акс" || normTokens[idx] == "ак") && normTokens[idx+1] == "74у" {
			b.WriteString("aks74u")
			idx++
			continue
		}
		b.WriteString(normTokens[idx])
	}
	return b.String()
}

func catalogNames(parts ...string) string {
	var b strings.Builder
	b.WriteByte('\n')
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		if key := catalogKey(part); key != "" && !seen[key] {
			seen[key] = true
			b.WriteString(key)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func formatPriceAge(d time.Duration) string {
	if d < time.Minute {
		return "только что"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dм назад", int(d/time.Minute))
	}
	return fmt.Sprintf("%dч назад", int(d/time.Hour))
}

func hasShortTokenPrefix(text, prefix string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, tok := range tokens {
		if strings.HasPrefix(normalizeCatalogToken(tok, false, false), prefix) {
			return true
		}
	}
	return false
}

func (i *index) Search(query string) []Hit {
	now := time.Now()
	s := i.current.Load()
	if !s.usable(now) {
		return nil
	}
	var terms []string
	for word := range strings.FieldsSeq(query) {
		switch strings.ToLower(word) {
		case "цена", "цены", "купить", "сколько", "стоит", "price":
			continue
		}
		if k := catalogKey(word); k != "" {
			terms = append(terms, k)
		}
	}
	if len(terms) == 0 {
		return nil
	}
	key := strings.Join(terms, "")
	shortKey := len([]rune(key)) <= 2
	prefix, exact := "\n"+key, "\n"+key+"\n"
	type match struct {
		row   *catalogEntry
		score int
	}
	var best [8]match
	for n := range s.rows {
		r := &s.rows[n]
		score := 0
		switch {
		case strings.Contains(r.Names, exact):
			score = 10
		case strings.Contains(r.Names, prefix):
			score = 8
		case shortKey && hasShortTokenPrefix(r.Title, key):
			score = 7
		case !shortKey && strings.Contains(r.Names, key):
			score = 6
		default:
			if shortKey {
				score = 0
				break
			}
			score = 4
			for _, k := range terms {
				if strings.Contains(r.Names, k) {
					continue
				}
				if !strings.Contains(r.Details, k) {
					score = 0
					break
				}
				score = 2
			}
		}
		if score == 0 {
			continue
		}
		if r.Prices != "" || r.FleaLow > 0 || r.FleaAvg > 0 {
			score++
		}
		if score <= best[len(best)-1].score {
			continue
		}
		j := len(best) - 1
		for j > 0 && score > best[j-1].score {
			best[j] = best[j-1]
			j--
		}
		best[j] = match{r, score}
	}
	label := "Обычный PvP (не UNTAR)"
	if s.Season.ID != "" {
		label = s.Season.label()
	}
	var hits []Hit
	for _, m := range best {
		r := m.row
		if r == nil {
			break
		}
		h := r.Hit
		h.Text = label + " · " + h.Text
		// Align price display window with catalog 24h TTL (instead of vanishing after 6h),
		// while still blocking pre-season prices in UNTAR mode!
		updated := time.Unix(r.Updated, 0).UTC()
		priceFresh := r.Updated > 0 &&
			!updated.After(now.Add(time.Minute)) &&
			now.Sub(updated) <= 24*time.Hour &&
			(s.Season.Start == 0 || updated.UnixMilli() >= s.Season.Start)
		if priceFresh {
			age := formatPriceAge(max(0, now.Sub(updated)))
			if r.Prices != "" {
				h.Text += fmt.Sprintf("\nПокупка (%s · %s): %s", age, updated.Format("02.01 15:04 UTC"), r.Prices)
			}
			if r.FleaLow > 0 || r.FleaAvg > 0 {
				cur := r.FleaCurrency
				if cur == "" {
					if s.Season.ID != "" {
						cur = "EUR"
					} else {
						cur = "RUB"
					}
				}
				switch {
				case r.FleaLow > 0 && r.FleaAvg > 0:
					h.Text += fmt.Sprintf("\nБарахолка (%s): от %d %s · ср. 24ч %d %s", age, r.FleaLow, cur, r.FleaAvg, cur)
				case r.FleaLow > 0:
					h.Text += fmt.Sprintf("\nБарахолка (%s): от %d %s", age, r.FleaLow, cur)
				default:
					h.Text += fmt.Sprintf("\nБарахолка (%s): ср. 24ч %d %s", age, r.FleaAvg, cur)
				}
			}
		}
		hits = append(hits, h)
	}
	return hits
}
