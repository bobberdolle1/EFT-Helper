package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Refresh builds a replacement privately. Searches only see complete, immutable snapshots.
type index struct {
	path    string
	refresh sync.Mutex
	current atomic.Pointer[catalogSnapshot]
}

type catalogSeason struct {
	ID, Name   string
	Start, End int64 // Unix milliseconds in the JSON API
}

func (s catalogSeason) active(now time.Time) bool {
	return s.ID != "" && s.ID != "69e232a764dfe95549003f0f" &&
		strings.EqualFold(strings.TrimSpace(s.Name), "UNTAR Control") &&
		s.Start > 0 && s.Start <= now.UnixMilli() && now.UnixMilli() < s.End
}

type catalogHeader struct {
	Season  catalogSeason // zero value means regular, never a previous season
	Fetched time.Time
	Count   int
}

type catalogSnapshot struct {
	catalogHeader
	rows []catalogEntry
}

type catalogEntry struct {
	Hit
	QuestID, MapID string `json:",omitempty"`
	Names          string // searchable RU/EN names, abbreviations and synonyms
	Details        string `json:",omitempty"` // normalized objectives or ingredients
	Prices         string `json:",omitempty"`
	Updated        int64  `json:",omitempty"`
}

func (s *catalogSnapshot) usable(now time.Time) bool {
	if s == nil || s.Fetched.After(now) {
		return false
	}
	return s.Season.ID == "" || (s.Season.active(now) && s.Fetched.UnixMilli() >= s.Season.Start && now.Sub(s.Fetched) < 24*time.Hour)
}

func loadIndex(dataDir string) *index {
	i := &index{path: filepath.Join(dataDir, "catalog-v1.jsonl")}
	f, err := os.Open(i.path)
	if err != nil {
		return i
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 32<<20))
	s := &catalogSnapshot{}
	if d.Decode(&s.catalogHeader) != nil || !s.usable(time.Now()) || s.Count <= 0 || s.Count > 50000 {
		return i
	}
	s.rows = make([]catalogEntry, s.Count)
	for n := range s.rows {
		r := &s.rows[n]
		if d.Decode(r) != nil || r.Title == "" || r.Names == "" || !catalogLink(r.URL) {
			return i
		}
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
	defer os.Remove(f.Name())
	w := bufio.NewWriterSize(f, 64<<10)
	encoder := json.NewEncoder(w)
	err = encoder.Encode(s.catalogHeader)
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
	return os.Rename(f.Name(), i.path)
}

func (i *index) Refresh(ctx context.Context) error {
	if !i.refresh.TryLock() {
		return nil
	}
	defer i.refresh.Unlock()

	season, metaErr := fetchCatalogSeason(ctx)
	now := time.Now()
	old := i.current.Load()
	if metaErr != nil && old.usable(now) && old.Season.ID != "" {
		// A network outage is not evidence that the season changed.
		return metaErr
	}
	if !season.active(now) {
		season = catalogSeason{}
	}
	if old != nil && old.Season.ID != "" && old.Season != season {
		i.current.Store(nil)
		if err := os.Remove(i.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Never fetch the heavy sets on every metadata check or application restart.
	ttl := 24 * time.Hour
	if season.ID != "" {
		ttl = 3 * time.Hour
	}
	if old.usable(now) && old.Season == season && now.Sub(old.Fetched) < ttl {
		return metaErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s, err := fetchCatalog(ctx, season)
	if err != nil && season.ID != "" && !old.usable(now) && ctx.Err() == nil {
		// During a rollover the endpoints can switch at different times.
		metaErr = err
		s, err = fetchCatalog(ctx, catalogSeason{})
	}
	if err != nil {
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
		label = "UNTAR Control"
	}
	return fmt.Sprintf("%s · справочник tarkov.dev от %s. Условия рейда сверяйте в игре.", label, s.Fetched.UTC().Format("02.01.2006 15:04 UTC"))
}

var catalogAliases = strings.NewReplacer(
	"салева", "salewa", "салеву", "salewa", "салевы", "salewa", "ледекс", "ledx",
	"аксу", "aks74u", "ак74у", "aks74u", "скс", "sks", "мр", "mp", "мп", "mp", "м4", "m4", "м8", "m8", "м9", "m9",
	"х", "x", "×", "x", "ё", "е",
)

// Ignore punctuation in model names and calibres: MP-133 / мр133, 5,45х39 / 5.45x39.
func catalogKey(text string) string {
	text = catalogAliases.Replace(strings.ToLower(text))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, text)
}

func catalogNames(parts ...string) string {
	var b strings.Builder
	b.WriteByte('\n')
	for _, part := range parts {
		if key := catalogKey(part); key != "" {
			b.WriteString(key)
			b.WriteByte('\n')
		}
	}
	return b.String()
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
		case strings.Contains(r.Names, key):
			score = 6
		default:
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
		if r.Prices != "" {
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
		label = "UNTAR Control"
	}
	var hits []Hit
	for _, m := range best {
		r := m.row
		if r == nil {
			break
		}
		h := r.Hit
		h.Text = label + " · " + h.Text
		if r.Prices != "" {
			updated := time.Unix(r.Updated, 0).UTC()
			if !updated.After(now) && now.Sub(updated) < 6*time.Hour && updated.UnixMilli() >= s.Season.Start {
				h.Text += "\nПокупка (" + updated.Format("02.01 15:04 UTC") + "): " + r.Prices
			}
		}
		hits = append(hits, h)
	}
	return hits
}
