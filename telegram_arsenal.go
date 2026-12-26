package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

type tgArsenalHub interface {
	arsenal(string, armFilter) (armResult, error)
}

type tgArmQuery struct {
	f      armFilter
	target string // list, maps, or tgRef of the selected preset and tier
	page   int
}

type tgArmChoice struct{ code, value, label string }

var (
	tgArmTasks  = []tgArmChoice{{"q", "quest", "Задания"}, {"p", "pvp", "PvP"}, {"l", "loot", "Лут"}}
	tgArmStyles = []tgArmChoice{{"p", "push", "Штурм"}, {"f", "flex", "Универсал"}, {"r", "range", "Дистанция"}}
	tgArmModes  = []tgArmChoice{{"a", "", "Авто"}, {"r", "regular", "Обычный"}, {"u", "untar", "UNTAR"}}
)

func tgArmOption(choices []tgArmChoice, value string) tgArmChoice {
	for _, choice := range choices {
		if choice.value == value {
			return choice
		}
	}
	return tgArmChoice{}
}

// Stable references survive price/rank changes. Even with two refs, eight
// budget digits and a five-digit page the callback fits in 64 bytes.
func (q tgArmQuery) button(label string) tgButton {
	f := q.f
	flea := "0"
	if f.Flea {
		flea = "1"
	}
	data := fmt.Sprintf("arm:%d %d %s %s %s %s %s %s %d", f.Budget, f.Level, flea,
		tgArmOption(tgArmTasks, f.Task).code, tgArmOption(tgArmStyles, f.Style).code,
		tgArmOption(tgArmModes, f.Mode).code, tgRef(f.Map), q.target, q.page)
	return tgButton{Text: tgClip(label, 56), Data: data}
}

func tgArmLimits(f *armFilter, args []string) bool {
	if len(args) > 2 {
		return false
	}
	var err error
	if len(args) > 0 {
		f.Budget, err = strconv.Atoi(args[0])
		if err != nil || f.Budget < 0 || f.Budget > 10000000 {
			return false
		}
	}
	if len(args) == 2 {
		f.Level, err = strconv.Atoi(args[1])
		if err != nil || f.Level < 1 || f.Level > 4 {
			return false
		}
	}
	return true
}

func tgParseArsenal(data string, c Catalog) (tgArmQuery, bool) {
	var q tgArmQuery
	fields := strings.Fields(strings.TrimPrefix(data, "arm:"))
	if len(data) > 64 || len(fields) != 9 || !tgArmLimits(&q.f, fields[:2]) || (fields[2] != "0" && fields[2] != "1") {
		return q, false
	}
	q.f.Flea = fields[2] == "1"
	decode := func(code string, choices []tgArmChoice, field *string) bool {
		for _, choice := range choices {
			if choice.code == code {
				*field = choice.value
				return true
			}
		}
		return false
	}
	if !decode(fields[3], tgArmTasks, &q.f.Task) || !decode(fields[4], tgArmStyles, &q.f.Style) || !decode(fields[5], tgArmModes, &q.f.Mode) {
		return q, false
	}
	for _, m := range c.Maps {
		if tgRef(m.ID) == fields[6] {
			q.f.Map = m.ID
			break
		}
	}
	q.target = fields[7]
	if q.target != "list" && q.target != "maps" {
		if _, err := strconv.ParseUint(q.target, 16, 64); err != nil || len(q.target) != 16 {
			return q, false
		}
	}
	page, err := strconv.ParseUint(fields[8], 10, 16)
	q.page = int(page)
	return q, err == nil && q.f.Map != ""
}

func (b *tgBot) arsenalCommand(id string, s State, arg string) tgPanel {
	f := armFilter{Map: s.Raid.Map, Budget: 250000, Level: 2, Task: "quest", Style: "flex"}
	if !tgArmLimits(&f, strings.Fields(arg)) {
		return tgText("Пример: /arsenal 180000 2 — бюджет в рублях и уровень торговцев (1–4). Бюджет от 0 до 10 000 000 ₽, 0 — без лимита.")
	}
	return b.arsenalPanel(id, s, b.h.Catalog(), tgArmQuery{f: f, target: "list"})
}

