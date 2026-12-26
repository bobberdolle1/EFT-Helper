package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	catalogAPI  = "https://json.tarkov.dev/"
	catalogWiki = "https://escapefromtarkov.fandom.com/wiki/"
	catalogHelp = "https://tarkov.help/ru/"
)

func catalogLink(link string) bool {
	return strings.HasPrefix(link, "https://tarkov.dev/") ||
		strings.HasPrefix(link, catalogWiki) ||
		strings.HasPrefix(link, "https://escapefromtarkov.fandom.com/") ||
		strings.HasPrefix(link, catalogHelp)
}

// Iterate either a keyed object or a list without retaining the whole response.
func catalogEach(d *json.Decoder, visit func(string, *json.Decoder) error) error {
	open, err := d.Token()
	if err != nil {
		return err
	}
	if open != json.Delim('{') && open != json.Delim('[') {
		return errors.New("expected catalog object or list")
	}
	for d.More() {
		var key string
		if open == json.Delim('{') {
			t, err := d.Token()
			if err != nil {
				return err
			}
			key = t.(string)
		}
		if err := visit(key, d); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

func catalogField(d *json.Decoder, field string, read func(*json.Decoder) error) error {
	found := false
	var skip json.RawMessage
	err := catalogEach(d, func(key string, d *json.Decoder) error {
		if key != field {
			return d.Decode(&skip)
		}
		if found {
			return fmt.Errorf("duplicate field: %s", key)
		}
		found = true
		return read(d)
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("missing field: %s", field)
	}
	return nil
}

func decodeCatalogStream(path string, body io.Reader, read func(*json.Decoder) error) error {
	d := json.NewDecoder(io.LimitReader(body, 48<<20))
	if err := catalogField(d, "data", read); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("%s: invalid JSON tail", path)
	}
	return nil
}

func (i *index) conditionalGet(ctx context.Context, path, etag, lastMod string) (*http.Response, bool, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, i.apiURL(path), nil)
	if err != nil {
		cancel()
		return nil, false, err
	}
	req.Header.Set("User-Agent", "Shtab/2.1 (private EFT squad tool)")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastMod != "" {
		req.Header.Set("If-Modified-Since", lastMod)
	}
	res, err := i.client().Do(req)
	if err != nil {
		cancel()
		return nil, false, err
	}
	if res.StatusCode == http.StatusNotModified {
		res.Body.Close()
		cancel()
		return nil, true, nil
	}
	if res.StatusCode != http.StatusOK {
		status := res.Status
		res.Body.Close()
		cancel()
		return nil, false, fmt.Errorf("%s: %s", path, status)
	}
	// Tie cancel to body close so the caller owns closing the response cleanly.
	res.Body = &cancelReadCloser{ReadCloser: res.Body, cancel: cancel}
	return res, false, nil
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (i *index) catalogData(ctx context.Context, path string, read func(*json.Decoder) error) (etag, lastMod string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.apiURL(path), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Shtab/2.1 (private EFT squad tool)")
	res, err := i.client().Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("%s: %s", path, res.Status)
	}
	etag = res.Header.Get("ETag")
	lastMod = res.Header.Get("Last-Modified")
	if err := decodeCatalogStream(path, res.Body, read); err != nil {
		return "", "", err
	}
	return etag, lastMod, nil
}

type apiSeasonPerk struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Points           *int     `json:"points"`
	ExclusiveToPerks []string `json:"exclusiveToPerks"`
}

type apiSeason struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Perks struct {
		Common   []apiSeasonPerk `json:"common"`
		Personal []apiSeasonPerk `json:"personal"`
	} `json:"perks"`
}

