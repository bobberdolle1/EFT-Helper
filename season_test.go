package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSeasonRolloverAndCache(t *testing.T) {
	s, lead, _ := squad(t)
	now := time.Now().UTC()

	// Season 1 (by ID or by "Kord Breach" name) must never activate as Season 2.
	s1ByName := catalogSeason{ID: "old-season", Name: "Kord Breach", Start: now.Add(-time.Hour).UnixMilli(), End: now.Add(time.Hour).UnixMilli()}
	if s1ByName.active(now) {
		t.Fatal("Season 1 Kord Breach wrongly marked active")
	}
	s1ByID := catalogSeason{ID: season1ID, Name: "UNTAR Control", Start: now.Add(-time.Hour).UnixMilli(), End: 0}
	if s1ByID.active(now) {
		t.Fatal("Season 1 ObjectID wrongly marked active")
	}

	// Localized RU name + End == 0 (when BSG hasn't published an end date) MUST activate!
	ruSeasonNoEnd := catalogSeason{ID: "season-two-ru", Name: "Контроль UNTAR", NameEn: "UNTAR Control", Start: now.Add(-time.Hour).UnixMilli(), End: 0}
	if !ruSeasonNoEnd.active(now) {
		t.Fatal("localized RU season with End == 0 not detected as active")
	}
	if ruSeasonNoEnd.active(now.Add(-2 * time.Hour)) {
		t.Fatal("season active before start time")
	}

	// Season with explicit End boundary respects Start <= now < End.
	season := catalogSeason{ID: "season-two", Name: "UNTAR Control", Start: now.Add(-12 * time.Hour).UnixMilli(), End: now.Add(time.Hour).UnixMilli()}
	if !season.active(now) || season.active(now.Add(time.Hour)) {
		t.Fatal("invalid season boundary")
	}

	// Pre-season price (older than season.Start) MUST stay hidden;
	// 10h-old post-season price (within 24h TTL) MUST show with age label (fixes 6h cutoff!).
	rows := []catalogEntry{
		{
			Hit:     Hit{Title: "Проверка условий", URL: catalogWiki + "Check"},
			QuestID: "check",
			MapID:   "56f40101d2720b2a4d8b45d6",
			Names:   catalogNames("Проверка условий", "Check"),
			Prices:  "150 EUR",
			Updated: now.Add(-14 * time.Hour).Unix(), // older than season.Start (-12h)
		},
		{
			Hit:         Hit{Title: "Аптечка Salewa", URL: "https://tarkov.dev/item/salewa"},
			ItemID:      "salewa-id",
			Names:       catalogNames("Аптечка Salewa", "Salewa first aid kit"),
			Prices:      "Терапевт ЛЛ1 — 18000 RUB",
			FleaLow:     220,
			FleaAvg:     250,
			FleaScanned: now.Add(-time.Hour).Unix(),
			Updated:     now.Add(-10 * time.Hour).Unix(), // > 6h old, but within 24h TTL and >= season.Start
		},
	}
	snap := &catalogSnapshot{catalogHeader: catalogHeader{Season: season, Fetched: now, Count: len(rows)}, rows: rows}
	if err := s.idx.save(snap); err != nil {
		t.Fatal(err)
	}
	s.idx = loadIndex(s.dir)
	s.loadTasks()

	hits := s.idx.Search("check")
	if len(hits) != 1 || !strings.Contains(hits[0].Text, "UNTAR") || strings.Contains(hits[0].Text, "EUR") {
		t.Fatalf("expected UNTAR hit without pre-season price, got %+v", hits)
	}

	salewaHits := s.idx.Search("салева")
	if len(salewaHits) != 1 || !strings.Contains(salewaHits[0].Text, "18000 RUB") || !strings.Contains(salewaHits[0].Text, "10ч назад") ||
		!strings.Contains(salewaHits[0].Text, "220 RUB") || !strings.Contains(salewaHits[0].Text, "1ч назад") {
		t.Fatalf("expected independent trader and market ages and RUB flea estimate, got %+v", salewaHits)
	}

	evidence := s.evidence("Подскажи, у кого можно купить салеву и сколько она сейчас стоит?")
	if len(evidence) == 0 || !strings.Contains(evidence[0].Text, "18000 RUB") {
		t.Fatalf("item alias and price lost in natural-language question: %+v", evidence)
	}
	move(t, s, lead, Action{Kind: "join", On: true})
	v := move(t, s, lead, Action{Kind: "task", Value: "eft:check", On: true})
	if !strings.Contains(v.Plan[0], "Таможня") {
		t.Fatal(v.Plan)
	}
	s.idx.current.Store(nil)
	s.loadTasks()
	v = move(t, s, lead, Action{Kind: "task", Value: "eft:check", On: false})
	if len(player(v, lead).Tasks) != 0 || len(s.idx.Search("check")) != 0 {
		t.Fatal("stale task cannot be removed")
	}
}

