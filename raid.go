package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var errStale = errors.New("Этот рейд уже закончился. Открой новую карточку.")

func clean(s string) string        { return strings.Join(strings.Fields(s), " ") }
func valid(s string, max int) bool { return s != "" && utf8.RuneCountInString(s) <= max }
func validCoord(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 100
}
func validFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
func norm(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case 'ё':
			return 'е'
		case '-', ' ', '.', '_', '/':
			return -1
		}
		return r
	}, strings.ToLower(s))
}
func toggle(list []string, name string, on bool) []string {
	i := slices.Index(list, name)
	if on && i == -1 {
		return append(list, name)
	}
	if !on && i != -1 {
		return slices.Delete(list, i, i+1)
	}
	return list
}
func player(s State, id string) *Player {
	for i := range s.Players {
		if s.Players[i].ID == id {
			return &s.Players[i]
		}
	}
	return nil
}
func (c Catalog) location(id string) *Location {
	for i := range c.Maps {
		if c.Maps[i].ID == id {
			return &c.Maps[i]
		}
	}
	return nil
}
func (c Catalog) guide(id string) *Guide {
	for i := range c.Guides {
		if c.Guides[i].ID == id {
			return &c.Guides[i]
		}
	}
	return nil
}
func (s State) participants() int {
	n := 0
	for _, p := range s.Players {
		if p.Joined {
			n++
		}
	}
	return n
}

// buildMapExits merges base catalog candidate exits with season-persistent squad overrides.
func (s *State) buildMapExits(loc *Location) []Exit {
	exits := slices.Clone(loc.Exits)
	if s.ExitOverrides == nil {
		return exits
	}
	for _, ov := range s.ExitOverrides[loc.ID] {
		i := slices.IndexFunc(exits, func(e Exit) bool { return norm(e.Name) == norm(ov.Name) })
		if ov.Removed {
			if i >= 0 {
				exits = slices.Delete(exits, i, i+1)
			}
			continue
		}
		if i >= 0 {
			exits[i].Kind = ov.Kind
			if ov.Note != "" {
				exits[i].Note = ov.Note
			}
		} else {
			exits = append(exits, Exit{Name: ov.Name, Kind: ov.Kind, Note: ov.Note})
		}
	}
	return exits
}

// Refresh catalog data without reopening other exits or carrying confirmations
// over to a removed exit or a different set of extraction requirements.
func (s *State) syncMapExits(loc *Location) {
	if loc.ID == "end-of-the-line" {
		s.Positions = nil
	}
	exits := s.buildMapExits(loc)
	for i := range exits {
		e := &exits[i]
		name := norm(e.Name)
		if j := slices.IndexFunc(s.Raid.Exits, func(old Exit) bool { return norm(old.Name) == name }); j >= 0 {
			e.Closed = s.Raid.Exits[j].Closed
		}
	}
	for i := range s.Players {
		p := &s.Players[i]
		p.Exits = slices.DeleteFunc(p.Exits, func(name string) bool {
			j := slices.IndexFunc(s.Raid.Exits, func(old Exit) bool { return old.Name == name })
			return j < 0 || !slices.ContainsFunc(exits, func(e Exit) bool {
				return e.Name == name && e.Kind == s.Raid.Exits[j].Kind && e.RequiresUN == s.Raid.Exits[j].RequiresUN && !e.Closed
			})
		})
	}
	s.Raid.Exits = exits
}

func (s *State) upsertExitOverride(mapID string, ov ExitOverride) {
	if s.ExitOverrides == nil {
		s.ExitOverrides = map[string][]ExitOverride{}
	}
	list := s.ExitOverrides[mapID]
	i := slices.IndexFunc(list, func(cur ExitOverride) bool { return norm(cur.Name) == norm(ov.Name) })
	if i >= 0 {
		list[i] = ov
	} else {
		list = append(list, ov)
	}
	s.ExitOverrides[mapID] = list
}

func (s *State) removeExitOverride(mapID, name string) bool {
	if s.ExitOverrides == nil {
		return false
	}
	list := s.ExitOverrides[mapID]
	i := slices.IndexFunc(list, func(cur ExitOverride) bool { return norm(cur.Name) == norm(name) })
	if i < 0 {
		return false
	}
	list = slices.Delete(list, i, i+1)
	if len(list) == 0 {
		delete(s.ExitOverrides, mapID)
	} else {
		s.ExitOverrides[mapID] = list
	}
	return true
}

