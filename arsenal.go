package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// One immutable price/compatibility snapshot. The small memo lives with it, so
// a refresh cannot mix yesterday's weapon prices with today's medical costs.
type armShelf struct {
	items                        map[string]*armItem
	list                         []*armItem
	quests                       map[string]string
	fetched                      time.Time
	updated                      int64
	closed, seasonal, newWeapons bool
	lastScan                     int64
	mu                           sync.Mutex
	memo                         []*armLibrary
}

type armKey struct {
	filter           armFilter
	done             string
	markup, discount bool
}

type armLibrary struct {
	key          armKey
	until        time.Time
	market       armMarket
	guns         []armGun
	ammo, plates []armStat
}

func newArmShelf(s *catalogSnapshot) *armShelf {
	if !s.HasArmory {
		return nil
	}
	a := &armShelf{items: make(map[string]*armItem), quests: make(map[string]string), fetched: s.Fetched,
		closed: s.MarketClosed, seasonal: s.Season.ID != ""}
	for n := range s.rows {
		r := &s.rows[n]
		if r.QuestID != "" {
			if alias := matchCuratedQuestID(r); alias != "" {
				a.quests[r.QuestID] = alias
			}
		}
		if it := r.Equipment; it != nil {
			a.items[it.ID] = it
			a.list = append(a.list, it)
			a.updated = max(a.updated, it.UpdatedAt)
			if it.Flea > 0 {
				a.lastScan = max(a.lastScan, it.Scan)
			}
			if it.Properties.PropertiesType == "ItemPropertiesWeapon" && strings.Contains(it.Slug, "famas") {
				a.newWeapons = true
			}
		}
	}
	slices.SortFunc(a.list, func(x, y *armItem) int { return strings.Compare(x.ID, y.ID) })
	return a
}

// The seasonal catalog is the default when active. Only then keep a separate
// regular item feed for permanent characters. No second fetch for normal PvP.
func (i *index) refreshRegularArmory(ctx context.Context) {
	s := i.current.Load()
	if !s.usable(time.Now()) {
		return
	}
	if s.Season.ID == "" {
		i.regular.Store(s.gear)
		return
	}
	if old := i.regular.Load(); old != nil && time.Since(old.fetched) < 3*time.Hour {
		return
	}
	imp := catalogImport{idx: i, ctx: ctx, mode: "regular", itemIndex: make(map[string]int, 6000),
		s: &catalogSnapshot{catalogHeader: catalogHeader{Fetched: time.Now().UTC()}}}
	var err error
	imp.traders, imp.tradersEn, err = imp.dictionaryPair("traders")
	if err == nil {
		err = imp.items(nil)
	}
	if err != nil {
		log.Printf("Арсенал: regular: %v", err)
		return
	}
	i.regular.Store(newArmShelf(imp.s))
}

func (a *armShelf) library(key armKey, now time.Time) *armLibrary {
	// Requests with different budgets or maps can reuse the same weapon trees.
	key.filter.Budget, key.filter.Map, key.filter.Task = 0, "", ""
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, v := range a.memo {
		if v.key == key && now.Before(v.until) {
			return v
		}
	}
	lib := &armLibrary{key: key, market: a.market(key, now), until: now.Add(10 * time.Minute)}
	for _, it := range a.list {
		if it.UpdatedAt > 0 && armFresh(it.UpdatedAt, now) {
			lib.until = minExpiry(lib.until, it.UpdatedAt)
		}
		if key.filter.Flea && it.Flea > 0 && armFresh(it.Scan, now) {
			lib.until = minExpiry(lib.until, it.Scan)
		}
	}
	lib.guns = armGuns(&lib.market)
	lib.ammo, lib.plates = lib.market.comparison()
	if len(a.memo) == 4 {
		a.memo = slices.Delete(a.memo, 0, 1)
	}
	a.memo = append(a.memo, lib)
	return lib
}

func minExpiry(t time.Time, ts int64) time.Time {
	if deadline := time.Unix(ts+86401, 0); deadline.Before(t) {
		return deadline
	}
	return t
}

