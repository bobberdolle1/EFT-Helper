package main

import (
	"fmt"
	"slices"
)

// RaidDebrief follows one personal sortie, not the squad's lobby. Only a new
// departure by this player replaces it. An empty outcome means still playing.
type RaidDebrief struct {
	Number  int            `json:"number"`
	Map     string         `json:"map"`
	Outcome string         `json:"outcome,omitempty"`
	Quests  []debriefQuest `json:"quests,omitempty"`
	Loot    []debriefItem  `json:"loot,omitempty"`
}

type debriefQuest struct {
	ID     string `json:"id"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type debriefItem struct {
	Item      string `json:"item"`
	Carry     int    `json:"carry,omitempty"` // unsettled before departure
	Pending   int    `json:"pending,omitempty"`
	Credited  int    `json:"credited,omitempty"`
	Unchecked int    `json:"unchecked,omitempty"` // marks cleared without credit
	FIR       bool   `json:"fir,omitempty"`       // requirement, not proof
}

func (s *State) startDebriefs() {
	if s.Raid.Active {
		for i := range s.Players {
			s.Players[i].startDebrief(&s.Raid)
		}
	}
}

func (p *Player) startDebrief(r *Raid) {
	if !p.Joined || p.Debrief != nil && p.Debrief.Number == r.Number {
		return
	}
	d := &RaidDebrief{Number: r.Number, Map: r.Map}
	if p.Status != "alive" {
		d.Outcome = p.Status
	}
	for _, n := range p.Needs {
		if n.Found > 0 {
			d.Loot = append(d.Loot, debriefItem{Item: n.Item, Carry: n.Found})
		}
	}
	p.Debrief = d
}

// The radio may explicitly report MIA, which is grouped with dead for exits.
func (p *Player) recordOutcome(outcome string) {
	if d := p.Debrief; d != nil {
		if outcome == "alive" {
			outcome = ""
		}
		d.Outcome = outcome
	}
}

// Track net changes, not button presses. Removing a task is not failing it;
// only a game notification can establish a failure.
func (p *Player) setQuest(r *Raid, id, state string) bool {
	before := ""
	if slices.Contains(p.Done, id) {
		before = "done"
	} else if slices.Contains(p.Tasks, id) {
		before = "active"
	}
	if state == before || before == "done" && (state == "" || state == "failed") {
		return false
	}
	changed := before != "" || state != "failed"
	if changed {
		p.Tasks = toggle(p.Tasks, id, state == "active")
		p.Done = toggle(p.Done, id, state == "done")
	}
	if r.Active && p.Joined {
		d := p.Debrief
		for i := range d.Quests {
			q := &d.Quests[i]
			if q.ID == id {
				changed = changed || q.After != state
				q.After = state
				return changed
			}
		}
		d.Quests = append(d.Quests, debriefQuest{ID: id, Before: before, After: state})
		return true
	}
	return changed
}

func (d *RaidDebrief) item(n Need) *debriefItem {
	for i := range d.Loot {
		if d.Loot[i].Item == n.Item {
			return &d.Loot[i]
		}
	}
	d.Loot = append(d.Loot, debriefItem{Item: n.Item})
	return &d.Loot[len(d.Loot)-1]
}

// Found is an absolute count. Repeated taps and count corrections must not
// accumulate, and carry-over from a previous sortie isn't a fresh find.
func (d *RaidDebrief) found(n Need) {
	it := d.item(n)
	it.Carry = min(it.Carry, n.Found)
	pending := n.Found - it.Carry
	// A correction can re-mark items released by a mistaken death or hand-in.
	it.Unchecked = max(0, it.Unchecked-max(0, pending-it.Pending))
	it.Pending = pending
	it.FIR = n.FIR
}

// Settlement is the only evidence of a hand-in. A partial settlement clears
// the whole mark; keep the remainder uncertain until explicitly credited.
func (d *RaidDebrief) settle(n Need, count int) {
	if d == nil || count == 0 && n.Found == 0 {
		return
	}
	it := d.item(n)
	credit := max(0, count-it.Carry)
	it.Credited += credit
	it.Unchecked = max(0, it.Unchecked+it.Pending-credit)
	it.Carry, it.Pending = 0, 0
	it.FIR = n.FIR
}

// An admin correcting the outcome must not roll back an intervening personal
// hand-in or radio task event (and vice versa).
func undoDebrief(p, before, after *Player) bool {
	cur, b, a := p.Debrief, before.Debrief, after.Debrief
	if b == nil || a == nil || b.Number != a.Number || cur == nil || cur.Number != a.Number {
		return undoField(&p.Debrief, b, a)
	}
	return undoField(&cur.Outcome, b.Outcome, a.Outcome) &&
		undoField(&cur.Loot, b.Loot, a.Loot) && undoField(&cur.Quests, b.Quests, a.Quests)
}

// Keep lists short enough for both a spoken answer and a Telegram card.
type debriefList struct {
	text  string
	count int
}

func (l *debriefList) add(text string) {
	switch l.count {
	case 0:
		l.text = text
	case 1:
		l.text += " · " + text
	}
	l.count++
}

func (l debriefList) line(lines []string, label string) []string {
	if l.text == "" {
		return lines
	}
	if l.count > 2 {
		l.text += fmt.Sprintf(" и ещё %d", l.count-2)
	}
	return append(lines, label+l.text)
}

func debriefLines(s State, id string, c Catalog) []string {
	p := player(s, id)
	if p == nil || p.Debrief == nil || p.Debrief.Outcome == "" {
		return nil
	}
	d := p.Debrief
	outcome := "исход не отмечен"
	switch d.Outcome {
	case "out":
		outcome = "вышел"
	case "dead":
		outcome = "погиб"
	case "run":
		outcome = "пробежка"
	case "mia":
		outcome = "пропал без вести"
	}
	name := d.Map
	if loc := c.location(d.Map); loc != nil {
		name = loc.Name
	}
	lines := []string{fmt.Sprintf("Рейд №%d · %s · %s", d.Number, name, outcome)}
	var done, started, failed debriefList
	for _, q := range d.Quests {
		if q.Before == q.After || q.After == "" {
			continue
		}
		title := q.ID
		if g := c.guide(q.ID); g != nil {
			title = g.Title
		}
		switch q.After {
		case "done":
			done.add(title)
		case "active":
			started.add(title)
		case "failed":
			failed.add(title)
		}
	}
	lines = done.line(lines, "Выполнено: ")
	lines = failed.line(lines, "Провалено: ")
	lines = started.line(lines, "Взято в работу: ")
	var credited, check debriefList
	fir := false
	for _, it := range d.Loot {
		if it.Credited > 0 {
			credited.add(fmt.Sprintf("%s ×%d", it.Item, it.Credited))
		}
		if count := it.Pending + it.Unchecked; count > 0 {
			check.add(fmt.Sprintf("%s ×%d", it.Item, count))
			fir = fir || it.FIR
		}
	}
	lines = credited.line(lines, "Зачтено: ")
	label := "Проверь в схроне"
	if d.Outcome == "dead" || d.Outcome == "mia" {
		label = "Возможные потери"
		if fir {
			label += " (проверь FIR)"
		}
	} else if fir {
		label = "Сверь лут и FIR в схроне"
	}
	lines = check.line(lines, label+": ")

	var needs debriefList
	for _, n := range p.Needs {
		if needs.count == 2 {
			needs.count = len(p.Needs)
			break
		}
		item := fmt.Sprintf("%s ×%d", n.Item, n.Count)
		if n.FIR {
			item += " с FIR"
		}
		needs.add(item)
	}
	lines = needs.line(lines, "Ещё нужно по списку: ")
	var goals debriefList
	if p.Goal != "" {
		goals.add(p.Goal)
	}
	for i, qid := range p.Tasks {
		if goals.count == 2 {
			goals.count += len(p.Tasks) - i
			break
		}
		if g := c.guide(qid); g != nil {
			goal := g.Title
			if loc := c.location(g.Map); loc != nil {
				goal += " — " + loc.Name
			}
			goals.add(goal)
		}
	}
	if goals.text == "" && needs.text == "" {
		goals.add("выбери следующее задание")
	}
	return goals.line(lines, "Дальше: ")
}