// setMap resets raid-scoped fields for the chosen map while preserving:
// - season-persistent exit overrides on that map
// - unsettled Found loot counts (players settle explicitly in /after or settle_all)
func (s *State) setMap(loc *Location) {
	wasActive := s.Raid.Active
	s.Raid = Raid{Number: s.Raid.Number, Map: loc.ID, Exits: s.buildMapExits(loc)}
	s.Positions = nil
	for i := range s.Players {
		p := &s.Players[i]
		if wasActive && p.Debrief != nil && p.Debrief.Outcome == "" {
			if p.Joined {
				p.Debrief.Outcome = "unknown"
			} else {
				p.Debrief = nil
			}
		}
		p.Ready, p.Hostile, p.Status, p.Exits = false, false, "alive", nil
	}
}

// Global resets require the latest squad card; deltas only require the
// caller's latest revision so a teammate's click doesn't block them.
func strictRevision(kind string) bool {
	switch kind {
	case "next", "map", "settle", "settle_all", "toggle_key", "undo":
		return true
	}
	return false
}

// Apply only to a private, uncommitted copy of the snapshot.
func (s *State) apply(c Catalog, id string, admin bool, a Action) error {
	actor := player(*s, id)
	if actor == nil {
		return errAccess
	}
	r := &s.Raid
	if r.Number != a.Raid {
		return errStale
	}
	// Resolve target player (admin can target AFK teammates for join/ready/status/hostile).
	p := actor
	if a.Target != "" && a.Target != id {
		if !admin {
			return errAccess
		}
		switch a.Kind {
		case "join", "ready", "status", "hostile":
		default:
			return errors.New("Админ может менять только участие, готовность и статус другого игрока")
		}
		p = player(*s, a.Target)
		if p == nil {
			return errors.New("Игрок не найден")
		}
	}
	v := clean(a.Value)
	if utf8.RuneCountInString(v) > 160 {
		return errors.New("Слишком длинная запись: максимум 160 знаков")
	}
	switch a.Kind {
	case "map", "launch", "next", "addExit", "closeExit", "pin", "unpin", "remove_exit_override":
		if !actor.Joined && !admin {
			return errors.New("Сначала вступи в рейд")
		}
	}
	switch a.Kind {
	case "status", "hostile", "found":
		if !r.Active {
			return errors.New("Рейд ещё не запущен")
		}
		// Smoothly auto-join active players so mid-raid taps never hit a hard lock.
		if !p.Joined && a.Target == "" {
			p.Joined = true
			if s.participants() > 1 {
				r.Group = true
			}
		} else if !p.Joined {
			return errors.New("Игрок не участвует в текущем рейде")
		}
	case "confirm", "confirm_preset":
		// Allowed both pre-raid (lobby) and mid-raid; auto-join caller if active.
		if !p.Joined {
			if r.Active && a.Target == "" {
				p.Joined = true
				if s.participants() > 1 {
					r.Group = true
				}
			} else if !admin {
				return errors.New("Сначала вступи в рейд")
			}
		}
	case "ready", "map", "launch":
		if r.Active {
			return errors.New("Карта зафиксирована до конца рейда")
		}
	}
	if r.Active {
		p.startDebrief(r)
	}
	switch a.Kind {
	case "name":
		if !valid(v, 32) {
			return errors.New("Позывной: от 1 до 32 знаков")
		}
		p.Name = v
	case "join":
		// Works both in lobby AND for late-join / admin benching during active raid.
		p.Joined = a.On
		if !a.On {
			p.Ready = false
		} else if r.Active {
			if p.Status == "" {
				p.Status = "alive"
			}
			p.startDebrief(r)
			if s.participants() > 1 {
				r.Group = true
			}
		}
	case "ready":
		if !p.Joined {
			return errors.New("Сначала нажми «Иду»")
		}
		p.Ready = a.On
	case "goal":
		p.Goal = v
	case "visit":
		if !r.Active || !p.Joined || p.Status != "alive" {
			return errors.New("Только участник в рейде может отмечать точки")
		}
		stops := routeProgress(*r, squadRoute(*s, c))
		if v == "" || !slices.ContainsFunc(stops, func(stop RouteStop) bool { return stop.ID == v && stop.Visited != a.On }) {
			return errors.New("Точка уже изменилась. Открой маршрут заново")
		}
		r.Visited = toggle(r.Visited, v, a.On)
	case "keys":
		p.Keys = ""
		p.KeyList = splitKeyString(a.Value)
		syncPlayerKeys(p)
	case "add_key", "remove_key", "toggle_key":
		if !valid(v, 64) || norm(v) == "" {
			return errors.New("Название ключа: 1–64 знака")
		}
		syncPlayerKeys(p)
		idx := slices.IndexFunc(p.KeyList, func(k string) bool { return norm(k) == norm(v) })
		switch a.Kind {
		case "add_key":
			if idx < 0 {
				if len(p.KeyList) >= 60 {
					return errors.New("В ключнице уже 60 ключей")
				}
				p.KeyList = append(p.KeyList, v)
			}
		case "remove_key":
			if idx >= 0 {
				p.KeyList = slices.Delete(p.KeyList, idx, idx+1)
			}
		case "toggle_key":
			if idx >= 0 {
				p.KeyList = slices.Delete(p.KeyList, idx, idx+1)
			} else {
				if len(p.KeyList) >= 60 {
					return errors.New("В ключнице уже 60 ключей")
				}
				p.KeyList = append(p.KeyList, v)
			}
		}
		// The structured list is authoritative, even after deleting the last key.
		p.Keys = strings.Join(p.KeyList, ", ")
	case "task", "done":
		g := c.guide(v)
		if g == nil || g.Kind != "quest" {
			return errors.New("Задание не найдено")
		}
		switch {
		case a.Kind == "done" && a.On:
			p.setQuest(r, v, "done")
		case a.Kind == "done" || a.On:
			p.setQuest(r, v, "active")
		default:
			p.setQuest(r, v, "")
		}
	case "add_quest_bundle":
		g := c.guide(v)
		if g == nil || g.Kind != "quest" {
			return errors.New("Задание не найдено")
		}
		if a.On {
			p.setQuest(r, v, "active")
		}
		needs, keys := g.Needs, g.Keys
		if len(needs) == 0 && len(keys) == 0 {
			if pNeeds, pKeys := lookupTaskDetails(g.ID); len(pNeeds) > 0 || len(pKeys) > 0 {
				needs, keys = pNeeds, pKeys
			}
		}
		for _, gn := range needs {
			item := clean(gn.Item)
			if !valid(item, 64) || norm(item) == "" || gn.Count <= 0 {
				continue
			}
			addOrMergeNeed(p, Need{
				Item:   item,
				ItemID: gn.ItemID,
				Source: g.ID,
				Count:  min(99, gn.Count),
				FIR:    gn.FIR,
			})
		}
		syncPlayerKeys(p)
		for _, k := range keys {
			k = clean(k)
			if !valid(k, 64) || norm(k) == "" {
				continue
			}
			if !slices.ContainsFunc(p.KeyList, func(cur string) bool { return norm(cur) == norm(k) }) && len(p.KeyList) < 60 {
				p.KeyList = append(p.KeyList, k)
			}
		}
		syncPlayerKeys(p)
	case "need", "found", "settle":
		if !valid(v, 64) || norm(v) == "" || a.Count < 0 || a.Count > 99 {
			return errors.New("Проверь предмет (до 64 знаков) и количество (0–99)")
		}
		i := slices.IndexFunc(p.Needs, func(n Need) bool { return norm(n.Item) == norm(v) })
		if a.Kind == "need" {
			if i == -1 {
				if a.Count == 0 {
					return nil
				}
				if len(p.Needs) >= 40 {
					return errors.New("В списке уже 40 предметов")
				}
				p.Needs = append(p.Needs, Need{Item: v, ItemID: clean(a.Extra), Count: a.Count, FIR: a.On})
			} else if a.Count == 0 {
				if r.Active && p.Joined && p.Needs[i].Found > 0 {
					p.Needs[i].Found = 0
					p.Debrief.found(p.Needs[i])
				}
				p.Needs = slices.Delete(p.Needs, i, i+1)
			} else {
				n := &p.Needs[i]
				n.Count = a.Count
				n.Found = min(n.Found, n.Count)
				n.FIR = a.On
				if r.Active && p.Joined && n.Found > 0 {
					p.Debrief.found(*n)
				}
				if a.Extra != "" {
					n.ItemID = clean(a.Extra)
				}
			}
		} else {
			if i < 0 {
				return errors.New("Сначала добавь предмет в список")
			}
			n := &p.Needs[i]
			if a.Count > n.Count {
				return errors.New("Количество больше остатка")
			}
			if a.Kind == "found" {
				n.Found = a.Count
				p.Debrief.found(*n)
			} else {
				p.Debrief.settle(*n, a.Count)
				n.Count -= a.Count
				n.Found = 0
				if n.Count == 0 {
					p.Needs = slices.Delete(p.Needs, i, i+1)
				}
			}
		}
	case "settle_all":
		mode := strings.ToLower(v)
		switch mode {
		case "survived":
			kept := p.Needs[:0]
			for _, n := range p.Needs {
				if n.Found > 0 {
					count := min(n.Found, n.Count)
					p.Debrief.settle(n, count)
					n.Count -= count
					n.Found = 0
				}
				if n.Count > 0 {
					kept = append(kept, n)
				}
			}
			p.Needs = kept
			if r.Active && p.Joined {
				p.Status = "out"
			}
			p.recordOutcome("out")
		case "dead":
			keepFIRInPouch := a.On && p.ModifierFlags.FIRPouch
			for i := range p.Needs {
				if keepFIRInPouch && p.Needs[i].FIR {
					continue
				}
				p.Debrief.settle(p.Needs[i], 0)
				p.Needs[i].Found = 0
			}
			if r.Active && p.Joined {
				p.Status = "dead"
			}
			if p.Debrief != nil && p.Debrief.Outcome != "mia" {
				p.recordOutcome("dead")
			}
		default:
			return errors.New("Укажи режим разбора: survived или dead")
		}
	case "set_modifiers":
		ids, flags, problem := computeModifierFlags(a.Items)
		if problem != "" {
			return errors.New(problem)
		}
		p.Modifiers = ids
		p.ModifierFlags = flags
	case "status":
		switch v {
		case "alive", "dead", "out", "run":
			p.Status = v
			p.recordOutcome(v)
		default:
			return errors.New("Неизвестный исход")
		}
	case "hostile":
		p.Hostile = a.On
	case "map":
		loc := c.location(v)
		if loc == nil {
			return errors.New("Локация не найдена")
		}
		if r.Map != loc.ID {
			s.setMap(loc)
		}
	case "launch":
		if s.participants() == 0 {
			return errors.New("Никто не записался в рейд")
		}
		r.Active = true
		r.Group = s.participants() > 1
		s.startDebriefs()
	case "next":
		if !r.Active {
			return errors.New("Вы уже в лобби")
		}
		r.Number++
		loc := c.location(r.Map)
		if loc == nil && len(c.Maps) > 0 {
			loc = &c.Maps[0]
		}
		if loc != nil {
			s.setMap(loc)
		}
	case "addExit", "closeExit", "confirm":
		i := slices.IndexFunc(r.Exits, func(e Exit) bool { return norm(e.Name) == norm(v) })
		if a.Kind == "addExit" {
			if !valid(v, 56) || norm(v) == "" || i == -1 && len(r.Exits) >= 32 {
				return errors.New("До 32 выходов, название — 1–56 знаков")
			}
			switch a.Extra {
			case "normal", "car", "un", "solo":
			default:
				return errors.New("Укажи тип выхода")
			}
			if i == -1 {
				r.Exits = append(r.Exits, Exit{Name: v, Kind: a.Extra})
				s.upsertExitOverride(r.Map, ExitOverride{Name: v, Kind: a.Extra})
			} else {
				e := &r.Exits[i]
				if e.Kind == a.Extra {
					return errors.New("Этот выход уже в списке")
				}
				e.Kind = a.Extra
				s.upsertExitOverride(r.Map, ExitOverride{Name: e.Name, Kind: a.Extra, Note: e.Note})
				for j := range s.Players {
					q := &s.Players[j]
					q.Exits = toggle(q.Exits, e.Name, false)
				}
			}
		} else {
			if i < 0 {
				return errors.New("Выход не найден на текущей карте")
			}
			e := &r.Exits[i]
			if a.Kind == "confirm" {
				if a.On && e.Closed {
					return errors.New("Этот выход закрыт отрядом")
				}
				p.Exits = toggle(p.Exits, e.Name, a.On)
			} else {
				e.Closed = a.On
				if a.On {
					for j := range s.Players {
						q := &s.Players[j]
						q.Exits = toggle(q.Exits, e.Name, false)
					}
				}
			}
		}
	case "remove_exit_override":
		mapID := r.Map
		if a.Extra != "" {
			mapID = a.Extra
		}
		if !s.removeExitOverride(mapID, v) {
			return errors.New("Правка выхода не найдена")
		}
		if mapID == r.Map {
			if loc := c.location(r.Map); loc != nil {
				s.syncMapExits(loc)
			}
		}
	case "confirm_preset":
		mode := strings.ToLower(v)
		switch {
		case mode == "clear":
			p.Exits = nil
		case mode == "all_normal":
			for _, e := range r.Exits {
				if e.Kind == "normal" && !e.Closed {
					p.Exits = toggle(p.Exits, e.Name, a.On)
				}
			}
		case len(a.Items) > 0:
			for _, raw := range a.Items {
				name := clean(raw)
				idx := slices.IndexFunc(r.Exits, func(e Exit) bool { return norm(e.Name) == norm(name) })
				if idx < 0 {
					continue
				}
				e := r.Exits[idx]
				if a.On && e.Closed {
					continue
				}
				p.Exits = toggle(p.Exits, e.Name, a.On)
			}
		default:
			return errors.New("Укажи список выходов или пресет all_normal/clear")
		}
	case "pin":
		if !valid(v, 64) || len(r.Pins) >= 60 || !validCoord(a.X) || !validCoord(a.Y) {
			return errors.New("Проверь точку, название и лимит в 60 меток")
		}
		kind := strings.ToLower(clean(a.Extra))
		switch kind {
		case "", "rally", "enemy", "loot", "quest", "note":
		default:
			kind = "note"
		}
		floor := ""
		if len(a.Items) > 0 {
			floor = clean(a.Items[0])
		}
		r.Pins = append(r.Pins, Pin{
			ID:        token(8),
			Owner:     id,
			Label:     v,
			Kind:      kind,
			Floor:     floor,
			CreatedAt: time.Now().Unix(),
			X:         a.X,
			Y:         a.Y,
		})
	case "unpin":
		i := slices.IndexFunc(r.Pins, func(pt Pin) bool { return pt.ID == v })
		if i < 0 {
			return errors.New("Точка уже удалена")
		}
		if !admin && id != r.Pins[i].Owner {
			return errors.New("Снять метку может только автор или командир")
		}
		r.Pins = slices.Delete(r.Pins, i, i+1)
	default:
		return errors.New("Неизвестное действие")
	}
	if !p.Joined || p.Status != "alive" {
		delete(s.Positions, p.ID)
	}
	return nil
}