func TestCatalogAliasBoundaryNoFalsePositives(t *testing.T) {
	// Token-level normalization must NOT corrupt "лампа", "компас", "комплект" into containing "mp"!
	for _, word := range []string{"лампа", "Лампа накаливания", "компас", "комплект", "Комплект инструментов"} {
		k := catalogKey(word)
		if strings.Contains(k, "mp") {
			t.Fatalf("catalogKey(%q) = %q wrongly contains 'mp'", word, k)
		}
	}
	// Whole-word / model-prefix aliases MUST still normalize cleanly.
	cases := map[string]string{
		"МП-133":  "mp133",
		"мр133":   "mp133",
		"мп":      "mp",
		"мр":      "mp",
		"МП-5":    "mp5",
		"М4А1":    "m4a1",
		"5,45х39": "545x39",
		"5.45×39": "545x39",
		"Салева":  "salewa",
		"АКС-74У": "aks74u",
		"хлеб":    "хлеб",
	}
	for in, want := range cases {
		if got := catalogKey(in); got != want {
			t.Errorf("catalogKey(%q) = %q, want %q", in, got, want)
		}
	}

	idx := loadIndex(t.TempDir())
	now := time.Now().UTC()
	idx.current.Store(&catalogSnapshot{
		catalogHeader: catalogHeader{Fetched: now, Count: 5},
		rows: []catalogEntry{
			{Hit: Hit{Title: "Лампа накаливания", URL: "https://tarkov.dev/item/light-bulb"}, ItemID: "1", Names: catalogNames("Лампа накаливания", "Light bulb")},
			{Hit: Hit{Title: "Компас", URL: "https://tarkov.dev/item/compass"}, ItemID: "2", Names: catalogNames("Компас", "Compass")},
			{Hit: Hit{Title: "Комплект инструментов", URL: "https://tarkov.dev/item/toolset"}, ItemID: "3", Names: catalogNames("Комплект инструментов", "Toolset")},
			{Hit: Hit{Title: "Дробовик MP-133 12к", URL: "https://tarkov.dev/item/mp-133"}, ItemID: "4", Names: catalogNames("Дробовик MP-133 12к", "MP-133 12ga", "MP-133")},
			{Hit: Hit{Title: "HK MP5 9x19", URL: "https://tarkov.dev/item/mp5"}, ItemID: "5", Names: catalogNames("HK MP5 9x19")},
		},
	})

	for _, q := range []string{"mp", "мп"} {
		hits := idx.Search(q)
		for _, h := range hits {
			if h.Title == "Лампа накаливания" || h.Title == "Компас" || h.Title == "Комплект инструментов" {
				t.Fatalf("Search(%q) falsely matched %q", q, h.Title)
			}
		}
		if len(hits) != 2 {
			t.Fatalf("Search(%q) expected 2 MP weapon hits, got %+v", q, hits)
		}
	}
	if hits := idx.Search("мр133"); len(hits) != 1 || !strings.Contains(hits[0].Title, "MP-133") {
		t.Fatalf("Search('мр133') failed: %+v", hits)
	}
}

func TestEndOfTheLineLocationAndAllMapMetadata(t *testing.T) {
	locs := locations()
	if len(locs) != 12 {
		t.Fatalf("expected 12 locations, got %d", len(locs))
	}
	cat := Catalog{Maps: locs}
	eotl := cat.location("end-of-the-line")
	if eotl == nil {
		t.Fatal("missing 12th map end-of-the-line")
	}
	if eotl.Name != "Конец пути" || eotl.Bounds != nil || len(eotl.Exits) != 0 {
		t.Fatalf("unverified map calibration or extracts: %+v", eotl)
	}
	for _, alias := range []string{"eotl", "end_of_the_line", "конечная", "metro", "depot", "end-of-the-line", "End_of_line", "Конец пути"} {
		if got := resolveMapAlias(cat, alias); got != "end-of-the-line" {
			t.Errorf("resolveMapAlias(%q) = %q, want end-of-the-line", alias, got)
		}
		if got := normalizeCatalogMap(alias); got != "end-of-the-line" {
			t.Errorf("normalizeCatalogMap(%q) = %q, want end-of-the-line", alias, got)
		}
	}
	for _, loc := range locs {
		if loc.ID == "end-of-the-line" {
			continue
		}
		if loc.Bounds == nil {
			t.Errorf("map %s missing Bounds", loc.ID)
		}
		if len(loc.Floors) == 0 {
			t.Errorf("map %s missing Floors", loc.ID)
		}
		for _, ex := range loc.Exits {
			if ex.HasPos && (!validCoord(ex.X) || !validCoord(ex.Y)) {
				t.Errorf("map %s exit %q missing valid coords: %+v", loc.ID, ex.Name, ex)
			}
		}
	}
}

