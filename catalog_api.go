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
	req.Header.Set("User-Agent", userAgent)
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
	req.Header.Set("User-Agent", userAgent)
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
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Points      *int   `json:"points"`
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

	if raw.ID == season1ID {
		return catalogSeason{ID: raw.ID, Start: raw.Start, End: raw.End}, nil, nil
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
	// A 304 on the season does not imply the translations were available.
	i.hasSeasonCache = enErr == nil && ruErr == nil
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

// Only import translations for modifiers the local planner understands.
func parseSeasonModifiers(raw []apiSeasonPerk, en, ru map[string]string) []Modifier {
	// Prefer the upstream ObjectID even when both display names have changed.
	// The stable profile IDs also match the English slugs in this season.
	known := make(map[string]*Modifier, len(season2Modifiers)*3)
	for i := range season2Modifiers {
		m := &season2Modifiers[i]
		known[m.perkID] = m
		known[m.ID] = m
		known[norm(m.Name)] = m
	}
	var mods []Modifier
	seen := make(map[string]bool)
	for _, p := range raw {
		nameEn := strings.TrimSpace(en[p.Name])
		if nameEn == "" && p.Name != p.ID+" name" {
			nameEn = strings.TrimSpace(p.Name)
		}
		nameRu := strings.TrimSpace(ru[p.Name])
		base := known[p.ID]
		if base == nil {
			base = known[normPerkSlug(nameEn)]
		}
		if base == nil {
			base = known[norm(nameRu)]
		}
		if base == nil || seen[base.ID] || p.Points == nil || *p.Points != base.Points {
			continue
		}
		m := *base
		seen[m.ID] = true
		if nameRu != "" {
			m.Name = nameRu
		}
		if nameEn != "" {
			m.NameEn = nameEn
		}
		if text := strings.TrimSpace(ru[p.Description]); text != "" {
			m.Summary = text
		}
		mods = append(mods, m)
	}
	return mods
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
	c.s.indexTasks()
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
	armItem
	ShortName      string `json:"shortName"`
	NormalizedName string `json:"normalizedName"`
	Link           string `json:"link"`
	WikiLink       string `json:"wikiLink"`
	Updated        string `json:"updated"`
	LastScan       string `json:"lastScan"`
	BasePrice      int    `json:"basePrice"`
	Avg24hPrice    int    `json:"avg24hPrice"`
	LastLowPrice   int    `json:"lastLowPrice"`
	BuyFromTrader  []struct {
		Trader, Currency, TaskUnlock              string
		Price, PriceRUB, MinTraderLevel, BuyLimit int
		RestockAmount                             *int
	} `json:"buyFromTrader"`
}

func isCultistEligible(it *catalogItem) bool {
	return it.BasePrice > 0 && (slices.Contains(it.Types, "barter") || slices.Contains(it.Types, "provisions")) &&
		!slices.Contains(it.Types, "disabled") && !slices.Contains(it.Types, "unLootable") && !slices.Contains(it.Types, "noFlea")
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
		if parseErr == nil && (c.s.Season.Start == 0 || updated.UnixMilli() >= c.s.Season.Start) {
			for _, o := range it.BuyFromTrader {
				if o.Price <= 0 || (o.RestockAmount != nil && *o.RestockAmount <= 0) || (o.Currency != "RUB" && o.Currency != "EUR" && o.Currency != "USD") {
					continue
				}
				if c.s.Season.ID != "" && o.Trader == armPeacekeeper && o.Currency != "EUR" {
					continue
				}
				vendor := c.trader(o.Trader, o.MinTraderLevel, o.TaskUnlock)
				if vendor == "" {
					continue
				}
				unit := o.PriceRUB
				if o.Currency == "RUB" {
					unit = o.Price
				}
				if unit > 0 && o.MinTraderLevel >= 1 && o.MinTraderLevel <= 4 {
					it.Offers = append(it.Offers, armOffer{
						armQuote: armQuote{Vendor: c.traderName(o.Trader), Level: o.MinTraderLevel, Unit: unit, Price: o.Price, Currency: o.Currency, Limit: o.BuyLimit},
						Trader:   o.Trader, Unlock: o.TaskUnlock,
					})
				}
				if r.Prices != "" {
					r.Prices += "; "
				}
				r.Prices += fmt.Sprintf("%s — %d %s", vendor, o.Price, o.Currency)
				r.Updated = updated.Unix()
			}
		}
		// updated is the item dump timestamp. lastScan can still belong to
		// the previous season even when every item was updated today.
		if !slices.Contains(it.Types, "noFlea") && (it.LastLowPrice > 0 || it.Avg24hPrice > 0) {
			scanned, err := time.Parse(time.RFC3339, it.LastScan)
			if err == nil && scanned.UnixMilli() >= c.s.Season.Start {
				r.FleaScanned = scanned.Unix()
				r.FleaLow = it.LastLowPrice
				if c.s.Season.ID == "" || scanned.Add(-24*time.Hour).UnixMilli() >= c.s.Season.Start {
					r.FleaAvg = it.Avg24hPrice
				}
			}
		}

		if it.Properties.PropertiesType != "" && !slices.Contains(it.Types, "disabled") && !slices.Contains(it.Types, "unLootable") {
			equip := it.armItem
			equip.Name, equip.Slug = name, it.NormalizedName
			equip.Short = ru[it.ShortName]
			if equip.Short == "" {
				equip.Short = en[it.ShortName]
			}
			if equip.Short == "" {
				equip.Short = name
			}
			if equip.Properties.PropertiesType == "ItemPropertiesWeapon" {
				equip.Guide = armGuide(en[it.ShortName], equip.Properties.Caliber)
			}
			equip.Flea, equip.Scan, equip.UpdatedAt = r.FleaLow, r.FleaScanned, r.Updated
			if parseErr == nil && updated.UnixMilli() >= c.s.Season.Start {
				equip.UpdatedAt = updated.Unix()
			}
			r.Equipment = &equip
		}
		c.itemIndex[id] = len(c.s.rows)
		c.s.rows = append(c.s.rows, r)
		return nil
	}

	var market struct{ Enabled *bool }
	readData := func(d *json.Decoder) error {
		var skip json.RawMessage
		return catalogEach(d, func(key string, d *json.Decoder) error {
			switch key {
			case "items":
				return catalogEach(d, read)
			case "fleaMarket":
				return d.Decode(&market)
			default:
				return d.Decode(&skip)
			}
		})
	}
	var etag, lastMod string
	if pre != nil {
		etag = pre.Header.Get("ETag")
		lastMod = pre.Header.Get("Last-Modified")
		err = decodeCatalogStream(c.mode+"/items", pre.Body, readData)
		pre.Body.Close()
	} else {
		etag, lastMod, err = c.data("items", readData)
	}
	if err != nil {
		return err
	}
	if len(c.itemIndex) == 0 {
		return errors.New("empty item index")
	}
	c.s.HasArmory = true
	c.s.MarketClosed = market.Enabled != nil && !*market.Enabled
	if c.s.MarketClosed {
		for n := range c.s.rows {
			c.s.rows[n].FleaLow, c.s.rows[n].FleaAvg, c.s.rows[n].FleaScanned = 0, 0, 0
			if eq := c.s.rows[n].Equipment; eq != nil {
				eq.Flea, eq.Scan = 0, 0
			}
		}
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
		X *float64 `json:"x"`
		Z *float64 `json:"z"`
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
		if slug == "" || id == "" || (m.ID != "" && m.ID != id) {
			return nil
		}
		c.s.MapIDs[id] = slug
		bounds, hasBounds := boundsBySlug[slug]
		// A tutorial or event instance can use the same overview but a
		// different coordinate system. Never project it onto the main map.
		if (locationIDs[id] != slug && slug != "end-of-the-line") || strings.Contains(m.NormalizedName, "tutorial") || strings.EqualFold(m.NameID, "Sandbox_start") {
			return nil
		}
		if len(m.Extracts) == 0 {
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
			nk := norm(exName)
			if exName == "" || nk == "" || seenExtracts[slug][nk] {
				continue
			}
			entry := catalogMapExtract{Name: exName, Code: ex.Name, Kind: inferExtractKind(exName)}
			if hasBounds {
				if ex.Position == nil || ex.Position.X == nil || ex.Position.Z == nil {
					continue
				}
				mx, my, ok := worldToMapPercent(*ex.Position.X, *ex.Position.Z, bounds)
				if !ok {
					continue
				}
				entry.X, entry.Y, entry.HasPos = mx, my, true
				entry.Side = inferExtractSide(mx, my)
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
		c.s.MapIDs, c.s.MapExtracts = nil, nil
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
	FactionName      string `json:"factionName"`
	TaskRequirements []struct {
		Task   string   `json:"task"`
		Status []string `json:"status"`
	} `json:"taskRequirements"`
	NeededKeys []struct {
		Map  string   `json:"map"`
		Keys []string `json:"keys"`
	} `json:"neededKeys"`
	Objectives []apiObjective `json:"objectives"`
}

type apiPosition struct {
	X, Y, Z *float64
}

type apiObjective struct {
	Description      string     `json:"description"`
	Type             string     `json:"type"`
	Optional         bool       `json:"optional"`
	FoundInRaid      bool       `json:"foundInRaid"`
	Count            int        `json:"count"`
	Items            []string   `json:"items"`
	Maps             []string   `json:"maps"`
	RequiredKeys     [][]string `json:"requiredKeys"`
	MarkerItem       string     `json:"markerItem"`
	ContainsAll      []string   `json:"containsAll"`
	ContainsCategory []string   `json:"containsCategory"`
	BuildAttributes  map[string]struct {
		Value         float64
		CompareMethod string
	} `json:"buildAttributes"`
	ExitName string `json:"exitName"`
	Zones    []struct {
		Map      string      `json:"map"`
		Position apiPosition `json:"position"`
	} `json:"zones"`
	PossibleLocations []struct {
		Map       string        `json:"map"`
		Positions []apiPosition `json:"positions"`
	} `json:"possibleLocations"`
}

func (c *catalogImport) tasks(pre *http.Response) error {
	seen := make(map[string]bool)
	taskRowIdx := make(map[string]int, 512)
	type requirement struct {
		task   string
		status []string
	}
	taskPrereqIDs := make(map[string][]requirement, 512)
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

		mapID := q.Map
		var questMaps []string
		addMap := func(m string) {
			slug := resolveSnapshotMap(c.s, m)
			if slug == "" || slices.Contains(questMaps, slug) {
				return
			}
			mapID = m
			questMaps = append(questMaps, slug)
		}
		addMap(q.Map)
		var stops []QuestStop

		trader := c.traderName(q.Trader)
		text := "Задание"
		if english != "" && english != name {
			text += " · " + english
		}
		if trader != "" {
			text += " · " + trader
		}
		if q.FactionName == "BEAR" || q.FactionName == "USEC" {
			text += " · " + q.FactionName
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

		// Finding and handing over the same object is one need. Separate
		// consumptions (e.g. placing four markers) do add up.
		var needs []GuideNeed
		type totals struct {
			items                 []string
			find, spend, firSpend int
		}
		var counts []totals
		addNeed := func(gn GuideNeed, items []string, find bool) {
			gn.Item = truncateRunes(gn.Item, 64)
			if gn.Item == "" || norm(gn.Item) == "" || gn.Count <= 0 {
				return
			}
			idx := slices.IndexFunc(counts, func(cur totals) bool { return slices.Equal(cur.items, items) })
			if idx < 0 {
				idx = len(needs)
				needs = append(needs, gn)
				counts = append(counts, totals{items: items})
			}
			if find {
				counts[idx].find += gn.Count
			} else {
				counts[idx].spend += gn.Count
				if gn.FIR {
					counts[idx].firSpend += gn.Count
				}
			}
			needs[idx].Count = max(counts[idx].find, counts[idx].spend)
			needs[idx].FIR = needs[idx].FIR || gn.FIR
		}

		for n := range q.Objectives {
			o := &q.Objectives[n]
			if o.Optional {
				continue
			}
			for _, m := range o.Maps {
				addMap(m)
			}
			for _, z := range o.Zones {
				addMap(z.Map)
			}
			for _, loc := range o.PossibleLocations {
				addMap(loc.Map)
			}
			var objectiveKeys []string
			for _, keyGroup := range o.RequiredKeys {
				for _, keyID := range keyGroup {
					addKeyID(keyID)
					if title := truncateRunes(c.itemTitle(keyID), 64); title != "" && !slices.Contains(objectiveKeys, title) {
						objectiveKeys = append(objectiveKeys, title)
					}
				}
			}

			line := c.quests[o.Description]
			if line == "" {
				line = c.questsEn[o.Description]
			}
			if o.Type == "buildWeapon" {
				for _, ids := range [][]string{o.ContainsAll, o.ContainsCategory} {
					for _, part := range ids {
						if title := c.itemTitle(part); title != "" {
							line += " · " + title
						}
					}
				}
				for _, field := range []struct{ key, label string }{
					{"durability", "прочность"}, {"ergonomics", "эргономика"}, {"recoil", "отдача"},
					{"magazineCapacity", "магазин"}, {"width", "ширина"}, {"height", "высота"},
					{"weight", "вес"}, {"accuracy", "точность"}, {"effectiveDistance", "дальность"},
					{"muzzleVelocity", "скорость пули"},
				} {
					if attr := o.BuildAttributes[field.key]; attr.Value > 0 {
						line += fmt.Sprintf(" · %s %s %g", field.label, attr.CompareMethod, attr.Value)
					}
				}
			}
			if o.Type == "mark" && o.MarkerItem != "" {
				addNeed(GuideNeed{Item: c.itemTitle(o.MarkerItem), ItemID: o.MarkerItem, Count: max(1, o.Count)}, []string{o.MarkerItem}, false)
			}
			if (o.Type == "giveItem" || o.Type == "findItem" || o.Type == "plantItem") && len(o.Items) > 0 {
				cnt := o.Count
				if cnt <= 0 {
					cnt = 1
				}
				if len(o.Items) == 1 {
					itemID := o.Items[0]
					title := c.itemTitle(itemID)
					if title != "" {
						addNeed(GuideNeed{Item: title, ItemID: itemID, Count: cnt, FIR: o.FoundInRaid}, o.Items, o.Type == "findItem")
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
					// Prefer the actual category for large alternative sets
					// (First in Line accepts over 50 medical items).
					label := line
					var titles []string
					for _, itemID := range o.Items {
						if len(titles) < 2 {
							if t := c.itemTitle(itemID); t != "" && !slices.Contains(titles, t) {
								titles = append(titles, t)
							}
						}
						if o.Type == "giveItem" {
							if n, ok := c.itemIndex[itemID]; ok {
								item := &c.s.rows[n]
								item.Text += fmt.Sprintf("\nСдать (вариант): «%s» ×%d", name, cnt)
								if o.FoundInRaid {
									item.Text += " (FIR)"
								}
							}
						}
					}
					if (len(o.Items) == 2 || label == "") && len(titles) > 0 {
						label = strings.Join(titles, " / ")
					}
					addNeed(GuideNeed{Item: label, Count: cnt, FIR: o.FoundInRaid}, o.Items, o.Type == "findItem")
					if line == "" {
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
			stops = c.appendObjective(stops, q.Map, o, line, objectiveKeys)
		}
		c.scopeQuestKeys(stops, &q)

		if len(questMaps) > 1 {
			mapID = ""
		} else {
			questMaps = nil
		}

		// Some quests require FIR copies to hand in and a separate,
		// unrestricted copy to plant. Keep their counters independent.
		for n, total := range counts {
			if total.firSpend > 0 && total.firSpend < total.spend && total.find <= total.firSpend {
				needs[n].Count = total.firSpend
				needs = append(needs, GuideNeed{
					Item:  truncateRunes("Для закладки: "+needs[n].Item, 64),
					Count: total.spend - total.firSpend,
				})
			}
		}

		// The shopping list supports at most 99 units. Do not silently
		// turn a payment of a million roubles into a request for 99.
		needs = slices.DeleteFunc(needs, func(n GuideNeed) bool { return n.Count > 99 })

		// Record task prerequisite IDs for pass 2 (both Prerequisites and inverse Unlocks).
		for _, req := range q.TaskRequirements {
			if req.Task == "" || req.Task == id {
				continue
			}
			taskPrereqIDs[id] = append(taskPrereqIDs[id], requirement{req.Task, req.Status})
		}

		slices.Sort(keys)
		taskRowIdx[id] = len(c.s.rows)
		c.s.rows = append(c.s.rows, catalogEntry{
			Hit:       Hit{Title: name, Text: text, URL: link},
			Names:     catalogNames(name, english),
			Details:   catalogKey(text),
			QuestID:   id,
			MapID:     mapID,
			QuestMaps: questMaps,
			Stops:     stops,
			Trader:    trader,
			MinLevel:  q.MinPlayerLevel,
			Needs:     needs,
			Keys:      keys,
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
		for _, req := range prereqs {
			pid := req.task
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
			if len(req.status) > 0 && !(len(req.status) == 1 && req.status[0] == "complete") {
				var statuses []string
				for _, status := range req.status {
					switch status {
					case "active":
						status = "в работе"
					case "complete":
						status = "выполнено"
					case "failed":
						status = "провалено"
					}
					statuses = append(statuses, status)
				}
				ptitle += " (" + strings.Join(statuses, " или ") + ")"
			}
			if !slices.Contains(row.Prerequisites, ptitle) {
				row.Prerequisites = append(row.Prerequisites, ptitle)
			}
			if _, ok := taskRowIdx[pid]; ok && (len(req.status) == 0 || slices.Contains(req.status, "complete")) {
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

	c.s.HasQuestStops = true
	c.s.TasksETag = etag
	c.s.TasksMod = lastMod
	return nil
}