func (b *tgBot) arsenalPanel(id string, s State, c Catalog, q tgArmQuery) tgPanel {
	h, ok := b.h.(tgArsenalHub)
	if !ok {
		return tgText("Арсенал недоступен.")
	}
	if q.target == "maps" {
		return tgArmMaps(s, c, q.f)
	}
	r, err := h.arsenal(id, q.f)
	if err != nil {
		p := tgText("Не удалось загрузить цены Арсенала. Попробуй ещё раз позже.")
		p.rows = append(p.rows, []tgButton{q.button("Повторить")})
		return p
	}
	return tgArmResults(s, c, r, q.target, q.page, b.portalURL())
}

func tgArmMark(label string, selected bool) string {
	if selected {
		return "✓ " + label
	}
	return label
}

func tgArmMaps(s State, c Catalog, f armFilter) tgPanel {
	p := tgText("Карта для подбора комплекта · карта отряда не изменится.")
	q := tgArmQuery{f: f, target: "list"}
	q.f.Map = s.Raid.Map
	p.rows = append(p.rows, []tgButton{q.button("Карта рейда: " + tgMapName(c, s.Raid.Map))})
	for i, m := range c.Maps {
		if i%2 == 0 {
			p.rows = append(p.rows, nil)
		}
		q.f.Map = m.ID
		last := len(p.rows) - 1
		p.rows[last] = append(p.rows[last], q.button(tgArmMark(m.Name, m.ID == f.Map)))
	}
	q.f.Map = f.Map
	p.rows = append(p.rows, []tgButton{q.button("К вариантам")})
	return p
}

func tgArmFilters(p *tgPanel, c Catalog, f armFilter, noFlea bool) {
	q := tgArmQuery{f: f, target: "list"}
	var levels, budgets []tgButton
	for ll := 1; ll <= 4; ll++ {
		q.f.Level = ll
		levels = append(levels, q.button(tgArmMark("LL"+strconv.Itoa(ll), ll == f.Level)))
	}
	q.f.Level = f.Level
	for _, budget := range []int{150000, 250000, 400000, 0} {
		label := "Без лимита"
		if budget != 0 {
			label = strconv.Itoa(budget/1000) + " тыс."
		}
		q.f.Budget = budget
		budgets = append(budgets, q.button(tgArmMark(label, budget == f.Budget)))
	}
	p.rows = append(p.rows, levels, budgets)
	q.f = f
	q.target = "maps"
	row := []tgButton{q.button("Карта: " + tgMapName(c, f.Map))}
	q.target = "list"
	if !noFlea {
		q.f.Flea = !f.Flea
		row = append(row, q.button(tgArmMark("Барахолка", f.Flea)))
		q.f.Flea = f.Flea
	}
	p.rows = append(p.rows, row)
	options := func(choices []tgArmChoice, field *string) {
		current := *field
		row := make([]tgButton, 0, len(choices))
		for _, choice := range choices {
			*field = choice.value
			row = append(row, q.button(tgArmMark(choice.label, choice.value == current)))
		}
		*field = current
		p.rows = append(p.rows, row)
	}
	options(tgArmTasks, &q.f.Task)
	options(tgArmStyles, &q.f.Style)
	options(tgArmModes, &q.f.Mode)
}

func tgArmRub(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s + " ₽"
}

func tgArmTitle(g *armGun) string {
	name := tgClip(g.Title, 95)
	switch g.Tier {
	case "budget":
		return name + " · Бюджет"
	case "balanced":
		return name + " · Баланс"
	case "meta":
		return name + " · Мета"
	}
	return name
}

