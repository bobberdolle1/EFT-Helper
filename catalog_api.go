package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	catalogAPI  = "https://json.tarkov.dev/"
	catalogWiki = "https://escapefromtarkov.fandom.com/wiki/"
	catalogHelp = "https://tarkov.help/ru/"
)

func catalogLink(link string) bool {
	return strings.HasPrefix(link, "https://tarkov.dev/item/") || strings.HasPrefix(link, catalogWiki) || strings.HasPrefix(link, catalogHelp)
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

func catalogData(ctx context.Context, path string, since int64, read func(*json.Decoder) error) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogAPI+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Shtab/1.0 (private EFT squad tool)")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, res.Status)
	}
	if since > 0 {
		modified, err := http.ParseTime(res.Header.Get("Last-Modified"))
		if err != nil || modified.Unix() < since/1000 || modified.After(time.Now().Add(time.Minute)) {
			return fmt.Errorf("%s: season version not confirmed", path)
		}
	}
	d := json.NewDecoder(io.LimitReader(res.Body, 48<<20))
	if err := catalogField(d, "data", read); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("%s: invalid JSON tail", path)
	}
	return nil
}

func fetchCatalogSeason(ctx context.Context) (catalogSeason, error) {
	var s catalogSeason
	err := catalogData(ctx, "pvp-season/season", 0, func(d *json.Decoder) error { return d.Decode(&s) })
	if err != nil {
		return catalogSeason{}, err
	}
	var names map[string]string
	err = catalogData(ctx, "pvp-season/season_ru", 0, func(d *json.Decoder) error { return d.Decode(&names) })
	if err != nil {
		return catalogSeason{}, err
	}
	if s.ID == "" || s.Name != s.ID+" name" || names[s.Name] == "" || s.Start <= 0 || s.End <= s.Start {
		return catalogSeason{}, errors.New("season metadata mismatch")
	}
	s.Name = names[s.Name]
	return s, nil
}

type catalogImport struct {
	ctx             context.Context
	mode            string
	s               *catalogSnapshot
	traders, quests map[string]string
	itemIndex       map[string]int
}

func (c *catalogImport) data(set string, read func(*json.Decoder) error) error {
	return catalogData(c.ctx, c.mode+"/"+set, c.s.Season.Start, read)
}

