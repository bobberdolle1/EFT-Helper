package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArmPriceIsolation(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	round := &armItem{ID: "ammo", Slug: "round", Name: "Патрон", Flea: 55, Scan: now.Unix(), UpdatedAt: now.Unix(), MinLevelForFlea: 25,
		Properties: armProps{PropertiesType: "ItemPropertiesAmmo", Caliber: "Caliber545x39", Damage: 56, PenetrationPower: 28},
		Offers: []armOffer{
			{Trader: armPeacekeeper, armQuote: armQuote{Level: 2, Vendor: "Миротворец", Unit: 50, Price: 1, Currency: "USD"}},
			{Trader: armTherapist, armQuote: armQuote{Level: 1, Vendor: "Терапевт", Unit: 100, Price: 100, Currency: "RUB"}},
			{Unlock: "q1", armQuote: armQuote{Level: 1, Vendor: "Лыжник", Unit: 60, Price: 60, Currency: "RUB"}},
		}}
	snapshot := &catalogSnapshot{catalogHeader: catalogHeader{HasArmory: true, Fetched: now}, rows: []catalogEntry{{Equipment: round}}}
	shelf := newArmShelf(snapshot)
	for _, tc := range []struct {
		name, mode, done string
		ll, unit         int
		flea             bool
		mods             []string
	}{
		{"quest locked", "regular", "", 1, 100, false, nil},
		{"quest complete", "regular", "eft:q1", 1, 60, false, nil},
		{"unlock must stay private", "regular", "", 1, 100, false, nil},
		{"actual trader exchange rate", "regular", "", 2, 50, false, nil},
		{"open market", "regular", "", 1, 55, true, nil},
		{"seasonal preview excludes dollars, flea and regular unlocks", "untar", "eft:q1", 2, 100, true, nil},
		{"personal price", "untar", "", 1, 150, false, []string{"personality-vacuum"}},
		{"therapist discount", "untar", "", 1, 95, false, []string{"third-leg"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := shelf.plan(armFilter{Level: tc.ll, Flea: tc.flea, Mode: tc.mode}, false, tc.mods, tc.done, now)
			if len(r.Ammo) != 1 || r.Ammo[0].Unit != tc.unit || r.Mode != "regular" || tc.mode == "untar" && (!r.NoFlea || !strings.Contains(r.Notice, "UNTAR")) {
				t.Fatalf("wrong prices/source: %+v", r)
			}
		})
	}
	season := newArmShelf(snapshot)
	season.seasonal = true
	f := armFilter{Level: 1, Flea: true, Mode: "untar"}
	if auto := season.plan(armFilter{Level: 1, Flea: true}, true, nil, "", now); auto.Mode != "untar" || auto.Filter.Mode != "" || auto.Filter.Flea {
		t.Fatal("automatic economy lost profile restrictions or stopped tracking season")
	}
	if got := season.plan(f, true, nil, "", now); got.Filter.Flea || got.Ammo[0].Unit != 100 {
		t.Fatal("personal flea restriction ignored")
	}
	if got := season.plan(f, false, nil, "", now); got.Ammo[0].Unit != 55 || !strings.Contains(got.Notice, "евро") {
		t.Fatal("missing Peace Market warning")
	}
	if got := season.plan(f, false, nil, "", now.Add(24*time.Hour+time.Second)); got.Ammo[0].Unit != 0 || got.Ammo[0].Pen != 28 {
		t.Fatal("expired offer retained, or lost comparison data")
	}
}

func TestArmMarketPersistenceAndSharing(t *testing.T) {
	s, lead, _ := squad(t)
	now := time.Now().UTC()
	var item armItem
	err := json.Unmarshal([]byte(`{"id":"plate","name":"Плита","types":["armorPlate"],"weight":3.3,"properties":{"propertiesType":"ItemPropertiesArmorAttachment","class":6,"durability":45,"material":"Ceramic"}}`), &item)
	if err != nil {
		t.Fatal(err)
	}
	item.UpdatedAt = now.Unix()
	item.Offers = []armOffer{{armQuote: armQuote{Level: 1, Vendor: "Лыжник", Price: 500, Unit: 500, Currency: "RUB"}}}
	snap := &catalogSnapshot{catalogHeader: catalogHeader{Fetched: now, HasArmory: true}, rows: []catalogEntry{{ItemID: item.ID, Names: "плита", Hit: Hit{Title: "Плита", URL: "https://tarkov.dev/item/plate"}, Equipment: &item}}}
	if err := s.idx.save(snap); err != nil {
		t.Fatal(err)
	}
	s.idx = loadIndex(filepath.Dir(s.idx.path))
	before := s.View(lead)
	f := armFilter{Map: "customs", Level: 2, Budget: 180000, Style: "push"}
	got, err := s.arsenal(lead, f)
	if err != nil || len(got.Plates) != 1 || got.Plates[0].Class != 6 || got.Plates[0].Material != "Керамика" || got.Plates[0].Unit != 500 || got.Plates[0].Weight != 3.3 {
		t.Fatalf("plate lost on restart: %+v %v", got, err)
	}
	if _, err := s.arsenal("missing", f); err != errAccess {
		t.Fatal("unknown profile read armory")
	}
	if link := armShareURL("https://example.net/?code=secret#tgWebAppData=secret", f, "a&b"); strings.Contains(link, "secret") || !strings.Contains(link, "#arsenal?") || !strings.Contains(link, "gun=a%26b") {
		t.Fatalf("unsafe link: %s", link)
	}
	if _, problem, _ := s.callTool("raid_kits", map[string]string{"map": "Таможня", "level": "2", "budget": "180000"}); problem != "" {
		t.Fatal(problem)
	}
	if _, problem, _ := s.callTool("raid_kits", map[string]string{"level": "5"}); problem == "" {
		t.Fatal("MCP accepted impossible LL")
	}
	if after := s.View(lead); after.Revision != before.Revision || after.Raid.Map != before.Raid.Map {
		t.Fatal("private planning changed raid")
	}
}

func TestArmAuthAndBounds(t *testing.T) {
	s, lead, _ := squad(t)
	h := s.handler()
	post := func(path, body string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://example.test/api/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if got := post("arsenal", "{}", nil); got.Code != 401 {
		t.Fatal("anonymous access")
	}
	code, err := s.Pair(lead)
	if err != nil {
		t.Fatal(err)
	}
	login := post("login", `{"code":"`+code+`"}`, nil)
	if login.Code != 200 {
		t.Fatal("login failed")
	}
	c := login.Result().Cookies()[0]
	for _, body := range []string{`{"level":0}`, `{"budget":-1}`, `{"budget":10000001}`, `{"style":"none"}`, `{"map":"unsupported"}`, `{"task":"other"}`, `{"mode":"pve"}`, `{"price":0}`} {
		if got := post("arsenal", body, c); got.Code != 400 || strings.Contains(got.Body.String(), "загружает") {
			t.Errorf("invalid filter passed %s: %s", body, got.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "http://example.test/api/arsenal/image/0123456789abcdef01234567", nil)
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal("unlisted image can access upstream")
	}
}