func makeMockTarkovAPI(t *testing.T, opts struct {
	seasonStart  int64
	seasonEnd    int64
	seasonNameRu string
	seasonNameEn string
	etagVer      *atomic.Int32
	failAll      *atomic.Bool
	corruptExtra bool
	itemUpdated  string
}) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, r *http.Request, etag string, oldLastMod bool, body string) {
		if opts.failAll != nil && opts.failAll.Load() {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if oldLastMod {
			// Deliberately old Last-Modified (2024) to verify we NEVER abort sync on unchanged translation files!
			w.Header().Set("Last-Modified", "Mon, 01 Jan 2024 00:00:00 GMT")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}

	verTag := func(prefix string) string {
		v := int32(1)
		if opts.etagVer != nil {
			v = opts.etagVer.Load()
		}
		return fmt.Sprintf(`"%s-v%d"`, prefix, v)
	}

	mux.HandleFunc("/pvp-season/season", func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf(`{"data":{
			"id":"season-2-untar-live",
			"name":"season-2-untar-live name",
			"start":%d,
			"end":%d,
			"perks":{
				"common":[{"id":"c1","name":"c1 name","description":"c1 desc","points":null,"exclusiveToPerks":[]}],
				"personal":[
					{"id":"perk-pouch","name":"perk-pouch name","description":"perk-pouch desc","points":-2,"exclusiveToPerks":["perk-broken"]},
					{"id":"perk-broken","name":"perk-broken name","description":"perk-broken desc","points":6,"exclusiveToPerks":["perk-pouch"]},
					{"id":"perk-noflea","name":"perk-noflea name","description":"perk-noflea desc","points":8,"exclusiveToPerks":[]}
				]
			}
		}}`, opts.seasonStart, opts.seasonEnd)
		writeJSON(w, r, verTag("season"), false, body)
	})
	mux.HandleFunc("/pvp-season/season_ru", func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf(`{"data":{
			"season-2-untar-live name":%q,
			"perk-pouch name":"Улучшенный подсумок (Live)",
			"perk-pouch desc":"Сохраняет FIR в подсумке при смерти",
			"perk-broken name":"Сломанный подсумок (Live)",
			"perk-broken desc":"Только ключи и деньги",
			"perk-noflea name":"Без барахолки (Live)",
			"perk-noflea desc":"Запрет Peace Market"
		}}`, opts.seasonNameRu)
		writeJSON(w, r, "", true, body)
	})
	mux.HandleFunc("/pvp-season/season_en", func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf(`{"data":{
			"season-2-untar-live name":%q,
			"perk-pouch name":"Enhanced Secure Container",
			"perk-pouch desc":"Keeps FIR on death",
			"perk-broken name":"Broken Secure Container",
			"perk-broken desc":"Restricted pouch",
			"perk-noflea name":"No Flea Market",
			"perk-noflea desc":"No flea"
		}}`, opts.seasonNameEn)
		writeJSON(w, r, "", true, body)
	})

	// Deliberately omit Last-Modified on traders_ru and put old Last-Modified on hideout_ru.
	mux.HandleFunc("/pvp-season/traders_ru", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", false, `{"data":{"trader-mech Nickname":"Механик","trader-pk Nickname":"Миротворец"}}`)
	})
	mux.HandleFunc("/pvp-season/traders_en", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{"trader-mech Nickname":"Mechanic","trader-pk Nickname":"Peacekeeper"}}`)
	})
	mux.HandleFunc("/pvp-season/items_ru", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{
			"item-mp5 Name":"ПП HK MP5 9x19",
			"item-mp5 ShortName":"MP5",
			"item-key Name":"Ключ от депо Конечной",
			"item-key ShortName":"Ключ депо",
			"item-med1 Name":"Аптечка АИ-2",
			"item-med2 Name":"Бинт стерильный",
			"item-ssd Name":"Накопитель SSD",
			"item-moonshine Name":"Самогон Fierce Hatchling"
		}}`)
	})
	mux.HandleFunc("/pvp-season/items_en", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{
			"item-mp5 Name":"HK MP5 9x19",
			"item-mp5 ShortName":"MP5",
			"item-key Name":"End of the Line Depot Key",
			"item-key ShortName":"Depot Key",
			"item-med1 Name":"AI-2 medkit",
			"item-med2 Name":"Aseptic bandage",
			"item-ssd Name":"SSD drive",
			"item-moonshine Name":"Bottle of Fierce Hatchling moonshine",
			"item-enonly Name":"UNTAR Radio Beacon"
		}}`)
	})
	mux.HandleFunc("/pvp-season/items", func(w http.ResponseWriter, r *http.Request) {
		upd := opts.itemUpdated
		if upd == "" {
			upd = time.Now().UTC().Format(time.RFC3339)
		}
		v := int32(1)
		if opts.etagVer != nil {
			v = opts.etagVer.Load()
		}
		ssdBase := 80000 + int(v-1)*1000
		corruptChunk := ""
		if opts.corruptExtra {
			// Malformed item (width is string instead of int) + EN-only item missing link!
			corruptChunk = `
				"item-corrupt":{"id":"item-corrupt","name":"bad","width":"not-an-int"},
				"item-enonly":{"id":"item-enonly","name":"item-enonly Name","normalizedName":"untar-radio-beacon","link":"","wikiLink":"","updated":"` + upd + `","width":1,"height":1,"basePrice":95000,"types":[]},
			`
		}
		body := fmt.Sprintf(`{"data":{"items":{
			%s
			"item-mp5":{"id":"item-mp5","name":"item-mp5 Name","shortName":"item-mp5 ShortName","normalizedName":"hk-mp5","link":"https://tarkov.dev/item/hk-mp5","updated":%q,"width":3,"height":2,"basePrice":12132,"avg24hPrice":45000,"lastLowPrice":41000,"lastScan":"2020-12-07T12:00:00Z","types":["gun"],"buyFromTrader":[{"trader":"trader-pk","currency":"EUR","price":380,"minTraderLevel":1}]},
			"item-ssd":{"id":"item-ssd","name":"item-ssd Name","basePrice":%d,"types":["barter"],"lastLowPrice":44998,"lastScan":%q},
			"item-key":{"id":"item-key","name":"item-key Name","shortName":"item-key ShortName","normalizedName":"depot-key","link":"https://tarkov.dev/item/depot-key","updated":%q,"width":1,"height":1,"basePrice":15000,"types":["keys"]},
			"item-med1":{"id":"item-med1","name":"item-med1 Name","normalizedName":"ai-2","link":"https://tarkov.dev/item/ai-2","updated":%q,"width":1,"height":1,"basePrice":3500,"types":["meds"]},
			"item-med2":{"id":"item-med2","name":"item-med2 Name","normalizedName":"bandage","link":"https://tarkov.dev/item/bandage","updated":%q,"width":1,"height":1,"basePrice":1200,"types":["meds"]},
			"item-moonshine":{"id":"item-moonshine","name":"item-moonshine Name","normalizedName":"moonshine","link":"https://tarkov.dev/item/moonshine","updated":%q,"width":1,"height":2,"basePrice":210000,"avg24hPrice":1950,"lastLowPrice":1800,"types":["provisions"]}
		}}}`, corruptChunk, upd, ssdBase, upd, upd, upd, upd, upd)
		writeJSON(w, r, verTag("items"), false, body)
	})
	mux.HandleFunc("/pvp-season/maps_ru", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{"69ff00000000000000000012 name":"Конечная","ex_eotl_un":"Терминал ООН","ex_eotl_new":"Служебный люк","outside":"Пункт МЧС","tutorial":"Пункт МЧС"}}`)
	})
	mux.HandleFunc("/pvp-season/maps_en", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{"69ff00000000000000000012 name":"End of the Line","ex_eotl_un":"UN Terminal","ex_eotl_new":"Service Hatch"}}`)
	})
	mux.HandleFunc("/pvp-season/maps", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", false, `{"data":{"maps":{
			"68236e8153654e8c1200798a":{"normalizedName":"ground-zero-tutorial","nameId":"Sandbox_start",
				"extracts":[{"name":"tutorial","faction":"pmc","position":{"x":5,"z":10}}]},
			"653e6760052c01c1c805532f":{"normalizedName":"ground-zero","nameId":"Sandbox",
				"extracts":[{"name":"outside","faction":"pmc","position":{"x":-527.87,"z":288.23}}]},
			"69ff00000000000000000012":{
				"id":"69ff00000000000000000012",
				"name":"69ff00000000000000000012 name",
				"normalizedName":"end-of-the-line",
				"nameId":"EndOfTheLine",
				"scenePath":"maps/end_of_the_line_preset.bundle",
				"extracts":[
					{"id":"e1","name":"ex_eotl_un","faction":"pmc","position":{"x":-280,"y":1,"z":-80}},
					{"id":"e2","name":"ex_eotl_new","faction":"pmc","position":{"x":120,"y":0,"z":200}}
				]
			}
		}}}`)
	})
	mux.HandleFunc("/pvp-season/tasks_ru", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{
			"task-gs1 name":"Оружейник. Часть 1",
			"task-branch name":"Вторая попытка",
			"obj-plant":"Заложить аптечку",
			"obj-mark":"Пометить груз",
			"obj-money":"Передать рубли",
			"obj-gs1":"Собрать обновлённый UNTAR MP-133 (эрго >50)",
			"task-eotl1 name":"Разведка депо",
			"obj-eotl-give":"Сдать HK MP5",
			"obj-eotl-multi":"Сдать 3 любых медикамента"
		}}`)
	})
	mux.HandleFunc("/pvp-season/tasks_en", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{
			"task-gs1 name":"Gunsmith - Part 1",
			"obj-gs1":"Modify an MP-133",
			"task-eotl1 name":"Depot Recon",
			"obj-eotl-give":"Hand over HK MP5",
			"obj-eotl-multi":"Hand over 3 medical items",
			"obj-eotl-enonly":"Locate the UNTAR terminal switch"
		}}`)
	})
	mux.HandleFunc("/pvp-season/tasks", func(w http.ResponseWriter, r *http.Request) {
		corruptTask := ""
		if opts.corruptExtra {
			corruptTask = `"task-corrupt":{"id":"task-corrupt","minPlayerLevel":"bad-type"},`
		}
		body := fmt.Sprintf(`{"data":{"tasks":{
			%s
			"task-branch":{
				"name":"task-branch name","factionName":"BEAR",
				"taskRequirements":[{"task":"task-gs1","status":["failed"]}],
				"objectives":[
					{"type":"findItem","items":["item-med1"],"foundInRaid":true,"count":2},
					{"type":"giveItem","items":["item-med1"],"foundInRaid":true,"count":2},
					{"type":"plantItem","items":["item-med1"],"count":1,"description":"obj-plant"},
					{"type":"mark","markerItem":"item-med2","count":1,"description":"obj-mark","maps":["653e6760052c01c1c805532f"]},
					{"type":"mark","markerItem":"item-med2","count":1,"description":"obj-mark","maps":["65b8d6f5cdde2479cb2a3125"]},
					{"type":"giveItem","items":["item-key"],"count":1000000,"description":"obj-money"},
					{"type":"visit","optional":true,"requiredKeys":[["item-key"]],"maps":["56f40101d2720b2a4d8b45d6"]}
				]
			},
			"task-gs1":{
				"id":"task-gs1",
				"name":"task-gs1 name",
				"normalizedName":"gunsmith-part-1",
				"trader":"trader-mech",
				"wikiLink":"https://escapefromtarkov.fandom.com/wiki/Gunsmith_-_Part_1",
				"minPlayerLevel":2,
				"objectives":[{"id":"o1","description":"obj-gs1","type":"buildWeapon","count":1,"buildAttributes":{"ergonomics":{"value":50,"compareMethod":">"}}}]
			},
			"task-eotl1":{
				"id":"task-eotl1",
				"name":"task-eotl1 name",
				"normalizedName":"depot-recon",
				"trader":"trader-pk",
				"wikiLink":"https://tarkov.dev/task/depot-recon",
				"map":"69ff00000000000000000012",
				"minPlayerLevel":10,
				"taskRequirements":[{"task":"task-gs1","status":["complete"]}],
				"neededKeys":[{"map":"69ff00000000000000000012","keys":["item-key"]}],
				"objectives":[
					{"id":"o2","description":"obj-eotl-give","type":"giveItem","count":2,"foundInRaid":true,"items":["item-mp5"]},
					{"id":"o3","description":"obj-eotl-multi","type":"findItem","count":3,"foundInRaid":true,"items":["item-med1","item-med2"]},
					{"id":"o4","description":"obj-eotl-enonly","type":"visit","count":1}
				]
			}
		}}}`, corruptTask)
		writeJSON(w, r, verTag("tasks"), false, body)
	})
	mux.HandleFunc("/pvp-season/hideout_ru", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{"st-bench name":"Верстак"}}`)
	})
	mux.HandleFunc("/pvp-season/hideout_en", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", true, `{"data":{"st-bench name":"Workbench"}}`)
	})
	mux.HandleFunc("/pvp-season/hideout", func(w http.ResponseWriter, r *http.Request) {
		// Include an unknown station requirement + unknown trader requirement to verify NO dangling ";  ур. 2" or "; "!
		writeJSON(w, r, "", true, `{"data":{
			"st-bench":{
				"Name":"st-bench name",
				"NormalizedName":"workbench",
				"Levels":[{
					"Level":1,
					"ItemRequirements":[{"Item":"item-med1","Count":1}],
					"StationLevelRequirements":[{"Station":"missing-station","Level":2}],
					"TraderRequirements":[{"Trader":"missing-trader","Value":2}]
				}]
			}
		}}`)
	})
	mux.HandleFunc("/pvp-season/crafts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", false, `{"data":[{"Station":"st-bench","Level":1,"RequiredItems":[{"Item":"item-med1","Count":1}],"ProductItem":{"Item":"item-med2","Count":2}}]}`)
	})
	mux.HandleFunc("/pvp-season/barters", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, "", false, `{"data":[{"Trader":"trader-pk","MinTraderLevel":1,"RequiredItems":[{"Item":"item-med2","Count":1}],"OfferedItem":{"Item":"item-key","Count":1}}]}`)
	})
	return httptest.NewServer(mux)
}