func addOrMergeNeed(p *Player, incoming Need) {
	i := slices.IndexFunc(p.Needs, func(n Need) bool {
		if incoming.ItemID != "" && n.ItemID != "" && n.ItemID == incoming.ItemID {
			return true
		}
		return norm(n.Item) == norm(incoming.Item)
	})
	if i >= 0 {
		n := &p.Needs[i]
		if incoming.FIR && !n.FIR {
			n.FIR = true
			if n.Found > 0 && p.Debrief != nil {
				p.Debrief.item(*n).FIR = true
			}
		}
		if incoming.ItemID != "" && n.ItemID == "" {
			n.ItemID = incoming.ItemID
		}
		if incoming.Count > n.Count {
			n.Count = min(99, incoming.Count)
		}
		return
	}
	if len(p.Needs) >= 40 {
		return
	}
	p.Needs = append(p.Needs, incoming)
}

func (e Exit) needsUN() bool {
	return e.Kind == "un" || e.RequiresUN
}

func verdict(e Exit, group, active bool, live []Player) (string, string) {
	if e.Closed {
		return "no", "Закрыт отрядом"
	}
	if e.Kind == "solo" && group {
		return "no", "Зашли группой — соло-выход недоступен"
	}
	if !active {
		return "check", "Сверить список и условия после спавна"
	}
	if len(live) == 0 {
		return "check", "Нет участников в рейде"
	}
	var check []string
	for _, p := range live {
		if e.needsUN() && p.Hostile {
			return "no", "ООН враждебна: " + p.Name
		}
		if !slices.Contains(p.Exits, e.Name) {
			check = append(check, p.Name)
		}
	}
	if len(check) > 0 {
		return "check", "Не подтвердили: " + strings.Join(check, ", ")
	}
	if e.Kind == "car" {
		if len(live) > 4 {
			return "check", fmt.Sprintf("В машину влезут только 4 из %d", len(live))
		}
		return "yes", "Сверили все. Проверьте свободные места и оплату"
	}
	return "yes", "Все оставшиеся подтвердили условия в игре"
}

