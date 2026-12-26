package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var errStale = errors.New("Этот рейд уже закончился. Открой новую карточку.")

func clean(s string) string        { return strings.Join(strings.Fields(s), " ") }
func valid(s string, max int) bool { return s != "" && utf8.RuneCountInString(s) <= max }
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
func (s *State) setMap(loc *Location) {
	s.Raid = Raid{Number: s.Raid.Number, Map: loc.ID, Exits: slices.Clone(loc.Exits)}
	for i := range s.Players {
		p := &s.Players[i]
		p.Ready, p.Hostile, p.Status, p.Exits = false, false, "alive", nil
		for k := range p.Needs {
			p.Needs[k].Found = 0
		}
	}
}

// Apply only to a private, uncommitted copy of the snapshot.
func (s *State) apply(c Catalog, id string, admin bool, a Action) error {
	p := player(*s, id)
	if p == nil {
		return errAccess
	}
	r := &s.Raid
	if r.Number != a.Raid {
		return errStale
	}
	v := clean(a.Value)
	if utf8.RuneCountInString(v) > 160 {
		return errors.New("Слишком длинная запись: максимум 160 знаков")
	}
	switch a.Kind {
	case "map", "launch", "next", "addExit", "closeExit", "pin", "unpin":
		if !p.Joined && !admin {
			return errors.New("Сначала вступи в рейд")
		}
	}
	switch a.Kind {
	case "confirm", "status", "hostile", "found":
		if !r.Active || !p.Joined {
			return errors.New("Нужно быть участником текущего рейда")
		}
	case "join", "ready", "map", "launch":
		if r.Active {
			return errors.New("Состав и карта зафиксированы до конца рейда")
		}
	}
	switch a.Kind {
	case "name":
		if !valid(v, 32) {
			return errors.New("Позывной: от 1 до 32 знаков")
		}
		p.Name = v
	case "join":
		p.Joined = a.On
		if !a.On {
			p.Ready = false
		}
	case "ready":
		if !p.Joined {
			return errors.New("Сначала нажми «Иду»")
		}
		p.Ready = a.On
	case "goal":
		p.Goal = v
	case "keys":
		p.Keys = v
	case "task", "done":
		g := c.guide(v)
		if g == nil || g.Kind != "quest" {
			return errors.New("Задание не найдено")
		}
		if a.Kind == "done" {
			p.Done = toggle(p.Done, v, a.On)
			p.Tasks = toggle(p.Tasks, v, !a.On)
		} else {
			p.Tasks = toggle(p.Tasks, v, a.On)
			if a.On {
				p.Done = toggle(p.Done, v, false)
			}
		}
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
				p.Needs = append(p.Needs, Need{Item: v, Count: a.Count, FIR: a.On})
			} else if a.Count == 0 {
				p.Needs = slices.Delete(p.Needs, i, i+1)
			} else {
				n := &p.Needs[i]
				n.Count = a.Count
				n.Found = min(n.Found, n.Count)
				n.FIR = a.On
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
			} else {
				n.Count -= a.Count
				n.Found = 0
				if n.Count == 0 {
					p.Needs = slices.Delete(p.Needs, i, i+1)
				}
			}
		}
	case "status":
		switch v {
		case "alive", "dead", "out", "run":
			p.Status = v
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
	case "next":
		if !r.Active {
			return errors.New("Вы уже в лобби")
		}
		r.Number++
		s.setMap(c.location(r.Map))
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
			} else {
				e := &r.Exits[i]
				if e.Kind == a.Extra {
					return errors.New("Этот выход уже в списке")
				}
				e.Kind = a.Extra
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
	case "pin":
		if !valid(v, 64) || len(r.Pins) >= 60 || a.X < 0 || a.X > 100 || a.Y < 0 || a.Y > 100 {
			return errors.New("Проверь точку, название и лимит в 60 меток")
		}
		r.Pins = append(r.Pins, Pin{ID: token(8), Owner: id, Label: v, X: a.X, Y: a.Y})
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
	return nil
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
		if e.Kind == "un" && p.Hostile {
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
		return "yes", "Сверили все. Проверьте свободные места и оплату"
	}
	return "yes", "Все оставшиеся подтвердили условия в игре"
}

// Derive a common exit and a backup, preferring a different failure mode.
func (s *State) brief(c Catalog) {
	var live []Player
	for _, p := range s.Players {
		if p.Joined && p.Status == "alive" {
			live = append(live, p)
		}
	}
	r := &s.Raid
	r.Exits = slices.Clone(r.Exits)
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
					if e.Kind == "normal" || e.Kind != good[0].Kind {
						back = e
						break
					}
				}
				add("План Б: " + back.Name)
			}
		}
	} else {
		best, people, goals := "", 0, 0
		for _, loc := range c.Maps {
			n, t := 0, 0
			for _, p := range live {
				before := t
				for _, id := range p.Tasks {
					if g := c.guide(id); g != nil && g.Map == loc.ID {
						t++
					}
				}
				if t > before {
					n++
				}
			}
			if n > people || n == people && (t > goals || t == goals && loc.ID == r.Map) {
				best, people, goals = loc.Name, n, t
			}
		}
		if goals > 0 {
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
			if g := c.guide(id); g != nil && (g.Map == r.Map || g.Map == "") {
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