func TestLiveSyncCorruptToleranceQuestsCultistModifiersAndForceRefresh(t *testing.T) {
	now := time.Now().UTC()
	var etagVer atomic.Int32
	etagVer.Store(1)
	var failAll atomic.Bool

	api := makeMockTarkovAPI(t, struct {
		seasonStart  int64
		seasonEnd    int64
		seasonNameRu string
		seasonNameEn string
		etagVer      *atomic.Int32
		failAll      *atomic.Bool
		corruptExtra bool
		itemUpdated  string
	}{
		seasonStart:  now.Add(-2 * time.Hour).UnixMilli(),
		seasonEnd:    0, // BSG hasn't set end date yet!
		seasonNameRu: "Контроль UNTAR",
		seasonNameEn: "UNTAR Control",
		etagVer:      &etagVer,
		failAll:      &failAll,
		corruptExtra: true,
		itemUpdated:  now.Add(-30 * time.Minute).Format(time.RFC3339),
	})
	defer api.Close()

	s, lead, _ := squad(t)
	s.idx.apiBase = api.URL + "/"
	s.idx.httpClient = api.Client()

	if err := s.idx.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed despite partial corrupt records: %v", err)
	}
	s.loadTasks()

	// 1. Localized RU UNTAR season with End == 0 detected!
	if !strings.Contains(s.idx.Notice(), "UNTAR") {
		t.Fatalf("expected UNTAR notice, got %q", s.idx.Notice())
	}

	// 2. Partial corrupt item & task skipped while EN-only fallback item survived!
	if hits := s.idx.Search("Radio Beacon"); len(hits) != 1 || !strings.HasPrefix(hits[0].URL, "https://tarkov.dev/item/") {
		t.Fatalf("EN-only fallback item missing or bad URL: %+v", hits)
	}

	if hits := s.idx.Search("MP5"); len(hits) == 0 || !strings.Contains(hits[0].Text, "380 EUR") || strings.Contains(hits[0].Text, "Барахолка") {
		t.Fatalf("fresh trader offer must not revive last season's flea scan: %+v", hits)
	}
	if hits := s.idx.Search("SSD"); len(hits) != 1 || !strings.Contains(hits[0].Text, "44998 RUB") {
		t.Fatalf("missing current RUB estimate: %+v", hits)
	}

	// 3. No dangling punctuation in hideout entry when station/trader translation missing!
	if hits := s.idx.Search("Верстак"); len(hits) == 0 {
		t.Fatal("missing Workbench hideout entry")
	} else {
		for _, h := range hits {
			if strings.Contains(h.Text, ";  ур.") || strings.HasSuffix(strings.TrimSpace(h.Text), ";") {
				t.Fatalf("dangling punctuation in hideout entry: %q", h.Text)
			}
		}
	}

	// 4. Live quests replace stale guides in-place (ZERO duplicate for Gunsmith Part 1!)
	//    and prefer live UNTAR objective text while keeping curated Russian tip!
	cat := s.Catalog()
	gsMatches := 0
	var gsGuide, eotlGuide *Guide
	for i := range cat.Guides {
		g := &cat.Guides[i]
		if g.ID == "gunsmith" || strings.Contains(strings.ToLower(g.Title), "оружейник") {
			gsMatches++
			gsGuide = g
		}
		if g.ID == "eft:task-eotl1" {
			eotlGuide = g
		}
	}
	if gsMatches != 1 || gsGuide == nil {
		t.Fatalf("expected exactly 1 merged Gunsmith guide (no duplicate), got %d", gsMatches)
	}
	if !strings.Contains(gsGuide.Text, "обновлённый UNTAR MP-133") || !strings.Contains(gsGuide.Text, "Совет:") || !strings.Contains(gsGuide.Text, "эргономика > 50") {
		t.Fatalf("expected live UNTAR objective + curated tip on Gunsmith, got %q", gsGuide.Text)
	}
	for _, query := range []string{"Оружейник", "MP-133"} {
		matches := 0
		for _, h := range s.Search(query) {
			if h.URL == gsGuide.URL && h.Title == gsGuide.Title {
				matches++
				if !strings.Contains(h.Text, "Совет:") {
					t.Errorf("search %q lost the curated hint: %s", query, h.Text)
				}
			}
		}
		if matches != 1 {
			t.Errorf("search %q returned %d copies of the same quest", query, matches)
		}
	}
	if !slices.Contains(gsGuide.Unlocks, "Разведка депо") {
		t.Fatalf("expected Gunsmith Unlocks to contain 'Разведка депо', got %+v", gsGuide.Unlocks)
	}

	branch := cat.guide("eft:task-branch")
	if branch == nil || !slices.Contains(branch.Prerequisites, "Оружейник. Часть 1 (провалено)") || slices.Contains(gsGuide.Unlocks, branch.Title) {
		t.Fatalf("quest unlocked by failure only: %+v, unlocks %v", branch, gsGuide.Unlocks)
	}
	if branch.Map != "ground-zero" || len(branch.Keys) != 0 || !strings.Contains(branch.Text, "BEAR") || !strings.Contains(branch.Text, "1000000") {
		t.Fatalf("optional objectives or instance IDs corrupted quest: %+v", branch)
	}
	if len(branch.Needs) != 3 || !branch.Needs[0].FIR || branch.Needs[0].Count != 2 || branch.Needs[1].Count != 2 ||
		branch.Needs[2].FIR || branch.Needs[2].Count != 1 {
		t.Fatalf("find/give, plant and repeated marks counted incorrectly: %+v", branch.Needs)
	}

	// 5. Dynamic maps endpoint mapped new ObjectID -> "end-of-the-line", plus Needs/Keys/Prereqs!
	if eotlGuide == nil {
		t.Fatal("missing live task eft:task-eotl1")
	}
	if eotlGuide.Map != "end-of-the-line" {
		t.Fatalf("expected End of the Line map slug from live maps endpoint, got %q", eotlGuide.Map)
	}
	if eotlGuide.Trader != "Миротворец" || eotlGuide.MinLevel != 10 {
		t.Fatalf("unexpected trader/minLevel: %q / %d", eotlGuide.Trader, eotlGuide.MinLevel)
	}
	if len(eotlGuide.Needs) != 2 {
		t.Fatalf("expected 2 quest needs (single + multi-item), got %+v", eotlGuide.Needs)
	}
	if eotlGuide.Needs[0].ItemID != "item-mp5" || eotlGuide.Needs[0].Count != 2 || !eotlGuide.Needs[0].FIR {
		t.Fatalf("unexpected single-item quest need: %+v", eotlGuide.Needs[0])
	}
	if !strings.Contains(eotlGuide.Needs[1].Item, "/") || eotlGuide.Needs[1].Count != 3 || !eotlGuide.Needs[1].FIR {
		t.Fatalf("unexpected multi-item quest need: %+v", eotlGuide.Needs[1])
	}
	if !slices.Contains(eotlGuide.Keys, "Ключ от депо Конечной") {
		t.Fatalf("expected depot key in Guide.Keys, got %+v", eotlGuide.Keys)
	}
	if !slices.Contains(eotlGuide.Prerequisites, "Оружейник. Часть 1") {
		t.Fatalf("expected Gunsmith prerequisite, got %+v", eotlGuide.Prerequisites)
	}
	if !strings.Contains(eotlGuide.Text, "Locate the UNTAR terminal switch") {
		t.Fatalf("expected EN objective fallback on missing RU objective, got %q", eotlGuide.Text)
	}

	// Verify TaskDetailProvider + add_quest_bundle works end-to-end!
	tdNeeds, tdKeys := s.idx.TaskDetails("eft:task-eotl1")
	if len(tdNeeds) != 2 || len(tdKeys) != 1 {
		t.Fatalf("TaskDetails mismatch: needs=%+v keys=%+v", tdNeeds, tdKeys)
	}
	v := move(t, s, lead, Action{Kind: "add_quest_bundle", Value: "eft:task-eotl1", On: true})
	if len(player(v, lead).Needs) != 2 || len(player(v, lead).KeyList) != 1 {
		t.Fatalf("add_quest_bundle did not apply live quest needs/keys: %+v", player(v, lead))
	}

	offline := Catalog{Maps: locations()}
	if !slices.Equal(cat.location("ground-zero").Exits, offline.location("ground-zero").Exits) {
		t.Fatal("tutorial or out-of-bounds extracts replaced the calibrated map")
	}

	// Names may be available before a calibrated overview exists.
	eotlLoc := cat.location("end-of-the-line")
	hasNewExtract := false
	for _, ex := range eotlLoc.Exits {
		if ex.HasPos {
			t.Fatalf("uncalibrated extract projected onto the map: %+v", ex)
		}
		if ex.Name == "Служебный люк" {
			hasNewExtract = true
		}
	}
	if !hasNewExtract {
		t.Fatalf("missing live extract name on end-of-the-line: %+v", eotlLoc.Exits)
	}

	// 6. The partial live list must not remove supported perks or change validation.
	mods := s.idx.SeasonModifiers()
	if !slices.ContainsFunc(mods, func(m Modifier) bool { return m.ID == "lockpicker" }) {
		t.Fatal("incomplete upstream translation list removed a supported modifier")
	}
	var pouchMod *Modifier
	for i := range mods {
		if mods[i].ID == "enhanced-secure-container" {
			pouchMod = &mods[i]
		}
	}
	if pouchMod == nil || pouchMod.Name != "Улучшенный подсумок (Live)" || pouchMod.Flag != "firPouch" || !slices.Contains(pouchMod.Conflicts, "kappa-protocol") || slices.Contains(pouchMod.Conflicts, "broken-secure-container") {
		t.Fatalf("live perk parsing/mapping failed: %+v", pouchMod)
	}

	// 7. Rituals use basePrice, not the last scan or the trader offer.
	cands := s.idx.CultistCandidates()
	if len(cands) < 2 {
		t.Fatalf("expected live Cultist candidates, got %+v", cands)
	}
	hasMoonshine := false
	for _, c := range cands {
		if strings.Contains(c.Title, "Самогон") && c.BaseValue == 210000 {
			hasMoonshine = true
		}
	}
	if !hasMoonshine {
		t.Fatalf("expected live Moonshine (210000 basePrice) in CultistCandidates, got %+v", cands)
	}

	// 8. Conditional 304 fast-path works after TTL expires, AND ForceRefresh bypasses BOTH TTL & 304!
	// Force TTL expiry without changing ETag -> Refresh should take 304 path cleanly and keep snapshot deterministic.
	snap1 := *s.idx.current.Load()
	snap1.Fetched = now.Add(-4 * time.Hour)
	s.idx.current.Store(&snap1)
	if err := s.idx.Refresh(context.Background()); err != nil {
		t.Fatalf("conditional 304 Refresh failed: %v", err)
	}
	if time.Since(s.idx.current.Load().Fetched) > time.Minute {
		t.Fatal("conditional 304 Refresh did not touch Fetched timestamp")
	}

	// Deterministic JSONL output across two fresh builds (ignoring the Fetched header line).
	if err := s.idx.ForceRefresh(context.Background()); err != nil {
		t.Fatalf("ForceRefresh 1 failed: %v", err)
	}
	raw1, err := os.ReadFile(s.idx.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.idx.ForceRefresh(context.Background()); err != nil {
		t.Fatalf("ForceRefresh 2 failed: %v", err)
	}
	raw2, err := os.ReadFile(s.idx.path)
	if err != nil {
		t.Fatal(err)
	}
	_, rows1, _ := bytes.Cut(raw1, []byte("\n"))
	_, rows2, _ := bytes.Cut(raw2, []byte("\n"))
	if !bytes.Equal(rows1, rows2) {
		t.Fatal("JSONL row ordering is not deterministic across refreshes")
	}

	etagVer.Store(2)
	// Normal Refresh within TTL should NOT refetch.
	if err := s.idx.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	// ForceRefresh must pick up the changed base price.
	if err := s.idx.ForceRefresh(context.Background()); err != nil {
		t.Fatalf("ForceRefresh failed: %v", err)
	}
	if !slices.ContainsFunc(s.idx.CultistCandidates(), func(c CultistCandidate) bool {
		return strings.Contains(c.Title, "SSD") && c.BaseValue == 81000 && strings.Contains(c.Price, "405000")
	}) {
		t.Fatalf("ForceRefresh did not pick up new SSD value: %+v", s.idx.CultistCandidates())
	}

	// 9. Failed ForceRefresh NEVER deletes existing catalog-v1.jsonl or wipes in-memory snapshot!
	failAll.Store(true)
	if err := s.idx.ForceRefresh(context.Background()); err == nil {
		t.Fatal("expected error when upstream fails")
	}
	if _, err := os.Stat(s.idx.path); err != nil {
		t.Fatalf("catalog-v1.jsonl was deleted on failed refresh: %v", err)
	}
	if s.idx.current.Load() == nil || len(s.idx.Search("MP5")) == 0 {
		t.Fatal("in-memory snapshot was wiped on failed refresh")
	}
}