func tgArmResults(s State, c Catalog, r armResult, target string, page int, origin string) tgPanel {
	f := r.Filter
	budget := "без лимита"
	if f.Budget != 0 {
		budget = "до " + tgArmRub(f.Budget)
	}
	flea := "без барахолки"
	if r.NoFlea {
		flea = "барахолка заблокирована"
	} else if f.Flea {
		flea = "с барахолкой"
	}
	p := tgText(fmt.Sprintf("Арсенал · %s · LL%d · %s\nЦены: %s · %s", tgMapName(c, f.Map), f.Level, budget, tgArmOption(tgArmModes, r.Mode).label, flea))
	if !r.Updated.IsZero() {
		p.text += "\ntarkov.dev · " + r.Updated.UTC().Format("02.01.2006 15:04 UTC")
		if r.Patch != "" {
			p.text += " · " + r.Patch
		}
	}
	if r.Notice != "" {
		p.text += "\n" + tgClip(r.Notice, 240)
	}
	gunID := ""
	if target != "list" {
		for i := range r.Kits {
			k := &r.Kits[i]
			if tgRef(k.Gun.ID) == target {
				gunID = k.Gun.ID
				tgArmShopping(&p, k, tgArmQuery{f: f, target: target, page: page})
				break
			}
		}
		if gunID == "" {
			p.text += "\nЭтот комплект больше не входит в подборку. Вот актуальные варианты."
		}
	}
	if gunID == "" {
		if len(r.Kits) == 0 {
			p.text += "\n\nПолного комплекта нет. Попробуй увеличить бюджет или изменить фильтры."
		}
		for i := range min(3, len(r.Kits)) {
			k := &r.Kits[i]
			p.text += fmt.Sprintf("\n\n%d. %s · %s\n%s", i+1, tgArmTitle(&k.Gun), tgArmRub(k.Total), tgClip(k.Reason, 230))
			q := tgArmQuery{f: f, target: tgRef(k.Gun.ID)}
			p.rows = append(p.rows, []tgButton{q.button(fmt.Sprintf("%d · Список покупок — %s", i+1, k.Gun.Title))})
		}
		tgArmFilters(&p, c, f, r.NoFlea)
	}
	if origin != "" {
		link := armShareURL(origin, f, gunID)
		if gunID == "" && link != "" {
			p.rows = append(p.rows, []tgButton{{Text: "Каталог сборок", URL: link + "&view=guns"}})
		}
		p.rows = append(p.rows, []tgButton{
			{Text: "Открыть в Штабе", URL: link},
			{Text: "Поделиться", URL: "https://t.me/share/url?url=" + url.QueryEscape(link)},
		})
	}
	if gunID == "" {
		p.home(s)
	}
	return p
}

func tgArmPurchase(l *armLine) string {
	vendor := tgClip(l.Vendor, 32)
	if l.Level > 0 {
		vendor += " LL" + strconv.Itoa(l.Level)
	}
	price := tgArmRub(l.Unit * l.Count)
	if l.Currency == "EUR" || l.Currency == "USD" {
		price = fmt.Sprintf("%d %s (%s)", l.Price*l.Count, l.Currency, price)
	}
	name := tgClip(l.Name, 90)
	if l.Count > 1 {
		name += " × " + strconv.Itoa(l.Count)
	}
	return name + " · " + vendor + " · " + price
}

func tgArmShopping(p *tgPanel, k *armKit, q tgArmQuery) {
	p.text += fmt.Sprintf("\n\nПокупки: %s\nИтого без замен: %s\n", tgArmTitle(&k.Gun), tgArmRub(k.Total))
	var purchases strings.Builder
	for _, name := range k.Gun.Remove {
		fmt.Fprintf(&purchases, "Снять: %s\n", tgClip(name, 95))
	}
	for _, lines := range [][]armLine{k.Gun.Lines, k.Gear} {
		for i := range lines {
			l := &lines[i]
			fmt.Fprintf(&purchases, "%s: %s\n", tgClip(l.Slot, 40), tgArmPurchase(l))
			for j := range l.Alternatives {
				fmt.Fprintf(&purchases, "  Замена для «%s»: %s\n", tgClip(l.Name, 55), tgArmPurchase(&l.Alternatives[j]))
			}
		}
	}
	// Never let Telegram's final 4096-unit clip hide purchases or split a price.
	body := purchases.String()
	var pages []string
	for len(body) > 0 {
		part := tgClip(body, 3400)
		if part != body {
			part = body[:strings.LastIndexByte(part, '\n')+1]
		}
		pages = append(pages, part)
		body = body[len(part):]
	}
	if len(pages) > 0 {
		page := min(q.page, len(pages)-1)
		p.text += pages[page]
		if len(pages) > 1 {
			p.text += fmt.Sprintf("\nСтраница %d из %d", page+1, len(pages))
			var nav []tgButton
			if page > 0 {
				q.page = page - 1
				nav = append(nav, q.button("Назад"))
			}
			if page+1 < len(pages) {
				q.page = page + 1
				nav = append(nav, q.button("Дальше"))
			}
			p.rows = append(p.rows, nav)
		}
	}
	q.target, q.page = "list", 0
	p.rows = append(p.rows, []tgButton{q.button("К вариантам и фильтрам")})
}