func (c *catalogImport) dictionary(set string) (map[string]string, error) {
	values := make(map[string]string)
	err := c.data(set, func(d *json.Decoder) error {
		return catalogEach(d, func(k string, d *json.Decoder) error {
			var value string
			if err := d.Decode(&value); err != nil {
				return err
			}
			if strings.HasSuffix(k, " Description") || (set == "tasks_en" && !strings.HasSuffix(k, " name")) {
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

func fetchCatalog(ctx context.Context, season catalogSeason) (*catalogSnapshot, error) {
	c := catalogImport{ctx: ctx, mode: "regular", itemIndex: make(map[string]int, 6000)}
	if season.ID != "" {
		c.mode = "pvp-season"
	}
	c.s = &catalogSnapshot{catalogHeader: catalogHeader{Season: season, Fetched: time.Now().UTC()}, rows: make([]catalogEntry, 0, 7500)}
	var err error
	if c.traders, err = c.dictionary("traders_ru"); err != nil {
		return nil, err
	}
	if c.quests, err = c.dictionary("tasks_ru"); err != nil {
		return nil, err
	}
	if err := c.items(); err != nil {
		return nil, err
	}
	if err := c.tasks(); err != nil {
		return nil, err
	}
	if err := c.economy(); err != nil {
		return nil, err
	}
	c.s.Count = len(c.s.rows)
	return c.s, nil
}

func (c *catalogImport) trader(id string, level int, unlock string) string {
	name := c.traders[id+" Nickname"]
	if name == "" {
		return ""
	}
	if level > 0 {
		name += fmt.Sprintf(" ЛЛ%d", level)
	}
	if unlock != "" {
		if q := c.quests[unlock+" name"]; q != "" {
			name += " после «" + q + "»"
		} else {
			name += " после задания"
		}
	}
	return name
}

type catalogItem struct {
	ID, Name, ShortName, Link, Updated string
	Width, Height                      int
	Properties                         struct {
		PropertiesType                                                        string
		Damage, PenetrationPower, ProjectileCount, Capacity, Class, Hitpoints int
	}
	BuyFromTrader []struct {
		Trader, Currency, TaskUnlock string
		Price, MinTraderLevel        int
	}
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
	return fmt.Sprintf("%d×%d яч.", it.Width, it.Height)
}

func (c *catalogImport) items() error {
	ru, err := c.dictionary("items_ru")
	if err != nil {
		return err
	}
	en, err := c.dictionary("items_en")
	if err != nil {
		return err
	}
	read := func(id string, d *json.Decoder) error {
		var it catalogItem
		if err := d.Decode(&it); err != nil {
			return err
		}
		if _, exists := c.itemIndex[id]; exists || id == "" || it.ID != id {
			return fmt.Errorf("invalid item key: %s", id)
		}
		name, english := ru[it.Name], en[it.Name]
		if name == "" || english == "" || !catalogLink(it.Link) {
			return fmt.Errorf("incomplete item: %s", id)
		}
		text := it.stats()
		if english != name {
			text += " · " + english
		}
		r := catalogEntry{Hit: Hit{Title: name, Text: text, URL: it.Link}, Names: catalogNames(name, english, ru[it.ShortName], en[it.ShortName])}
		// lastLowPrice has no currency in this API. Never infer a seasonal
		// flea quote from it or priceRUB; only keep dated native trader offers.
		if updated, err := time.Parse(time.RFC3339, it.Updated); err == nil && updated.UnixMilli() >= c.s.Season.Start {
			for _, o := range it.BuyFromTrader {
				if o.Price <= 0 || (o.Currency != "RUB" && o.Currency != "EUR" && o.Currency != "USD") {
					continue
				}
				if o.Trader == "5935c25fb3acc3127c3d8cd9" && o.Currency != "EUR" {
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
		}
		c.itemIndex[id] = len(c.s.rows)
		c.s.rows = append(c.s.rows, r)
		return nil
	}
	err = c.data("items", func(d *json.Decoder) error {
		return catalogField(d, "items", func(d *json.Decoder) error { return catalogEach(d, read) })
	})
	if err == nil && len(c.itemIndex) == 0 {
		return errors.New("empty item index")
	}
	return err
}

func (c *catalogImport) tasks() error {
	en, err := c.dictionary("tasks_en")
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	read := func(id string, d *json.Decoder) error {
		var q struct {
			ID, Name, Trader, WikiLink, Map string
			MinPlayerLevel                  int
			Objectives                      []struct {
				Description, Type     string
				Optional, FoundInRaid bool
				Count                 int
				Items, Maps           []string
				Zones                 []struct{ Map string }
			}
		}
		if err := d.Decode(&q); err != nil {
			return err
		}
		if id == "" || id != q.ID || seen[id] {
			return fmt.Errorf("invalid task key: %s", id)
		}
		name, english := c.quests[q.Name], en[q.Name]
		if name == "" || english == "" || !catalogLink(q.WikiLink) {
			return fmt.Errorf("incomplete task: %s", id)
		}
		seen[id] = true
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
		text := "Задание · " + english
		if vendor := c.trader(q.Trader, 0, ""); vendor != "" {
			text += " · " + vendor
		}
		if q.MinPlayerLevel > 0 {
			text += fmt.Sprintf(" · ур. %d", q.MinPlayerLevel)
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
			if o.Optional {
				continue
			}
			line := c.quests[o.Description]
			if line == "" {
				return fmt.Errorf("missing objective for task: %s", id)
			}
			if o.Count > 1 {
				line += fmt.Sprintf(" ×%d", o.Count)
			}
			if o.FoundInRaid {
				line += " (FIR)"
			}
			text += "\n• " + line
			if o.Type == "giveItem" && len(o.Items) == 1 {
				if n, ok := c.itemIndex[o.Items[0]]; ok {
					item := &c.s.rows[n]
					item.Text += fmt.Sprintf("\nСдать: «%s» ×%d", name, o.Count)
					if o.FoundInRaid {
						item.Text += " (FIR)"
					}
				}
			}
		}
		if ambiguous {
			mapID = ""
		}
		c.s.rows = append(c.s.rows, catalogEntry{
			Hit:   Hit{Title: name, Text: text, URL: q.WikiLink},
			Names: catalogNames(name, english), Details: catalogKey(text),
			QuestID: id, MapID: mapID,
		})
		return nil
	}
	err = c.data("tasks", func(d *json.Decoder) error {
		return catalogField(d, "tasks", func(d *json.Decoder) error { return catalogEach(d, read) })
	})
	if err == nil && len(seen) == 0 {
		return errors.New("empty quest index")
	}
	return err
}