// Derive a common exit and a backup, preferring a different failure mode.
func (s *State) brief(c Catalog) {
	s.Plan = nil
	var live []Player
	for _, p := range s.Players {
		if p.Joined && p.Status == "alive" {
			live = append(live, p)
		}
	}
	r := &s.Raid
	r.Exits = slices.Clone(r.Exits)
	r.RecommendedMap = ""
	var good []Exit
	for i := range r.Exits {
		e := &r.Exits[i]
		e.Verdict, e.Reason = verdict(*e, r.Group || (!r.Active && len(live) > 1), r.Active, live)
		if e.Verdict == "yes" {
			good = append(good, *e)
		}
	}
	add := func(line string) { s.Plan = append(s.Plan, line) }
	if len(live) == 0 {
		if r.Active {
			add("Рейд завершён. Сверьте статус FIR и отметьте только то, что вынесли.")
		} else {
			add("Отметь «Иду» и выбери задания. Подберём карту для отряда.")
		}
		return
	}
	if r.Active {
		if len(good) == 0 {
			add("Нет подтверждённого общего выхода. Сверьте условия в игре каждый за себя.")
		} else {
			add("По отметкам всех: " + good[0].Name + ". " + good[0].Reason)
			if len(good) == 1 {
				add("Запасного пока нет. Подтвердите ещё один выход.")
			} else {
				back := good[1]
				for _, e := range good[1:] {
					if good[0].needsUN() && e.needsUN() {
						continue
					}
					if e.Kind == "normal" || e.Kind != good[0].Kind {
						back = e
						break
					}
				}
				if good[0].needsUN() && back.needsUN() {
					add("Запасной: " + back.Name + ". Оба выхода зависят от ООН. Нужен ещё один.")
				} else {
					add("План Б: " + back.Name)
				}
			}
		}
	} else {
		bestID, best, people, goals := "", "", 0, 0
		for _, loc := range c.Maps {
			n, t := 0, 0
			for _, p := range live {
				before := t
				for _, id := range p.Tasks {
					if g := c.guide(id); g != nil && g.onMap(loc.ID) {
						t++
					}
				}
				if t > before {
					n++
				}
			}
			if n > people || n == people && (t > goals || t == goals && loc.ID == r.Map) {
				bestID, best, people, goals = loc.ID, loc.Name, n, t
			}
		}
		if goals > 0 {
			r.RecommendedMap = bestID
			add(fmt.Sprintf("Лучшее пересечение: %s · игроков с целями %d/%d · заданий %d", best, people, len(live), goals))
		} else {
			add("После спавна сверьте выходы и договоритесь о точке сбора.")
		}
	}
	for _, p := range live {
		var objectives []string
		if p.Goal != "" {
			objectives = append(objectives, p.Goal)
		}
		for _, id := range p.Tasks {
			if g := c.guide(id); g != nil && (g.onMap(r.Map) || g.Map == "" && len(g.Maps) == 0) {
				objectives = append(objectives, g.Title)
			}
		}
		if p.Keys != "" {
			objectives = append(objectives, "ключи: "+p.Keys)
		}
		if len(objectives) > 0 {
			add(p.Name + ": " + strings.Join(objectives, " · "))
		}
	}
}