func (s *server) arsenal(id string, f armFilter) (armResult, error) {
	s.mu.RLock()
	p := player(s.state, id)
	if p == nil {
		s.mu.RUnlock()
		return armResult{}, errAccess
	}
	if f.Map == "" {
		f.Map = s.state.Raid.Map
	}
	validMap := s.cat.location(f.Map) != nil
	flags, modifiers := p.ModifierFlags, p.Modifiers
	done := strings.Join(p.Done, "\x00")
	s.mu.RUnlock()
	if f.Style == "" {
		f.Style = "flex"
	}
	if f.Task == "" {
		f.Task = "quest"
	}
	if f.Level == 0 {
		f.Level = 2
	}
	if !validMap || f.Budget < 0 || f.Budget > 10000000 || f.Level < 1 || f.Level > 4 ||
		(f.Mode != "" && f.Mode != "regular" && f.Mode != "untar") || (f.Task != "quest" && f.Task != "pvp" && f.Task != "loot") ||
		(f.Style != "flex" && f.Style != "range" && f.Style != "push") {
		return armResult{}, errors.New("Проверь карту, стиль, задачу, режим, ЛЛ 1–4 и бюджет до 10 млн ₽")
	}
	now := time.Now()
	snap := s.idx.current.Load()
	var shelf *armShelf
	if snap.usable(now) {
		shelf = snap.gear
	}
	requested := f.Mode
	if shelf != nil && shelf.seasonal && (f.Mode == "regular" || snap.UnreliableTraders) {
		shelf = s.idx.regular.Load()
		done = "" // seasonal quest completions do not unlock permanent offers
		if requested != "regular" {
			f.Mode = "untar" // apply preview restrictions even when the caller selected Auto
		}
	}
	if shelf == nil || len(shelf.items) == 0 {
		return armResult{}, errors.New("Арсенал загружает данные tarkov.dev. Повтори после обновления справочника")
	}
	var problem string
	if len(modifiers) > 0 && f.Mode != "regular" {
		modifiers, flags, problem = computeModifierFlags(modifiers)
	}
	r := shelf.plan(f, flags.NoFlea, modifiers, done, now)
	r.Filter.Mode = requested
	if requested != "regular" && snap.UnreliableTraders {
		r.Notice = "Цены UNTAR массово занижены. " + r.Notice
	}
	if problem != "" {
		r.Notice = problem + ". Перки не учтены. " + r.Notice
	}
	return r, nil
}

func (a *armShelf) plan(f armFilter, noFlea bool, mods []string, done string, now time.Time) armResult {
	var notices []string
	r := armResult{Mode: "regular", Updated: time.Unix(a.updated, 0).UTC(), NoFlea: a.closed}
	if a.updated == 0 {
		r.Updated = a.fetched
	}
	if a.seasonal {
		r.Mode = "untar"
	}
	if a.newWeapons || a.seasonal {
		r.Patch = "1.4+"
	} else {
		notices = append(notices, "Данные 1.4 не подтверждены. После обновления сверь цены и ассортимент в игре.")
	}
	if a.closed {
		notices = append(notices, "Торги закрыты.")
	} else if a.seasonal && !armFresh(a.lastScan, now) {
		r.NoFlea = true
		notices = append(notices, "Свежих цен Мирохолки нет. Доступ — после общего сбора топлива.")
	}
	key := armKey{done: done}
	if f.Mode == "untar" || f.Mode == "" && a.seasonal {
		if !a.seasonal {
			key.done = ""
			r.NoFlea = true
			notices = append(notices, "Оценка для UNTAR по обычному PvP, без доллара и барахолки. Сверь наличие в игре.")
		} else if f.Flea && !noFlea && !r.NoFlea {
			notices = append(notices, "Мирохолка открывается после общего сбора топлива. В игре оплата в евро, здесь оценка в ₽.")
		}
		if noFlea || slices.Contains(mods, "no-flea-market") {
			r.NoFlea = true
			notices = append(notices, "В профиле выключена барахолка.")
		}
		key.markup = slices.Contains(mods, "personality-vacuum")
		key.discount = slices.Contains(mods, "third-leg")
		if key.markup {
			notices = append(notices, "Торговцы +50% по профилю.")
		}
		if key.discount {
			notices = append(notices, "Терапевт −5% по профилю.")
		}
		if slices.Contains(mods, "allergic") {
			notices = append(notices, "Аллергия: сверь препараты с личными ограничениями.")
		}
	}
	if r.NoFlea {
		f.Flea = false
	}
	r.Filter = f
	key.filter = f
	if key.filter.Mode == "" {
		key.filter.Mode = r.Mode
	}
	lib := a.library(key, now)
	r.Guns, r.Ammo, r.Plates = lib.guns, lib.ammo, lib.plates
	market := lib.market
	market.Filter = f
	var floor int
	r.Kits, floor = armKits(&market, r.Guns)
	if len(r.Kits) == 0 {
		if floor > f.Budget {
			notices = append(notices, fmt.Sprintf("Полный комплект от %d ₽. Увеличь бюджет на %d ₽.", floor, floor-f.Budget))
		} else if !armFresh(a.updated, now) {
			notices = append(notices, "Цены старше суток. Сравнение доступно, подбор ждёт свежих предложений.")
		} else {
			notices = append(notices, "Не хватает доступных позиций для полного комплекта. Проверь уровень торговцев и доступ к барахолке.")
		}
	}
	if r.Guns == nil {
		r.Guns = []armGun{}
	}
	if r.Ammo == nil {
		r.Ammo = []armStat{}
	}
	if r.Plates == nil {
		r.Plates = []armStat{}
	}
	r.Notice = strings.Join(notices, " ")
	return r
}

func armShareURL(origin string, f armFilter, gunID string) string {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	q := url.Values{"map": {f.Map}, "budget": {strconv.Itoa(f.Budget)}, "level": {strconv.Itoa(f.Level)}, "style": {f.Style}, "task": {f.Task}, "mode": {f.Mode}, "flea": {"0"}}
	if f.Flea {
		q.Set("flea", "1")
	}
	if gunID != "" {
		q.Set("gun", gunID)
	}
	return u.Scheme + "://" + u.Host + "/#arsenal?" + q.Encode()
}