func TestCatalogDoesNotDowngradeOnSeasonOutage(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pvp-season/season" {
			t.Errorf("attempted to replace active season with %s", r.URL.Path)
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer api.Close()
	now := time.Now()
	snap := &catalogSnapshot{catalogHeader: catalogHeader{
		Fetched: now, Season: catalogSeason{ID: "current", Start: now.Add(-time.Hour).UnixMilli()},
	}}
	idx := &index{apiBase: api.URL}
	idx.current.Store(snap)
	if idx.ForceRefresh(t.Context()) == nil || idx.current.Load() != snap {
		t.Fatal("manual refresh discarded an active season on metadata failure")
	}
}

func TestBSGStatusProviderAndFallback(t *testing.T) {
	var primaryHits atomic.Int32
	var failPrimary atomic.Bool
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if failPrimary.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"generalStatus":{"status":1,"message":""},"currentStatuses":[{"name":"Matchmaking","status":1},{"name":"Trading","status":1}]}}`))
	}))
	defer primary.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":0,"message":"All systems green"}`))
	}))
	defer fallback.Close()

	idx := loadIndex(t.TempDir())
	idx.statusURL = primary.URL
	idx.bsgStatusURL = fallback.URL
	idx.httpClient = primary.Client()

	st, msg, checked := idx.BSGStatus(context.Background())
	if st != "updating" || !strings.Contains(msg, "Matchmaking") || checked <= 0 {
		t.Fatalf("unexpected primary BSGStatus: %q %q %d", st, msg, checked)
	}
	// Cached call within 60s should not hit primary again!
	st2, _, _ := idx.BSGStatus(context.Background())
	if st2 != "updating" || primaryHits.Load() != 1 {
		t.Fatalf("expected cached status (hits=%d), got %q", primaryHits.Load(), st2)
	}

	// Expire cache & fail primary -> must fall back cleanly to BSG direct endpoint!
	idx.statusMu.Lock()
	idx.statusCache.checked = time.Time{}
	idx.statusMu.Unlock()
	failPrimary.Store(true)
	st3, msg3, _ := idx.BSGStatus(context.Background())
	if st3 != "online" || msg3 != "All systems green" {
		t.Fatalf("expected fallback BSGStatus online, got %q %q", st3, msg3)
	}

	// Verify empty/regular index falls back to builtin Season 2 modifiers (56 perks) and fallback Cultist picks.
	if mods := idx.SeasonModifiers(); len(mods) != len(season2Modifiers) {
		t.Fatalf("expected %d builtin fallback modifiers, got %d", len(season2Modifiers), len(mods))
	}
	if cands := idx.CultistCandidates(); len(cands) == 0 {
		t.Fatal("expected non-empty fallback CultistCandidates")
	}
}

func TestRadioSubcommandHookWired(t *testing.T) {
	if radioSubcommandHook == nil {
		t.Fatal("radioSubcommandHook not initialized by radio_init.go")
	}
	// Calling with no portal/token/ssh args should invoke parseRadioArgs validation cleanly.
	err := radioSubcommandHook(context.Background(), []string{"--portal", ""})
	if err == nil || !strings.Contains(err.Error(), "configure --portal") {
		t.Fatalf("unexpected radioSubcommandHook result: %v", err)
	}
}
