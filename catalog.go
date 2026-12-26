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
	regular atomic.Pointer[armShelf]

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
	Code   string  `json:"code,omitempty"`
	Kind   string  `json:"kind,omitempty"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	HasPos bool    `json:"hasPos,omitempty"`
	Side   string  `json:"side,omitempty"`
}

type catalogHeader struct {
	Season                  catalogSeason // zero value means regular, never a previous season
	Fetched                 time.Time
	Count                   int
	MapIDs                  map[string]string              `json:",omitempty"`
	MapExtracts             map[string][]catalogMapExtract `json:",omitempty"`
	Modifiers               []Modifier                     `json:",omitempty"`
	ItemsETag               string                         `json:",omitempty"`
	ItemsMod                string                         `json:",omitempty"`
	TasksETag               string                         `json:",omitempty"`
	TasksMod                string                         `json:",omitempty"`
	HasArmory, MarketClosed bool                           `json:",omitempty"`
	HasQuestStops           bool                           `json:",omitempty"`
	UnreliableTraders       bool                           `json:",omitempty"`
}

type catalogSnapshot struct {
	catalogHeader
	rows  []catalogEntry
	tasks map[string]*catalogEntry
	gear  *armShelf
}

// A rollover can re-stamp thousands of last season's fire-sale offers as new.
// Check the population, not individual bargains. Run on old disk caches too.
func (s *catalogSnapshot) screenTraders() {
	if s.Season.ID == "" || s.UnreliableTraders {
		return
	}
	var sample, low int
	for i := range s.rows {
		r := &s.rows[i]
		if r.Equipment == nil || r.BasePrice < 1000 {
			continue
		}
		for _, o := range r.Equipment.Offers {
			if o.Currency == "RUB" && o.Price > 0 {
				sample++
				if o.Price < r.BasePrice/10 {
					low++
				}
				break
			}
		}
	}
	if sample < 50 || low*2 <= sample {
		return
	}
	s.UnreliableTraders = true
	for i := range s.rows {
		r := &s.rows[i]
		r.Prices, r.Updated = "", 0
		if r.Equipment != nil {
			r.Equipment.Offers = nil
		}
	}
}

// Catalog() also asks for empty bundles. Don't scan all items and quests for each card.
func (s *catalogSnapshot) indexTasks() {
	s.screenTraders()
	s.gear = newArmShelf(s)
	s.tasks = make(map[string]*catalogEntry, 512)
	for n := range s.rows {
		r := &s.rows[n]
		if r.QuestID == "" {
			continue
		}
		s.tasks[r.QuestID] = r
		if id := matchCuratedQuestID(r); id != "" {
			s.tasks[id] = r
		}
	}
}

type catalogEntry struct {
	Hit
	ItemID        string      `json:",omitempty"`
	QuestID       string      `json:",omitempty"`
	MapID         string      `json:",omitempty"`
	QuestMaps     []string    `json:",omitempty"`
	Stops         []QuestStop `json:",omitempty"`
	Names         string      // searchable RU/EN names, abbreviations and synonyms
	Details       string      `json:",omitempty"` // normalized objectives or ingredients
	Prices        string      `json:",omitempty"`
	FleaLow       int         `json:",omitempty"`
	FleaAvg       int         `json:",omitempty"`
	FleaScanned   int64       `json:",omitempty"`
	BasePrice     int         `json:",omitempty"`
	CultistOK     bool        `json:",omitempty"`
	Equipment     *armItem    `json:",omitempty"`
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
	s.indexTasks()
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
	if old.usable(now) && old.Season.ID != "" {
		// A failed request or a stale CDN copy of S1 must not roll back an active season.
		if metaErr != nil {
			return metaErr
		}
		if !season.active(now) && season.ID != old.Season.ID && season.Start <= old.Season.Start {
			return errors.New("tarkov.dev: получены метаданные предыдущего сезона")
		}
	}
	if !season.active(now) {
		season = catalogSeason{}
		liveMods = nil
	}
	// Both feeds change during a patch. A mode change bypasses this interval.
	interval := 3 * time.Hour
	if old != nil && old.UnreliableTraders {
		interval = 30 * time.Minute
	}
	// An older cache still works offline but a 304 cannot supply missing objectives.
	reusable := !force && old.usable(now) && old.HasArmory && old.HasQuestStops && old.Season == season
	if reusable && now.Sub(old.Fetched) < interval {
		if len(liveMods) > 0 && !slices.EqualFunc(old.Modifiers, liveMods, sameModifierText) {
			updated := *old
			updated.Modifiers = liveMods
			i.current.Store(&updated)
			return errors.Join(metaErr, i.save(&updated))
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
	if reusable &&
		(old.ItemsETag != "" || old.ItemsMod != "") &&
		(old.TasksETag != "" || old.TasksMod != "") {
		itemsRes, itemsNotMod, err1 := i.conditionalGet(ctx, mode+"/items", old.ItemsETag, old.ItemsMod)
		if err1 != nil {
			return errors.Join(metaErr, err1)
		}
		if itemsNotMod {
			tasksRes, tasksNotMod, err2 := i.conditionalGet(ctx, mode+"/tasks", old.TasksETag, old.TasksMod)
			if err2 != nil {
				return errors.Join(metaErr, err2)
			}
			if tasksNotMod {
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
	if s.UnreliableTraders {
		label += " · аномальные цены торговцев скрыты"
	}
	return fmt.Sprintf("%s · справочник tarkov.dev от %s. Условия рейда сверяйте в игре.", label, s.Fetched.UTC().Format("02.01.2006 15:04 UTC"))
}

func sameModifierText(a, b Modifier) bool {
	return a.ID == b.ID && a.Name == b.Name && a.NameEn == b.NameEn && a.Summary == b.Summary
}

// The planner validates with season2Modifiers. Never offer IDs, costs or
// conflicts it cannot apply, even when loading an older cached perk list.
func (i *index) SeasonModifiers() []Modifier {
	mods := slices.Clone(season2Modifiers)
	s := i.current.Load()
	if s.usable(time.Now()) && s.Season.ID != "" {
		for _, live := range s.Modifiers {
			for n := range mods {
				m := &mods[n]
				if m.ID == live.ID && m.Points == live.Points {
					m.Name, m.NameEn, m.Summary = live.Name, live.NameEn, live.Summary
					break
				}
			}
		}
	}
	return mods
}

// TaskDetails implements TaskDetailProvider.
func (i *index) TaskDetails(questID string) ([]GuideNeed, []string) {
	raw := strings.TrimPrefix(strings.TrimSpace(questID), "eft:")
	if raw == "" {
		return nil, nil
	}
	if s := i.current.Load(); s.usable(time.Now()) {
		if r := s.tasks[raw]; r != nil && (len(r.Needs) > 0 || len(r.Keys) > 0) {
			return slices.Clone(r.Needs), slices.Clone(r.Keys)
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
	now := time.Now()
	s := i.current.Load()
	if !s.usable(now) {
		return fallbackCultistCandidates()
	}

	// Choose ordinary consumables close to a threshold, not the most valuable
	// possessions in the stash (secure containers, quest letters, keycards).
	type pick struct {
		row            *catalogEntry
		qty, threshold int
	}
	var picks []pick
	for n := range s.rows {
		r := &s.rows[n]
		if !r.CultistOK || r.BasePrice < (thresh350k+4)/5 || r.BasePrice > thresh400k {
			continue
		}
		threshold := thresh400k
		if r.BasePrice*5 < threshold {
			threshold = thresh350k
		}
		qty := (threshold + r.BasePrice - 1) / r.BasePrice
		picks = append(picks, pick{r, qty, threshold})
	}
	if len(picks) == 0 {
		return fallbackCultistCandidates()
	}
	slices.SortFunc(picks, func(a, b pick) int {
		if diff := (a.qty*a.row.BasePrice - a.threshold) - (b.qty*b.row.BasePrice - b.threshold); diff != 0 {
			return diff
		}
		return strings.Compare(a.row.Title, b.row.Title)
	})
	picks = picks[:min(len(picks), 12)]
	out := make([]CultistCandidate, 0, len(picks))
	for _, p := range picks {
		r := p.row
		price := fmt.Sprintf("%d шт. = %d ₽ (порог %dk)", p.qty, p.qty*r.BasePrice, p.threshold/1000)
		if r.Prices != "" && s.freshPrice(r.Updated, now) {
			first, _, _ := strings.Cut(r.Prices, ";")
			price += " · " + first
		} else if r.FleaLow > 0 && s.freshPrice(r.FleaScanned, now) {
			price += fmt.Sprintf(" · Барахолка ~%d RUB/шт.", r.FleaLow)
		}
		out = append(out, CultistCandidate{Title: r.Title, BaseValue: r.BasePrice, Price: price, URL: r.URL})
	}
	return out
}

func fallbackCultistCandidates() []CultistCandidate {
	return []CultistCandidate{
		{Title: "Самогон «Лютый Топорист»", BaseValue: 200000, Price: "Ориентир обычного PvP: 2 шт. = 400 000 ₽"},
		{Title: "SSD", BaseValue: 80000, Price: "Ориентир обычного PvP: 5 шт. = 400 000 ₽"},
		{Title: "Тонкий ежедневник", BaseValue: 71000, Price: "Ориентир обычного PvP: 5 шт. = 355 000 ₽"},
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
		req.Header.Set("User-Agent", userAgent)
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

func (s *catalogSnapshot) freshPrice(timestamp int64, now time.Time) bool {
	at := time.Unix(timestamp, 0)
	return timestamp > 0 && !at.After(now.Add(time.Minute)) && now.Sub(at) <= 24*time.Hour && at.UnixMilli() >= s.Season.Start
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
		if (r.Prices != "" && s.freshPrice(r.Updated, now)) || ((r.FleaLow > 0 || r.FleaAvg > 0) && s.freshPrice(r.FleaScanned, now)) {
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
		if r.Prices != "" && s.freshPrice(r.Updated, now) {
			updated := time.Unix(r.Updated, 0).UTC()
			h.Text += fmt.Sprintf("\nПокупка (%s · %s): %s", formatPriceAge(now.Sub(updated)), updated.Format("02.01 15:04 UTC"), r.Prices)
		}
		if (r.FleaLow > 0 || r.FleaAvg > 0) && s.freshPrice(r.FleaScanned, now) {
			// tarkov-api/datasources/items.mjs reports these fields in RUB,
			// not in the currency accepted by the in-game Peace Market.
			h.Text += "\nБарахолка (" + formatPriceAge(now.Sub(time.Unix(r.FleaScanned, 0))) + "):"
			if r.FleaLow > 0 {
				h.Text += fmt.Sprintf(" от %d RUB", r.FleaLow)
			}
			if r.FleaAvg > 0 {
				if r.FleaLow > 0 {
					h.Text += " ·"
				}
				h.Text += fmt.Sprintf(" ср. 24ч %d RUB", r.FleaAvg)
			}
			if s.Season.ID != "" {
				h.Text += " · оценка tarkov.dev, не цена в евро"
			}
		}
		hits = append(hits, h)
	}
	return hits
}
