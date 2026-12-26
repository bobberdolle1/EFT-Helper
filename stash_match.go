package main

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type stashReport struct {
	Mode      string       `json:"mode"`
	Items     []*stashItem `json:"items"`
	Review    []string     `json:"review,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
	Hideout   bool         `json:"hideout"`
	Builders  bool         `json:"builders,omitempty"`
}

type stashItem struct {
	Title   string        `json:"title"`
	Label   string        `json:"label"`
	Reasons []stashReason `json:"reasons,omitempty"`
}

type stashReason struct {
	Kind   string `json:"kind"`             // list, quest, later, hideout
	Player string `json:"player,omitempty"` // empty for my own requirements
	Title  string `json:"title"`
	Amount string `json:"amount,omitempty"`
	FIR    bool   `json:"fir,omitempty"`
}

// OCR may switch alphabets within a single label. Apply the same visual fold
// on both sides; do not guess digits, stems or substrings of model numbers.
func stashFold(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case 'а':
			return 'a'
		case 'в':
			return 'b'
		case 'е':
			return 'e'
		case 'к':
			return 'k'
		case 'м':
			return 'm'
		case 'н':
			return 'h'
		case 'о':
			return 'o'
		case 'р':
			return 'p'
		case 'с':
			return 'c'
		case 'т':
			return 't'
		case 'х':
			return 'x'
		case 'у':
			return 'y'
		}
		return r
	}, s)
}

// catalogEntry.Names contains one catalogKey per RU/EN name and abbreviation.
// A nil entry is deliberately ambiguous, even if only one variant is needed.
type stashNames map[string]*catalogEntry

func stashIndex(snap *catalogSnapshot) stashNames {
	names := make(stashNames, len(snap.rows)*3)
	for i := range snap.rows {
		r := &snap.rows[i]
		if r.ItemID == "" {
			continue
		}
		for key := range strings.SplitSeq(r.Names, "\n") {
			if key == "" {
				continue
			}
			fold := stashFold(key)
			if prev, ok := names[fold]; ok && prev != r {
				names[fold] = nil
			} else {
				names[fold] = r
			}
		}
	}
	return names
}

// Only resolve free-form personal list synonyms when the whole alias group
// points to one catalog item. Never use slang to guess text in a screenshot.
func (names stashNames) resolve(name string) *catalogEntry {
	key := catalogKey(name)
	if item, ok := names[stashFold(key)]; ok {
		return item
	}
	for _, group := range needAliasGroups {
		if !slices.Contains(group, key) {
			continue
		}
		var match *catalogEntry
		for _, alias := range group {
			if r, ok := names[stashFold(alias)]; ok {
				if r == nil || match != nil && r != match {
					return nil
				}
				match = r
			}
		}
		return match
	}
	return nil
}

// Read Tesseract TSV word boxes. Split neighbouring cells on horizontal gaps;
// require a whole label, so "flash drive" cannot match part of a longer name.
func stashLabels(tsv string, visit func(string, float64)) {
	var words [6]string
	var count, right, height int
	conf := 100.0
	flush := func() {
		if count > 0 && count <= len(words) {
			visit(strings.Join(words[:count], " "), conf)
		}
		count, conf = 0, 100
	}
	for line := range strings.SplitSeq(tsv, "\n") {
		if !strings.HasPrefix(line, "5\t") {
			flush()
			continue
		}
		cols := strings.SplitN(strings.TrimSuffix(line, "\r"), "\t", 12)
		if len(cols) != 12 || len(cols[11]) > 128 {
			flush()
			continue
		}
		x, ex := strconv.Atoi(cols[6])
		w, ew := strconv.Atoi(cols[8])
		h, eh := strconv.Atoi(cols[9])
		c, ec := strconv.ParseFloat(cols[10], 64)
		if ex != nil || ew != nil || eh != nil || ec != nil || !(c >= 0 && c <= 100) || w <= 0 || h <= 0 {
			flush()
			continue
		}
		if count != 0 && (x < right-h || x-right > max(h, height)) {
			flush()
		}
		if count < len(words) {
			words[count] = cols[11]
		}
		count++
		right, height, conf = x+w, h, min(conf, c)
	}
	flush()
}

func (out *stashReport) recognize(tsv string, names stashNames) map[*catalogEntry]*stashItem {
	hits := make(map[*catalogEntry]*stashItem)
	stashLabels(tsv, func(label string, conf float64) {
		label = strings.TrimFunc(label, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		key := stashFold(catalogKey(label))
		r, ok := names[key]
		n := utf8.RuneCountInString(key)
		if !ok || n < 3 || conf < 25 || strings.IndexFunc(key, unicode.IsLetter) < 0 {
			return
		}
		if hits[r] != nil {
			return
		}
		if r == nil || conf < 50 || n == 3 && conf < 85 || n == 4 && conf < 65 {
			if !slices.Contains(out.Review, label) {
				if len(out.Review) < 24 {
					out.Review = append(out.Review, label)
				} else {
					out.Truncated = true
				}
			}
			return
		}
		if len(out.Items) >= 192 {
			out.Truncated = true
			return
		}
		item := &stashItem{Title: r.Title, Label: label}
		hits[r] = item
		out.Items = append(out.Items, item)
		out.Review = slices.DeleteFunc(out.Review, func(s string) bool { return names[stashFold(catalogKey(s))] == r })
	})
	return hits
}

func stashMatch(tsv string, snap *catalogSnapshot, players []Player, guides []Guide, id string) stashReport {
	out := stashReport{Mode: "Обычный PvP", Items: []*stashItem{}}
	if snap.Season.ID != "" {
		out.Mode = snap.Season.label()
	}
	names := stashIndex(snap)
	hits := out.recognize(tsv, names)
	if len(hits) == 0 {
		return out
	}
	seen := make(map[string]*stashItem, len(hits))
	for r, item := range hits {
		seen[r.ItemID] = item
	}
	find := func(itemID, name string) *stashItem {
		if itemID != "" {
			return seen[itemID]
		}
		return hits[names.resolve(name)]
	}
	var done []string
	open := make(map[string][]string)
	for i := range players {
		p := &players[i]
		who := p.Name
		if p.ID == id {
			who, done = "", p.Done
			out.Builders = slices.Contains(p.Modifiers, "refs-builders")
		}
		for _, task := range p.Tasks {
			if !slices.Contains(p.Done, task) {
				open[task] = append(open[task], who)
			}
		}
		for _, need := range p.Needs {
			if item := find(need.ItemID, need.Item); item != nil && need.Count > 0 {
				amount := "×" + strconv.Itoa(need.Count)
				if need.Found > 0 {
					amount += " · из них в рейде: " + strconv.Itoa(need.Found)
				}
				title := "Список"
				if item.Title != need.Item {
					title += " · " + need.Item
				}
				item.Reasons = append(item.Reasons, stashReason{Kind: "list", Player: who, Title: title, Amount: amount, FIR: need.FIR})
			}
		}
	}
	stashQuests(hits, guides, open, done, find)
	out.hideout(snap, hits, names)
	return out
}

func stashQuests(hits map[*catalogEntry]*stashItem, guides []Guide, open map[string][]string, done []string, find func(string, string) *stashItem) {
	// Alternative hand-ins are stored on each eligible item, not as an ID in
	// GuideNeed. Match the exact task title, never the translated category.
	type variant struct {
		item   *stashItem
		amount string
		fir    bool
	}
	variants := make(map[string][]variant)
	for r, item := range hits {
		for line := range strings.SplitSeq(r.Text, "\n") {
			if suffix, ok := strings.CutPrefix(line, "Сдать (вариант): «"); ok {
				if title, amount, ok := strings.Cut(suffix, "» ×"); ok {
					amount, fir := strings.CutSuffix(amount, " (FIR)")
					variants[title] = append(variants[title], variant{item, "×" + amount, fir})
				}
			}
		}
	}
	for i := range guides {
		g := &guides[i]
		if g.Kind != "quest" {
			continue
		}
		active := open[g.ID]
		later := !slices.Contains(active, "") && !slices.Contains(done, g.ID)
		if !later && len(active) == 0 {
			continue
		}
		add := func(item *stashItem, amount string, fir bool) {
			for _, who := range active {
				item.Reasons = append(item.Reasons, stashReason{Kind: "quest", Player: who, Title: g.Title, Amount: amount, FIR: fir})
			}
			if later {
				item.Reasons = append(item.Reasons, stashReason{Kind: "later", Title: g.Title, Amount: amount, FIR: fir})
			}
		}
		for _, need := range g.Needs {
			if item := find(need.ItemID, need.Item); item != nil && need.Count > 0 {
				add(item, "×"+strconv.Itoa(need.Count), need.FIR)
			}
		}
		for _, key := range g.Keys {
			if item := find("", key); item != nil {
				add(item, "ключ", false)
			}
		}
		for _, v := range variants[g.Title] {
			add(v.item, v.amount+" · вариант", v.fir)
		}
	}
}

// The persisted economy catalog stores station requirements as an exact
// item title followed by a multiplier, then optional tool/FIR restrictions.
func (out *stashReport) hideout(snap *catalogSnapshot, hits map[*catalogEntry]*stashItem, names stashNames) {
	for i := range snap.rows {
		r := &snap.rows[i]
		list, ok := strings.CutPrefix(r.Text, "Убежище: ")
		if !ok || r.URL != catalogHelp+"hideout-areas" {
			continue
		}
		out.Hideout = true
		if out.Builders && !strings.Contains(r.Names, "\nstash\n") && !strings.Contains(r.Names, "\nсхрон\n") {
			continue
		}
		for part := range strings.SplitSeq(list, "; ") {
			sep := strings.LastIndex(part, " ×")
			if sep <= 0 {
				continue
			}
			title := part[:sep]
			entry := names[stashFold(catalogKey(title))]
			if entry == nil || entry.Title != title {
				continue
			}
			if item := hits[entry]; item != nil {
				amount := part[sep+1:]
				item.Reasons = append(item.Reasons, stashReason{Kind: "hideout", Title: r.Title,
					Amount: strings.Replace(amount, " (FIR)", "", 1), FIR: strings.Contains(amount, " (FIR)")})
			}
		}
	}
}