func (i *index) fetchSeason(ctx context.Context, force bool) (catalogSeason, []Modifier, error) {
	var etag, mod string
	if !force && i.hasSeasonCache {
		etag, mod = i.seasonETag, i.seasonMod
	}
	res, notMod, err := i.conditionalGet(ctx, "pvp-season/season", etag, mod)
	if err != nil {
		return catalogSeason{}, nil, err
	}
	if notMod {
		return i.cachedSeason, slices.Clone(i.cachedMods), nil
	}
	defer res.Body.Close()

	var raw apiSeason
	if err := decodeCatalogStream("pvp-season/season", res.Body, func(d *json.Decoder) error { return d.Decode(&raw) }); err != nil {
		return catalogSeason{}, nil, err
	}
	if raw.ID == "" || raw.Start <= 0 || (raw.End > 0 && raw.End <= raw.Start) {
		return catalogSeason{}, nil, errors.New("season metadata mismatch")
	}

	// Fetch BOTH season_en and season_ru gracefully; never overwrite EN before checking!
	enNames := make(map[string]string)
	ruNames := make(map[string]string)
	_, _, enErr := i.catalogData(ctx, "pvp-season/season_en", func(d *json.Decoder) error { return d.Decode(&enNames) })
	_, _, ruErr := i.catalogData(ctx, "pvp-season/season_ru", func(d *json.Decoder) error { return d.Decode(&ruNames) })
	if enErr != nil && ruErr != nil {
		log.Printf("catalog: season translations unavailable (en=%v, ru=%v)", enErr, ruErr)
	}

	nameEn := strings.TrimSpace(enNames[raw.Name])
	nameRu := strings.TrimSpace(ruNames[raw.Name])
	// If API returned a direct name rather than "<id> name" key, keep it as fallback.
	if nameEn == "" && raw.Name != "" && raw.Name != raw.ID+" name" {
		nameEn = strings.TrimSpace(raw.Name)
	}
	if nameRu == "" {
		nameRu = nameEn
	}

	season := catalogSeason{
		ID:     raw.ID,
		Name:   nameRu,
		NameEn: nameEn,
		Start:  raw.Start,
		End:    raw.End,
	}
	var mods []Modifier
	if len(raw.Perks.Personal) > 0 {
		mods = parseSeasonModifiers(raw.Perks.Personal, enNames, ruNames)
	}

	i.seasonETag = res.Header.Get("ETag")
	i.seasonMod = res.Header.Get("Last-Modified")
	i.cachedSeason = season
	i.cachedMods = slices.Clone(mods)
	i.hasSeasonCache = true
	return season, mods, nil
}

func normPerkSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("'", "", "’", "", ".", "", ",", "", "!", "").Replace(s)
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// parseSeasonModifiers converts live pvp-season/season perks.personal[] + translations
// into Modifier records aligned with Season 2 canonical slug IDs and flags.
func parseSeasonModifiers(raw []apiSeasonPerk, en, ru map[string]string) []Modifier {
	byID := make(map[string]Modifier, len(season2Modifiers))
	byEn := make(map[string]Modifier, len(season2Modifiers))
	byRu := make(map[string]Modifier, len(season2Modifiers))
	for _, m := range season2Modifiers {
		byID[m.ID] = m
		if slug := normPerkSlug(m.NameEn); slug != "" {
			byEn[slug] = m
		}
		if rn := norm(m.Name); rn != "" {
			byRu[rn] = m
		}
	}

	type resolved struct {
		raw     apiSeasonPerk
		id      string
		nameRu  string
		nameEn  string
		descRu  string
		descEn  string
		matched bool
		static  Modifier
	}
	items := make([]resolved, 0, len(raw))
	idMap := make(map[string]string, len(raw))
	seen := make(map[string]bool, len(raw))

	for _, p := range raw {
		if strings.TrimSpace(p.ID) == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		nameEn := strings.TrimSpace(en[p.Name])
		if nameEn == "" && p.Name != "" && p.Name != p.ID+" name" {
			nameEn = strings.TrimSpace(p.Name)
		}
		nameRu := strings.TrimSpace(ru[p.Name])
		descRu := strings.TrimSpace(ru[p.Description])
		descEn := strings.TrimSpace(en[p.Description])

		var st Modifier
		matched := false
		if m, ok := byID[strings.ToLower(p.ID)]; ok {
			st, matched = m, true
		} else if slug := normPerkSlug(nameEn); slug != "" {
			if m, ok := byEn[slug]; ok {
				st, matched = m, true
			}
		}
		if !matched && nameRu != "" {
			if m, ok := byRu[norm(nameRu)]; ok {
				st, matched = m, true
			}
		}

		canonID := p.ID
		if matched {
			canonID = st.ID
		} else if slug := normPerkSlug(nameEn); slug != "" {
			canonID = slug
		}
		idMap[p.ID] = canonID
		items = append(items, resolved{
			raw: p, id: canonID, nameRu: nameRu, nameEn: nameEn,
			descRu: descRu, descEn: descEn, matched: matched, static: st,
		})
	}

	conflictSets := make(map[string]map[string]bool, len(items))
	addConflict := func(a, b string) {
		if a == "" || b == "" || a == b {
			return
		}
		if conflictSets[a] == nil {
			conflictSets[a] = map[string]bool{}
		}
		conflictSets[a][b] = true
	}
	for _, it := range items {
		for _, excl := range it.raw.ExclusiveToPerks {
			target := excl
			if mapped, ok := idMap[excl]; ok {
				target = mapped
			}
			addConflict(it.id, target)
			addConflict(target, it.id)
		}
	}

	out := make([]Modifier, 0, len(items))
	for _, it := range items {
		name := it.nameRu
		if name == "" && it.matched {
			name = it.static.Name
		}
		if name == "" {
			name = it.nameEn
		}
		if name == "" {
			name = it.id
		}
		nameEn := it.nameEn
		if nameEn == "" && it.matched {
			nameEn = it.static.NameEn
		}
		pts := 0
		if it.raw.Points != nil {
			pts = *it.raw.Points
		} else if it.matched {
			pts = it.static.Points
		}
		cat := "season"
		flag := ""
		if it.matched {
			cat = it.static.Category
			flag = it.static.Flag
		}
		summary := it.descRu
		if summary == "" && it.matched {
			summary = it.static.Summary
		}
		if summary == "" {
			summary = it.descEn
		}
		var conflicts []string
		for c := range conflictSets[it.id] {
			conflicts = append(conflicts, c)
		}
		slices.Sort(conflicts)

		out = append(out, Modifier{
			ID:        it.id,
			Name:      name,
			NameEn:    nameEn,
			Points:    pts,
			Category:  cat,
			Summary:   summary,
			Conflicts: conflicts,
			Flag:      flag,
		})
	}

	slices.SortStableFunc(out, func(a, b Modifier) int {
		// Positive perks (Points < 0) first ordered -1..-8, then drawbacks (Points >= 0) ordered 0..+8.
		aNeg, bNeg := a.Points < 0, b.Points < 0
		if aNeg != bNeg {
			if aNeg {
				return -1
			}
			return 1
		}
		if aNeg && a.Points != b.Points {
			return b.Points - a.Points
		}
		if !aNeg && a.Points != b.Points {
			return a.Points - b.Points
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

type catalogImport struct {
	idx                *index
	ctx                context.Context
	mode               string
	s                  *catalogSnapshot
	traders, tradersEn map[string]string
	quests, questsEn   map[string]string
	itemsRu, itemsEn   map[string]string
	itemIndex          map[string]int
}

func (c *catalogImport) data(set string, read func(*json.Decoder) error) (string, string, error) {
	return c.idx.catalogData(c.ctx, c.mode+"/"+set, read)
}

func (c *catalogImport) dictionary(set string) (map[string]string, error) {
	values := make(map[string]string)
	_, _, err := c.data(set, func(d *json.Decoder) error {
		return catalogEach(d, func(k string, d *json.Decoder) error {
			var raw json.RawMessage
			if err := d.Decode(&raw); err != nil {
				return err
			}
			var value string
			if err := json.Unmarshal(raw, &value); err != nil {
				log.Printf("catalog: skipping non-string translation %s[%s]", set, k)
				return nil
			}
			if strings.HasSuffix(k, " Description") {
				return nil
			}
			values[k] = strings.TrimSpace(value)
			return nil
		})
	})
	if err == nil && len(values) == 0 {
		err = fmt.Errorf("empty translations: %s", set)
	}
	return values, err
}

func (c *catalogImport) dictionaryPair(base string) (ru, en map[string]string, err error) {
	ru, ruErr := c.dictionary(base + "_ru")
	en, enErr := c.dictionary(base + "_en")
	if ruErr != nil && enErr != nil {
		return nil, nil, errors.Join(ruErr, enErr)
	}
	if ruErr != nil {
		log.Printf("catalog: %s_ru unavailable (%v), falling back to %s_en", base, ruErr, base)
		ru = map[string]string{}
	}
	if enErr != nil {
		log.Printf("catalog: %s_en unavailable (%v), continuing with %s_ru", base, enErr, base)
		en = map[string]string{}
	}
	return ru, en, nil
}

func (i *index) fetchCatalog(ctx context.Context, season catalogSeason, liveMods []Modifier, preItems, preTasks *http.Response) (*catalogSnapshot, error) {
	c := catalogImport{
		idx:       i,
		ctx:       ctx,
		mode:      "regular",
		itemIndex: make(map[string]int, 6000),
	}
	if season.ID != "" {
		c.mode = "pvp-season"
	}
	c.s = &catalogSnapshot{
		catalogHeader: catalogHeader{
			Season:      season,
			Fetched:     time.Now().UTC(),
			MapIDs:      make(map[string]string, 20),
			MapExtracts: make(map[string][]catalogMapExtract, 12),
			Modifiers:   slices.Clone(liveMods),
		},
		rows: make([]catalogEntry, 0, 7500),
	}
	var err error
	if c.traders, c.tradersEn, err = c.dictionaryPair("traders"); err != nil {
		if preItems != nil {
			preItems.Body.Close()
		}
		if preTasks != nil {
			preTasks.Body.Close()
		}
		return nil, err
	}
	if c.quests, c.questsEn, err = c.dictionaryPair("tasks"); err != nil {
		if preItems != nil {
			preItems.Body.Close()
		}
		if preTasks != nil {
			preTasks.Body.Close()
		}
		return nil, err
	}
	if err := c.items(preItems); err != nil {
		if preTasks != nil {
			preTasks.Body.Close()
		}
		return nil, err
	}
	// Non-fatal live maps fetch: dynamically learns new map ObjectIDs (including End of the Line)
	// and projects PMC extract coordinates without ever aborting catalog sync if absent.
	c.maps()
	if err := c.tasks(preTasks); err != nil {
		return nil, err
	}
	if err := c.economy(); err != nil {
		// Economy (hideout/crafts/barters) failure on wipe day should not wipe items & quests!
		log.Printf("catalog: economy sync warning (continuing with items+tasks): %v", err)
	}

	// Deterministic JSONL ordering across runs.
	slices.SortStableFunc(c.s.rows, func(a, b catalogEntry) int {
		rank := func(e catalogEntry) int {
			switch {
			case e.ItemID != "":
				return 0
			case e.QuestID != "":
				return 1
			default:
				return 2
			}
		}
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		if a.Title != b.Title {
			return strings.Compare(a.Title, b.Title)
		}
		if a.ItemID != b.ItemID {
			return strings.Compare(a.ItemID, b.ItemID)
		}
		if a.QuestID != b.QuestID {
			return strings.Compare(a.QuestID, b.QuestID)
		}
		return strings.Compare(a.URL, b.URL)
	})

	if len(c.s.MapIDs) == 0 {
		c.s.MapIDs = nil
	}
	if len(c.s.MapExtracts) == 0 {
		c.s.MapExtracts = nil
	}
	c.s.Count = len(c.s.rows)
	return c.s, nil
}

func (c *catalogImport) traderName(id string) string {
	if name := c.traders[id+" Nickname"]; name != "" {
		return name
	}
	return c.tradersEn[id+" Nickname"]
}

func (c *catalogImport) trader(id string, level int, unlock string) string {
	name := c.traderName(id)
	if name == "" {
		return ""
	}
	if level > 0 {
		name += fmt.Sprintf(" ЛЛ%d", level)
	}
	if unlock != "" {
		q := c.quests[unlock+" name"]
		if q == "" {
			q = c.questsEn[unlock+" name"]
		}
		if q != "" {
			name += " после «" + q + "»"
		} else {
			name += " после задания"
		}
	}
	return name
}

func (c *catalogImport) itemTitle(id string) string {
	if n, ok := c.itemIndex[id]; ok {
		return c.s.rows[n].Title
	}
	if name := c.itemsRu[id+" Name"]; name != "" {
		return name
	}
	return c.itemsEn[id+" Name"]
}

func truncateRunes(s string, maxLen int) string {
	s = clean(s)
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	runes := []rune(s)
	if maxLen <= 1 {
		return string(runes[:maxLen])
	}
	return string(runes[:maxLen-1]) + "…"
}

type catalogItem struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ShortName      string   `json:"shortName"`
	NormalizedName string   `json:"normalizedName"`
	Link           string   `json:"link"`
	WikiLink       string   `json:"wikiLink"`
	Updated        string   `json:"updated"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	BasePrice      int      `json:"basePrice"`
	Avg24hPrice    int      `json:"avg24hPrice"`
	LastLowPrice   int      `json:"lastLowPrice"`
	Types          []string `json:"types"`
	Properties     struct {
		PropertiesType                                                        string
		Damage, PenetrationPower, ProjectileCount, Capacity, Class, Hitpoints int
	} `json:"properties"`
	BuyFromTrader []struct {
		Trader, Currency, TaskUnlock string
		Price, MinTraderLevel        int
	} `json:"buyFromTrader"`
}

func isCultistEligible(it *catalogItem) bool {
	if it.BasePrice <= 0 {
		return false
	}
	for _, t := range it.Types {
		switch t {
		case "disabled", "unLootable", "ammo", "ammoBox", "preset", "noFlea":
			// Note: "noFlea" items CAN be sacrificed in Cultist Circle (e.g. G28/armors/cases),
			// only exclude disabled/unLootable/ammo/ammoBox/preset.
			if t != "noFlea" {
				return false
			}
		}
	}
	return true
}

func (it *catalogItem) stats() string {
	p := it.Properties
	switch p.PropertiesType {
	case "ItemPropertiesAmmo":
		t := fmt.Sprintf("Пробитие %d · урон %d", p.PenetrationPower, p.Damage)
		if p.ProjectileCount > 1 {
			t += fmt.Sprintf(" × %d дробин", p.ProjectileCount)
		}
		return t
	case "ItemPropertiesMagazine":
		return fmt.Sprintf("Магазин · %d патр.", p.Capacity)
	case "ItemPropertiesMedKit":
		return fmt.Sprintf("Аптечка · %d HP", p.Hitpoints)
	case "ItemPropertiesArmor", "ItemPropertiesHelmet", "ItemPropertiesArmorAttachment":
		if p.Class > 0 {
			return fmt.Sprintf("Класс %d · проверьте плиты и зоны", p.Class)
		}
	case "ItemPropertiesPreset":
		return "Сборка"
	case "ItemPropertiesWeapon":
		return "Оружие · проверьте комплектацию"
	}
	if it.Width > 0 && it.Height > 0 {
		return fmt.Sprintf("%d×%d яч.", it.Width, it.Height)
	}
	return "Предмет"
}

func (c *catalogImport) items(pre *http.Response) error {
	ru, en, err := c.dictionaryPair("items")
	if err != nil {
		if pre != nil {
			pre.Body.Close()
		}
		return err
	}
	c.itemsRu, c.itemsEn = ru, en

	read := func(id string, d *json.Decoder) error {
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		var it catalogItem
		if err := json.Unmarshal(raw, &it); err != nil {
			log.Printf("catalog: skipping malformed item %s: %v", id, err)
			return nil
		}
		if id == "" {
			id = it.ID
		}
		if it.ID == "" {
			it.ID = id
		}
		if id == "" || it.ID != id {
			log.Printf("catalog: skipping mismatched item key=%q id=%q", id, it.ID)
			return nil
		}
		if _, exists := c.itemIndex[id]; exists {
			return nil
		}
		name, english := ru[it.Name], en[it.Name]
		if name == "" {
			name = english
		}
		if english == "" {
			english = name
		}
		if name == "" {
			log.Printf("catalog: skipping unnamed item %s", id)
			return nil
		}
		link := it.Link
		if !catalogLink(link) {
			if catalogLink(it.WikiLink) {
				link = it.WikiLink
			} else if it.NormalizedName != "" {
				link = "https://tarkov.dev/item/" + it.NormalizedName
			} else {
				link = "https://tarkov.dev/items"
			}
		}
		text := it.stats()
		if english != "" && english != name {
			text += " · " + english
		}
		r := catalogEntry{
			Hit:       Hit{Title: name, Text: text, URL: link},
			ItemID:    id,
			Names:     catalogNames(name, english, ru[it.ShortName], en[it.ShortName]),
			BasePrice: it.BasePrice,
			CultistOK: isCultistEligible(&it),
		}

		updated, parseErr := time.Parse(time.RFC3339, it.Updated)
		if parseErr != nil && c.s.Season.ID == "" {
			updated = c.s.Fetched
			parseErr = nil
		}
		if parseErr == nil && (c.s.Season.Start == 0 || updated.UnixMilli() >= c.s.Season.Start) {
			for _, o := range it.BuyFromTrader {
				if o.Price <= 0 || (o.Currency != "RUB" && o.Currency != "EUR" && o.Currency != "USD") {
					continue
				}
				if c.s.Season.ID != "" && o.Trader == "5935c25fb3acc3127c3d8cd9" && o.Currency != "EUR" {
					continue
				}
				vendor := c.trader(o.Trader, o.MinTraderLevel, o.TaskUnlock)
				if vendor == "" {
					continue
				}
				if r.Prices != "" {
					r.Prices += "; "
				}
				r.Prices += fmt.Sprintf("%s — %d %s", vendor, o.Price, o.Currency)
				r.Updated = updated.Unix()
			}
			// Parse Flea market prices when present, non-zero, and item is flea-eligible.
			if !slices.Contains(it.Types, "noFlea") && (it.LastLowPrice > 0 || it.Avg24hPrice > 0) {
				r.FleaLow = it.LastLowPrice
				r.FleaAvg = it.Avg24hPrice
				if c.s.Season.ID != "" {
					r.FleaCurrency = "EUR"
				} else {
					r.FleaCurrency = "RUB"
				}
				r.Updated = updated.Unix()
			}
		}

		c.itemIndex[id] = len(c.s.rows)
		c.s.rows = append(c.s.rows, r)
		return nil
	}

	var etag, lastMod string
	if pre != nil {
		etag = pre.Header.Get("ETag")
		lastMod = pre.Header.Get("Last-Modified")
		err = decodeCatalogStream(c.mode+"/items", pre.Body, func(d *json.Decoder) error {
			return catalogField(d, "items", func(d *json.Decoder) error { return catalogEach(d, read) })
		})
		pre.Body.Close()
	} else {
		etag, lastMod, err = c.data("items", func(d *json.Decoder) error {
			return catalogField(d, "items", func(d *json.Decoder) error { return catalogEach(d, read) })
		})
	}
	if err != nil {
		return err
	}
	if len(c.itemIndex) == 0 {
		return errors.New("empty item index")
	}
	c.s.ItemsETag = etag
	c.s.ItemsMod = lastMod
	return nil
}

type apiMapExtract struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Faction  string `json:"faction"`
	Position *struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
		Z float64 `json:"z"`
	} `json:"position"`
}

type apiMap struct {
	ID                           string          `json:"id"`
	Name                         string          `json:"name"`
	NormalizedName               string          `json:"normalizedName"`
	NameID                       string          `json:"nameId"`
	ScenePath                    string          `json:"scenePath"`
	CoordinateToCardinalRotation float64         `json:"coordinateToCardinalRotation"`
	Extracts                     []apiMapExtract `json:"extracts"`
}

// maps fetches json.tarkov.dev/{mode}/maps + maps_ru gracefully (non-fatal if absent)
// to resolve live map ObjectIDs (including End of the Line on wipe day) and project PMC extracts.
func (c *catalogImport) maps() {
	ru, en, err := c.dictionaryPair("maps")
	if err != nil {
		// Translations missing is non-fatal; still try maps endpoint for ObjectIDs.
		ru, en = map[string]string{}, map[string]string{}
	}
	boundsBySlug := make(map[string]MapBounds, 12)
	for _, loc := range locations() {
		if loc.Bounds != nil {
			boundsBySlug[loc.ID] = *loc.Bounds
		}
	}

	seenExtracts := make(map[string]map[string]bool)
	read := func(id string, d *json.Decoder) error {
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		var m apiMap
		if err := json.Unmarshal(raw, &m); err != nil {
			log.Printf("catalog: skipping malformed map %s: %v", id, err)
			return nil
		}
		if id == "" {
			id = m.ID
		}
		slug := normalizeCatalogMap(id, m.NormalizedName, m.NameID, m.ScenePath, ru[m.Name], en[m.Name])
		if slug == "" || id == "" {
			return nil
		}
		c.s.MapIDs[id] = slug
		bounds, hasBounds := boundsBySlug[slug]
		if !hasBounds || len(m.Extracts) == 0 {
			return nil
		}
		if seenExtracts[slug] == nil {
			seenExtracts[slug] = map[string]bool{}
		}
		for _, ex := range m.Extracts {
			faction := strings.ToLower(strings.TrimSpace(ex.Faction))
			if faction != "pmc" && faction != "shared" {
				continue
			}
			exName := strings.TrimSpace(ru[ex.Name])
			if exName == "" {
				exName = strings.TrimSpace(en[ex.Name])
			}
			if exName == "" {
				exName = strings.TrimSpace(ex.Name)
			}
			nk := norm(exName)
			if exName == "" || nk == "" || seenExtracts[slug][nk] {
				continue
			}
			entry := catalogMapExtract{Name: exName, Kind: inferExtractKind(exName)}
			if ex.Position != nil && validFloat(ex.Position.X) && validFloat(ex.Position.Z) {
				if mx, my, ok := worldToMapPercent(ex.Position.X, ex.Position.Z, bounds); ok {
					entry.X = mx
					entry.Y = my
					entry.HasPos = true
					entry.Side = inferExtractSide(mx, my)
				}
			}
			seenExtracts[slug][nk] = true
			c.s.MapExtracts[slug] = append(c.s.MapExtracts[slug], entry)
		}
		return nil
	}

	_, _, err = c.data("maps", func(d *json.Decoder) error {
		return catalogField(d, "maps", func(d *json.Decoder) error { return catalogEach(d, read) })
	})
	if err != nil {
		log.Printf("catalog: live maps metadata skipped (%v)", err)
		return
	}
	for slug := range c.s.MapExtracts {
		slices.SortStableFunc(c.s.MapExtracts[slug], func(a, b catalogMapExtract) int {
			return strings.Compare(a.Name, b.Name)
		})
	}
}

func inferExtractKind(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "а-выход") || strings.Contains(low, "v-ex") || strings.Contains(low, "vehicle") || strings.Contains(low, "такси"):
		return "car"
	case strings.Contains(low, "терминал оон") || strings.Contains(low, "untar"):
		return "un"
	default:
		return "normal"
	}
}

func inferExtractSide(x, y float64) string {
	switch {
	case x < 28:
		return "Запад"
	case x > 72:
		return "Восток"
	case y < 28:
		return "Север"
	case y > 72:
		return "Юг"
	default:
		return "Центр"
	}
}

type apiTask struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	NormalizedName   string `json:"normalizedName"`
	Trader           string `json:"trader"`
	WikiLink         string `json:"wikiLink"`
	Map              string `json:"map"`
	MinPlayerLevel   int    `json:"minPlayerLevel"`
	TaskRequirements []struct {
		Task   string   `json:"task"`
		Status []string `json:"status"`
	} `json:"taskRequirements"`
	NeededKeys []struct {
		Map  string   `json:"map"`
		Keys []string `json:"keys"`
	} `json:"neededKeys"`
	Objectives []struct {
		ID           string     `json:"id"`
		Description  string     `json:"description"`
		Type         string     `json:"type"`
		Optional     bool       `json:"optional"`
		FoundInRaid  bool       `json:"foundInRaid"`
		Count        int        `json:"count"`
		Items        []string   `json:"items"`
		Maps         []string   `json:"maps"`
		RequiredKeys [][]string `json:"requiredKeys"`
		Zones        []struct {
			Map string `json:"map"`
		} `json:"zones"`
	} `json:"objectives"`
}

func (c *catalogImport) tasks(pre *http.Response) error {
	seen := make(map[string]bool)
	taskRowIdx := make(map[string]int, 512)
	taskPrereqIDs := make(map[string][]string, 512)
	taskTitles := make(map[string]string, 512)

	read := func(id string, d *json.Decoder) error {
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		var q apiTask
		if err := json.Unmarshal(raw, &q); err != nil {
			log.Printf("catalog: skipping malformed task %s: %v", id, err)
			return nil
		}
		if id == "" {
			id = q.ID
		}
		if q.ID == "" {
			q.ID = id
		}
		if id == "" || id != q.ID || seen[id] {
			log.Printf("catalog: skipping invalid/duplicate task key=%q id=%q", id, q.ID)
			return nil
		}
		name, english := c.quests[q.Name], c.questsEn[q.Name]
		if name == "" {
			name = english
		}
		if english == "" {
			english = name
		}
		if name == "" {
			log.Printf("catalog: skipping unnamed task %s", id)
			return nil
		}
		link := q.WikiLink
		if !catalogLink(link) {
			if q.NormalizedName != "" {
				link = "https://tarkov.dev/task/" + q.NormalizedName
			} else {
				link = "https://tarkov.dev/tasks"
			}
		}

		seen[id] = true
		taskTitles[id] = name

		mapID, ambiguous := q.Map, false
		addMap := func(m string) {
			if m == "" {
				return
			}
			if mapID != "" && mapID != m {
				ambiguous = true
			}
			mapID = m
		}

		trader := c.traderName(q.Trader)
		text := "Задание"
		if english != "" && english != name {
			text += " · " + english
		}
		if trader != "" {
			text += " · " + trader
		}
		if q.MinPlayerLevel > 0 {
			text += fmt.Sprintf(" · ур. %d", q.MinPlayerLevel)
		}

		// Collect keys from task-level neededKeys and objective-level requiredKeys.
		var keys []string
		seenKeys := map[string]bool{}
		addKeyID := func(keyID string) {
			if keyID == "" {
				return
			}
			title := truncateRunes(c.itemTitle(keyID), 64)
			nk := norm(title)
			if title == "" || nk == "" || seenKeys[nk] {
				return
			}
			seenKeys[nk] = true
			keys = append(keys, title)
		}
		for _, nk := range q.NeededKeys {
			for _, keyID := range nk.Keys {
				addKeyID(keyID)
			}
		}

		// Collect deduplicated item needs (including multi-item objectives!).
		var needs []GuideNeed
		addNeed := func(gn GuideNeed) {
			gn.Item = truncateRunes(gn.Item, 64)
			if gn.Item == "" || norm(gn.Item) == "" || gn.Count <= 0 {
				return
			}
			for idx := range needs {
				cur := &needs[idx]
				same := (gn.ItemID != "" && cur.ItemID != "" && cur.ItemID == gn.ItemID) ||
					norm(cur.Item) == norm(gn.Item)
				if same {
					if gn.Count > cur.Count {
						cur.Count = gn.Count
					}
					if gn.FIR {
						cur.FIR = true
					}
					if cur.ItemID == "" && gn.ItemID != "" {
						cur.ItemID = gn.ItemID
					}
					return
				}
			}
			needs = append(needs, gn)
		}

		for _, o := range q.Objectives {
			if q.Map == "" {
				for _, m := range o.Maps {
					addMap(m)
				}
				for _, z := range o.Zones {
					addMap(z.Map)
				}
			}
			for _, keyGroup := range o.RequiredKeys {
				for _, keyID := range keyGroup {
					addKeyID(keyID)
				}
			}
			if o.Optional {
				continue
			}

			line := c.quests[o.Description]
			if line == "" {
				line = c.questsEn[o.Description]
			}
			// Extract needs for giveItem / findItem (both single-item and multi-item!).
			if (o.Type == "giveItem" || o.Type == "findItem") && len(o.Items) > 0 {
				cnt := o.Count
				if cnt <= 0 {
					cnt = 1
				}
				if len(o.Items) == 1 {
					itemID := o.Items[0]
					title := c.itemTitle(itemID)
					if title != "" {
						addNeed(GuideNeed{Item: title, ItemID: itemID, Count: cnt, FIR: o.FoundInRaid})
					}
					if o.Type == "giveItem" {
						if n, ok := c.itemIndex[itemID]; ok {
							item := &c.s.rows[n]
							item.Text += fmt.Sprintf("\nСдать: «%s» ×%d", name, cnt)
							if o.FoundInRaid {
								item.Text += " (FIR)"
							}
						}
					}
					if line == "" && title != "" {
						line = title
					}
				} else {
					var titles []string
					for _, itemID := range o.Items {
						if t := c.itemTitle(itemID); t != "" && !slices.Contains(titles, t) {
							titles = append(titles, t)
						}
					}
					var label string
					switch {
					case len(titles) == 0:
						label = line
					case len(titles) <= 2:
						label = strings.Join(titles, " / ")
					default:
						label = fmt.Sprintf("%s / %s (+%d вар.)", titles[0], titles[1], len(titles)-2)
					}
					if label != "" {
						addNeed(GuideNeed{Item: label, Count: cnt, FIR: o.FoundInRaid})
					}
					if o.Type == "giveItem" {
						for idx, itemID := range o.Items {
							if idx >= 4 {
								break
							}
							if n, ok := c.itemIndex[itemID]; ok {
								item := &c.s.rows[n]
								item.Text += fmt.Sprintf("\nСдать (вариант): «%s» ×%d", name, cnt)
								if o.FoundInRaid {
									item.Text += " (FIR)"
								}
							}
						}
					}
					if line == "" && label != "" {
						line = label
					}
				}
			}

			if line == "" {
				log.Printf("catalog: skipping empty objective description on task %s", id)
				continue
			}
			if o.Count > 1 {
				line += fmt.Sprintf(" ×%d", o.Count)
			}
			if o.FoundInRaid {
				line += " (FIR)"
			}
			text += "\n• " + line
		}

		if ambiguous {
			mapID = ""
		}

		// Record task prerequisite IDs for pass 2 (both Prerequisites and inverse Unlocks).
		for _, req := range q.TaskRequirements {
			if req.Task == "" || req.Task == id {
				continue
			}
			if !slices.Contains(taskPrereqIDs[id], req.Task) {
				taskPrereqIDs[id] = append(taskPrereqIDs[id], req.Task)
			}
		}

		slices.Sort(keys)
		taskRowIdx[id] = len(c.s.rows)
		c.s.rows = append(c.s.rows, catalogEntry{
			Hit:      Hit{Title: name, Text: text, URL: link},
			Names:    catalogNames(name, english),
			Details:  catalogKey(text),
			QuestID:  id,
			MapID:    mapID,
			Trader:   trader,
			MinLevel: q.MinPlayerLevel,
			Needs:    needs,
			Keys:     keys,
		})
		return nil
	}

	var etag, lastMod string
	var err error
	if pre != nil {
		etag = pre.Header.Get("ETag")
		lastMod = pre.Header.Get("Last-Modified")
		err = decodeCatalogStream(c.mode+"/tasks", pre.Body, func(d *json.Decoder) error {
			return catalogField(d, "tasks", func(d *json.Decoder) error { return catalogEach(d, read) })
		})
		pre.Body.Close()
	} else {
		etag, lastMod, err = c.data("tasks", func(d *json.Decoder) error {
			return catalogField(d, "tasks", func(d *json.Decoder) error { return catalogEach(d, read) })
		})
	}
	if err != nil {
		return err
	}
	if len(seen) == 0 {
		return errors.New("empty quest index")
	}

	// Pass 2: resolve human-readable Prerequisites and inverse Unlocks across all tasks.
	unlocksByID := make(map[string][]string, len(taskRowIdx))
	for id, prereqs := range taskPrereqIDs {
		row := &c.s.rows[taskRowIdx[id]]
		for _, pid := range prereqs {
			ptitle := taskTitles[pid]
			if ptitle == "" {
				ptitle = c.quests[pid+" name"]
			}
			if ptitle == "" {
				ptitle = c.questsEn[pid+" name"]
			}
			if ptitle == "" {
				ptitle = pid
			}
			if !slices.Contains(row.Prerequisites, ptitle) {
				row.Prerequisites = append(row.Prerequisites, ptitle)
			}
			if _, ok := taskRowIdx[pid]; ok {
				if title := taskTitles[id]; title != "" && !slices.Contains(unlocksByID[pid], title) {
					unlocksByID[pid] = append(unlocksByID[pid], title)
				}
			}
		}
		slices.Sort(row.Prerequisites)
	}
	for id, unlocks := range unlocksByID {
		slices.Sort(unlocks)
		c.s.rows[taskRowIdx[id]].Unlocks = unlocks
	}

	c.s.TasksETag = etag
	c.s.TasksMod = lastMod
	return nil
}
