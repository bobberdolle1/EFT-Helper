package main

import (
	"context"
	"slices"
	"strings"
)

// State is a point-in-time view. Clients cannot replace it, only submit actions.
type Player struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Joined        bool          `json:"joined"`
	Ready         bool          `json:"ready"`
	Status        string        `json:"status"` // alive, dead, out, run
	Hostile       bool          `json:"hostile"`
	Exits         []string      `json:"exits"` // confirmed by player from the game
	Tasks         []string      `json:"tasks"` // guide IDs
	Done          []string      `json:"done"`
	Goal          string        `json:"goal"`
	Keys          string        `json:"keys"` // comma-joined view synced with KeyList for legacy/TG compat
	KeyList       []string      `json:"keyList,omitempty"`
	Needs         []Need        `json:"needs"`
	Modifiers     []string      `json:"modifiers,omitempty"`
	ModifierFlags ModifierFlags `json:"modifierFlags"`
	Debrief       *RaidDebrief  `json:"debrief,omitempty"`
	RadioOnline   bool          `json:"radioOnline,omitempty"`
	RadioVersion  string        `json:"radioVersion,omitempty"`
	RadioAuto     bool          `json:"radioAuto,omitempty"`
	TrackerLinked bool          `json:"trackerLinked,omitempty"`
}

type ModifierFlags struct {
	Points           int  `json:"points"`
	NoFlea           bool `json:"noFlea,omitempty"`
	FIRPouch         bool `json:"firPouch,omitempty"`
	BrokenPouch      bool `json:"brokenPouch,omitempty"`
	Lockpicker       bool `json:"lockpicker,omitempty"`
	Safecracker      bool `json:"safecracker,omitempty"`
	PKInsurance      bool `json:"pkInsurance,omitempty"`
	NoScav           bool `json:"noScav,omitempty"`
	NoRepairs        bool `json:"noRepairs,omitempty"`
	Extrovert        bool `json:"extrovert,omitempty"`
	Introvert        bool `json:"introvert,omitempty"`
	FenceDisapproves bool `json:"fenceDisapproves,omitempty"`
}

type Modifier struct {
	perkID    string   // tarkov.dev ObjectID; ID is the stable key in saved profiles.
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	NameEn    string   `json:"nameEn,omitempty"`
	Points    int      `json:"points"` // negative = cost (positive perk), positive = grant (negative drawback)
	Category  string   `json:"category"`
	Summary   string   `json:"summary"`
	Conflicts []string `json:"conflicts,omitempty"`
	Flag      string   `json:"flag,omitempty"`
}

type Need struct {
	Item   string `json:"item"`
	ItemID string `json:"itemId,omitempty"`
	Source string `json:"source,omitempty"`
	Count  int    `json:"count"`
	Found  int    `json:"found"` // held, not yet extracted
	FIR    bool   `json:"fir"`
}

type Exit struct {
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`                 // normal, un, solo, car
	RequiresUN bool    `json:"requiresUN,omitempty"` // a car can also require UN neutrality
	Closed     bool    `json:"closed"`
	Verdict    string  `json:"verdict"` // yes, check, no
	Reason     string  `json:"reason"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
	HasPos     bool    `json:"hasPos,omitempty"`
	Side       string  `json:"side,omitempty"`
	Note       string  `json:"note,omitempty"`
}

type ExitOverride struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Note    string `json:"note,omitempty"`
	Removed bool   `json:"removed,omitempty"`
}

type Pin struct {
	ID        string  `json:"id"`
	Owner     string  `json:"owner"`
	Label     string  `json:"label"`
	Kind      string  `json:"kind,omitempty"` // rally, enemy, loot, quest, note
	Floor     string  `json:"floor,omitempty"`
	CreatedAt int64   `json:"createdAt,omitempty"`
	X         float64 `json:"x"` // percentage of map, 0..100
	Y         float64 `json:"y"`
}

type PlayerPos struct {
	PlayerID  string  `json:"playerId"`
	Map       string  `json:"map"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Z         float64 `json:"z"`
	MapX      float64 `json:"mapX"`
	MapY      float64 `json:"mapY"`
	HasMapXY  bool    `json:"hasMapXY,omitempty"`
	Yaw       float64 `json:"yaw"`
	Floor     string  `json:"floor,omitempty"`
	UpdatedAt int64   `json:"updatedAt"`
}

type Raid struct {
	Number         int      `json:"number"`
	Map            string   `json:"map"` // normalized map id
	Active         bool     `json:"active"`
	Group          bool     `json:"group"` // locked on departure
	Exits          []Exit   `json:"exits"`
	Pins           []Pin    `json:"pins"`
	Visited        []string `json:"visited,omitempty"`
	RecommendedMap string   `json:"recommendedMap,omitempty"`
}

type State struct {
	Revision       int64                     `json:"revision"`
	SeasonID       int                       `json:"seasonId"`
	Me             string                    `json:"me"`
	Admin          bool                      `json:"admin"`
	CanUndo        bool                      `json:"canUndo"`
	HasMultiInvite bool                      `json:"hasMultiInvite,omitempty"`
	Players        []Player                  `json:"players"`
	Raid           Raid                      `json:"raid"`
	Plan           []string                  `json:"plan"` // ordered plain text lines
	Route          []RouteStop               `json:"route,omitempty"`
	After          []string                  `json:"after,omitempty"`
	Season         string                    `json:"season"` // status notice
	AI             bool                      `json:"ai"`
	Positions      map[string]PlayerPos      `json:"positions,omitempty"`
	ExitOverrides  map[string][]ExitOverride `json:"exitOverrides,omitempty"`
}

type Action struct {
	Kind     string   `json:"kind"`
	Raid     int      `json:"raid"`
	Revision *int64   `json:"revision,omitempty"` // enforced on destructive/global ops (next, map)
	Target   string   `json:"target,omitempty"`   // admin target player ID (join/ready/status/hostile)
	Value    string   `json:"value"`              // name, id, label, status etc
	Extra    string   `json:"extra"`              // kind of exit, pin kind, etc
	Items    []string `json:"items,omitempty"`    // batch values (modifiers, exit presets)
	On       bool     `json:"on"`
	Count    int      `json:"count"`
	X        float64  `json:"x"`
	Y        float64  `json:"y"`
}

type GuideNeed struct {
	Item   string `json:"item"`
	ItemID string `json:"itemId,omitempty"`
	Count  int    `json:"count"`
	FIR    bool   `json:"fir,omitempty"`
}

type Guide struct {
	ID            string      `json:"id"`
	Kind          string      `json:"kind"` // quest, build, ammo, tip, hideout, map
	Map           string      `json:"map"`
	Maps          []string    `json:"maps,omitempty"` // objectives spanning multiple raids
	Stops         []QuestStop `json:"stops,omitempty"`
	Title         string      `json:"title"`
	Text          string      `json:"text"`
	URL           string      `json:"url"`
	Tags          string      `json:"tags"`
	Trader        string      `json:"trader,omitempty"`
	MinLevel      int         `json:"minLevel,omitempty"`
	Needs         []GuideNeed `json:"needs,omitempty"`
	Keys          []string    `json:"keys,omitempty"`
	Prerequisites []string    `json:"prerequisites,omitempty"`
	Unlocks       []string    `json:"unlocks,omitempty"`
}

func (g *Guide) onMap(id string) bool {
	return g.Map == id || slices.Contains(g.Maps, id)
}

type MapBounds struct {
	Bounds   [2][2]float64 `json:"bounds,omitempty"`
	Rotation float64       `json:"rotation,omitempty"`
}

type Location struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Image  string     `json:"image"` // local URL
	URL    string     `json:"url"`   // full external map
	Exits  []Exit     `json:"exits"` // candidates only
	Floors []string   `json:"floors,omitempty"`
	Bounds *MapBounds `json:"bounds,omitempty"`
}

type Catalog struct {
	Maps   []Location `json:"maps"`
	Guides []Guide    `json:"guides"`
}

type Hit struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
}

// RadioEvent is sent by eft-radio.exe over HTTP Bearer or local control.sock.
type RadioEvent struct {
	Type     string  `json:"type"`
	Map      string  `json:"map,omitempty"`
	Outcome  string  `json:"outcome,omitempty"`
	QuestID  string  `json:"questId,omitempty"`
	Hotkey   string  `json:"hotkey,omitempty"`
	X        float64 `json:"x,omitempty"`
	Y        float64 `json:"y,omitempty"`
	Z        float64 `json:"z,omitempty"`
	MapX     float64 `json:"mapX,omitempty"`
	MapY     float64 `json:"mapY,omitempty"`
	HasMapXY bool    `json:"hasMapXY,omitempty"`
	Yaw      float64 `json:"yaw,omitempty"`
	Floor    string  `json:"floor,omitempty"`
	Label    string  `json:"label,omitempty"`
	TS       int64   `json:"ts,omitempty"`
}

type RadioEventResp struct {
	OK       bool   `json:"ok"`
	Applied  bool   `json:"applied"`
	Message  string `json:"message"`
	Revision int64  `json:"revision"`
}

type StatusInfo struct {
	BSGStatus   string `json:"bsgStatus"`
	BSGMessage  string `json:"bsgMessage,omitempty"`
	BSGChecked  int64  `json:"bsgChecked,omitempty"`
	CatalogMode string `json:"catalogMode"`
	CatalogTime int64  `json:"catalogTime,omitempty"`
	CatalogRows int    `json:"catalogRows"`
	Season      string `json:"season"`
	AIOnline    bool   `json:"aiOnline"`
	RadioActive int    `json:"radioActive"`
}

type CultistCandidate struct {
	Title     string `json:"title"`
	BaseValue int    `json:"baseValue,omitempty"`
	Price     string `json:"price,omitempty"`
	URL       string `json:"url,omitempty"`
}

type CultistInfo struct {
	Threshold350k int                `json:"threshold350k"`
	Threshold400k int                `json:"threshold400k"`
	Notes         []string           `json:"notes"`
	Candidates    []CultistCandidate `json:"candidates"`
	Season        string             `json:"season"`
}

// Optional extension hooks that Phase B (catalog-engine / radio-companion) can implement.
type CatalogRefresher interface {
	ForceRefresh(ctx context.Context) error
}

type TaskDetailProvider interface {
	TaskDetails(questID string) (needs []GuideNeed, keys []string)
}

type StatusProvider interface {
	BSGStatus(ctx context.Context) (status, message string, checked int64)
}

type CultistProvider interface {
	CultistCandidates() []CultistCandidate
}

// Optional hook for `eft-shtab radio ...` subcommand wired in Phase B by radio-companion.
var radioSubcommandHook func(ctx context.Context, args []string) error

// Optional hook for resolving task needs/keys if Guide.Needs/Keys aren't populated directly.
var taskDetailsHook func(questID string) (needs []GuideNeed, keys []string)

// Fallback starter quest bundles for curated built-in guides in catalog_guides.go.
var builtinQuestBundles = map[string]struct {
	needs []GuideNeed
	keys  []string
}{
	"mole":          {keys: []string{"Ключ от офиса учёного TerraGroup"}},
	"first-in-line": {needs: []GuideNeed{{Item: "Медицинский предмет", Count: 3, FIR: true}}},
	"shortage":      {needs: []GuideNeed{{Item: "Аптечка Salewa", Count: 3, FIR: true}}},
	"watch":         {keys: []string{"Ключ от спецтехники"}},
	"aquarius":      {keys: []string{"Ключ от комнаты 206 (общага 2 эт.)"}, needs: []GuideNeed{{Item: "Вода (любой подходящий вариант)", Count: 3, FIR: true}}},
	"extortionist":  {keys: []string{"Неизвестный ключ"}},
	"delivery":      {keys: []string{"Ключ от офиса директора Tarcone"}},
	"tanker":        {needs: []GuideNeed{{Item: "Маркер MS2000", Count: 1, FIR: false}}},
	"gas-analyzer":  {needs: []GuideNeed{{Item: "Газоанализатор", Count: 2, FIR: true}, {Item: "Газоанализатор для закладки", Count: 1}}},
	"fishing":       {needs: []GuideNeed{{Item: "Бронежилет MF-UNTAR", Count: 1}, {Item: "Мультитул Leatherman", Count: 1}}},
}

func lookupTaskDetails(questID string) ([]GuideNeed, []string) {
	if taskDetailsHook != nil {
		if needs, keys := taskDetailsHook(questID); len(needs) > 0 || len(keys) > 0 {
			return needs, keys
		}
	}
	if b, ok := builtinQuestBundles[questID]; ok {
		return b.needs, b.keys
	}
	return nil, nil
}

// Shared between Telegram and the web UI. IDs are opaque and safe to display.
type Hub interface {
	View(id string) State
	Do(id string, a Action) (State, error)
	Catalog() Catalog
	Search(query string) []Hit
	Ask(ctx context.Context, id, query string) (string, error)
	Telegram(uid int64, name string) (id string, ok bool) // admin auto-enrol, existing user lookup
	Redeem(uid int64, name, code string) (id string, err error)
	Invite(id string) (string, error) // one use new member invitation
	Pair(id string) (string, error)   // one use browser sign-in to own account
	Updates() <-chan struct{}         // closed on next state change, re-read each time
}

// UNTAR Control: pvp-season/season perks.personal and season_{ru,en}.
// A conflict in either direction excludes the pair (Exhaustion lists Marathon
// Runner, but not vice versa). The offline planner and web UI use the same pairs.
var season2Modifiers = []Modifier{
	// Бонусы тратят очки.
	{ID: "lockpicker", perkID: "6ad9c731ed908ed04708dddd", Name: "Взломщик", NameEn: "Lockpicker", Points: -1, Category: "loot", Summary: "Вскрытие навесных замков на дверях и контейнерах мультитулом", Flag: "lockpicker"},
	{ID: "introvert", perkID: "6accc062173abe0c9d02ee0a", Name: "Интроверт", NameEn: "Introvert", Points: -1, Category: "squad", Summary: "+30% к опыту умений в одиночном рейде", Conflicts: []string{"extrovert", "incompetent", "average", "prodigy"}, Flag: "introvert"},
	{ID: "tap-rack-roll", perkID: "6ac02be7be64ac9f53035556", Name: "Неполадки не проблема", NameEn: "Tap, Rack, Roll", Points: -1, Category: "combat", Summary: "«Устранение неполадок» ур. 40 со старта; неполадки устраняются без осмотра", Conflicts: []string{"average", "zero-to-hero"}},
	{ID: "juice-time", perkID: "69c406731d8aec4a2b0551bd", Name: "Juice Time", NameEn: "Juice Time", Points: -1, Category: "survival", Summary: "Армейский ананасовый сок даёт эффект обезболивающего на 240 с"},
	{ID: "diet", perkID: "69c40f9f9b5263783d0fe51d", Name: "Диета", NameEn: "Diet", Points: -1, Category: "survival", Summary: "При употреблении еды и напитков расходуется на 50% меньше ресурса"},
	{ID: "lucky", perkID: "6a5789f713792e2c7c0d2a5b", Name: "Везучий", NameEn: "Lucky", Points: -1, Category: "loot", Summary: "Смелым сопутствует удача. Точный эффект не указан", Conflicts: []string{"unlucky"}},

	{ID: "enhanced-secure-container", perkID: "6b08665f822b55e1e9020c39", Name: "Усиленный подсумок", NameEn: "Enhanced Secure Container", Points: -2, Category: "stash", Summary: "На старте — «Эпсилон X». Предметы в нём сохраняют статус FIR даже при гибели", Conflicts: []string{"zero-to-hero", "kappa-protocol"}, Flag: "firPouch"},
	{ID: "fast-crafting", perkID: "6acf71e39f88b4fdb903ca3c", Name: "Быстрый крафт", NameEn: "Fast Crafting", Points: -2, Category: "economy", Summary: "«Ручное производство» ур. 40 со старта, +100% к скорости прокачки умения", Conflicts: []string{"average", "refs-builders", "advanced-hideout", "zero-to-hero"}},
	{ID: "refs-builders", perkID: "6aec8eebe82ca93a7b0443da", Name: "Строители Рефа", NameEn: "Ref's Builders", Points: -2, Category: "economy", Summary: "Все модули убежища, кроме схрона, строятся только за GP и медали Lega", Conflicts: []string{"advanced-hideout", "fast-crafting"}},
	{ID: "kleptomaniac", perkID: "6acf72a083a32465a9090a83", Name: "Клептоман", NameEn: "Kleptomaniac", Points: -2, Category: "loot", Summary: "«Обыск» ур. 40 со старта, +100% к скорости прокачки умения", Conflicts: []string{"average", "zero-to-hero"}},
	{ID: "friends-extract", perkID: "6ac2ca8562fbcb5a1f060a7c", Name: "Выход друга", NameEn: "Friend's Extract", Points: -2, Category: "squad", Summary: "В рейде за ЧВК доступен ещё один выход Диких, если такие выходы есть на локации"},
	{ID: "heavyweight", perkID: "6abe333493a068fa5608a316", Name: "Тяжеловес", NameEn: "Heavyweight", Points: -2, Category: "combat", Summary: "−5% к скорости бега; +30 кг к переносимому весу, +5 кг до перегруза", Conflicts: []string{"sprinter", "third-leg"}},
	{ID: "sailors-nostalgia", perkID: "69c40ae21d8aec4a2b0551c2", Name: "Ностальгия моряка", NameEn: "Sailor's Nostalgia", Points: -2, Category: "survival", Summary: "Рыбные консервы дают эффект «Регенерация здоровья» (+1) на 600 с"},
	{ID: "street-tax", perkID: "69c40cb782362c4aff041510", Name: "Свой бизнес", NameEn: "Street Tax", Points: -2, Category: "economy", Summary: "Раз в неделю Дикие платят за покровительство", Conflicts: []string{"no-love-from-fence", "zero-to-hero"}},
	{ID: "the-tarkov-shooter", perkID: "69c40e131f8903ce7a06984c", Name: "Тарковский стрелок", NameEn: "The Tarkov Shooter", Points: -2, Category: "combat", Summary: "«Болтовые винтовки» ур. 51 со старта", Conflicts: []string{"average", "zero-to-hero"}},
	{ID: "hypodipsia", perkID: "69c411d8883efd5e3b09ccab", Name: "Гиподипсия", NameEn: "Hypodipsia", Points: -2, Category: "survival", Summary: "Гидратация расходуется на 50% медленнее", Conflicts: []string{"polydipsia"}},
	{ID: "polyphagia", perkID: "69c412519b5263783d0fe520", Name: "Полифагия", NameEn: "Polyphagia", Points: -2, Category: "survival", Summary: "Энергия расходуется на 45% медленнее", Conflicts: []string{"chronic-fatigue-syndrome", "youth"}},
	{ID: "sturdy-bones", perkID: "69c41632d7a7b2ca660e0c59", Name: "Крепкие кости", NameEn: "Sturdy Bones", Points: -2, Category: "survival", Summary: "−50% к шансу перелома конечностей и −30% к урону от падения", Conflicts: []string{"osteoporosis"}},
	{ID: "cold-blooded", perkID: "6acf6f9283a32465a9090a7d", Name: "Хладнокровный", NameEn: "Cold-Blooded", Points: -2, Category: "combat", Summary: "В рейде температура тела ниже, персонаж хуже виден в тепловизорах"},

	{ID: "peacekeepers-insurance", perkID: "6ae1c2eb0fc988b86c0100b0", Name: "Страховка Миротворца", NameEn: "Peacekeeper's Insurance", Points: -3, Category: "economy", Summary: "Миротворец страхует снаряжение за евро", Flag: "pkInsurance"},
	{ID: "prodigy", perkID: "6a578102e7737aa469066518", Name: "Вундеркинд", NameEn: "Prodigy", Points: -3, Category: "skills", Summary: "+20% к опыту умений", Conflicts: []string{"average", "incompetent", "extrovert", "introvert"}},

	{ID: "safecracker", perkID: "69c405332f253132020be099", Name: "Медвежатник", NameEn: "Safecracker", Points: -4, Category: "loot", Summary: "40% шанс сохранить прочность механического ключа или ключ-карты при использовании", Flag: "safecracker"},
	{ID: "advanced-hideout", perkID: "6aec8d6ec7db33989c01d221", Name: "Продвинутое убежище", NameEn: "Advanced Hideout", Points: -4, Category: "economy", Summary: "На старте уже построены модули ур. 1: биткоин-ферма, спортзал, кейс Дикого и другие", Conflicts: []string{"fast-crafting", "refs-builders"}},
	{ID: "bushborne", perkID: "69c405a9d7a7b2ca660e0c56", Name: "Кусторождённый", NameEn: "Bushborne", Points: -4, Category: "combat", Summary: "Ветки, трава и кусты создают на 75% меньше шума и не замедляют движение"},
	{ID: "sprinter", perkID: "69c41111cd28c936320a7520", Name: "Спринтер", NameEn: "Sprinter", Points: -4, Category: "combat", Summary: "+15% к скорости бега", Conflicts: []string{"marathon-runner", "third-leg", "heavyweight"}},

	{ID: "marathon-runner", perkID: "69c3e8d8af28f094100fe130", Name: "Марафонец", NameEn: "Marathon Runner", Points: -5, Category: "combat", Summary: "Выносливость рук и ног расходуется на 25% медленнее", Conflicts: []string{"sprinter", "exhaustion"}},

	{ID: "youth", perkID: "69c40c0f5e9ce5a8970f6be9", Name: "Молодость", NameEn: "Youth", Points: -6, Category: "survival", Summary: "Энергия расходуется на 20% медленнее, +25 к выносливости рук и ног", Conflicts: []string{"exhaustion", "chronic-fatigue-syndrome", "polyphagia"}},
	{ID: "hercules", perkID: "69c410831f8903ce7a06984f", Name: "Геркулес", NameEn: "Hercules", Points: -6, Category: "skills", Summary: "«Сила» и «Выносливость» ур. 20 со старта", Conflicts: []string{"average", "zero-to-hero"}},
	{ID: "thrombophilia", perkID: "69c4116a383fc5c9ad03f3d1", Name: "Тромбофилия", NameEn: "Thrombophilia", Points: -6, Category: "survival", Summary: "Шанс кровотечения снижен на 100%", Conflicts: []string{"hemophilia", "coagulopathy", "dr-jekyll"}},

	{ID: "average", perkID: "69ce64064e0a1c7ca20781d3", Name: "Середнячок", NameEn: "Average", Points: -8, Category: "skills", Summary: "Все умения ур. 30 без возможности дальнейшей прокачки", Conflicts: []string{"the-tarkov-shooter", "hercules", "incompetent", "prodigy", "kleptomaniac", "fast-crafting", "tap-rack-roll", "introvert", "extrovert", "zero-to-hero"}},
	{ID: "kappa-protocol", perkID: "69ce64fe6e199f4bbe0ab1a1", Name: "Kappa Protocol", NameEn: "Kappa Protocol", Points: -8, Category: "stash", Summary: "На старте — защищённый контейнер «Каппа»", Conflicts: []string{"zero-to-hero", "enhanced-secure-container"}},

	// Ограничения дают очки.
	{ID: "well-that-hurt", perkID: "69c3d036042c81ad9209eeae", Name: "Ай, болит!", NameEn: "Well That Hurt!", Points: 1, Category: "survival", Summary: "Ресурс всех аптечек расходуется на 33% быстрее"},
	{ID: "polydipsia", perkID: "69c3d2acfe3c5632e4045fe8", Name: "Полидипсия", NameEn: "Polydipsia", Points: 1, Category: "survival", Summary: "Гидратация расходуется на 25% быстрее", Conflicts: []string{"hypodipsia"}},
	{ID: "chronic-fatigue-syndrome", perkID: "69c3d35feaf97663fb0bb367", Name: "Синдром хронической усталости", NameEn: "Chronic Fatigue Syndrome", Points: 1, Category: "survival", Summary: "Энергия расходуется на 20% быстрее", Conflicts: []string{"polyphagia", "youth"}},
	{ID: "third-leg", perkID: "69ce62886e199f4bbe0ab19b", Name: "Третья нога", NameEn: "Third Leg", Points: 1, Category: "combat", Summary: "−2% к скорости бега; скидка 5% на покупки у Терапевта", Conflicts: []string{"sprinter", "personality-vacuum", "heavyweight"}},
	{ID: "unlucky", perkID: "6a578ac032cea863f505beed", Name: "Невезучий", NameEn: "Unlucky", Points: 1, Category: "loot", Summary: "Невезение может привести к неприятным последствиям. Точный эффект не указан", Conflicts: []string{"lucky"}},
	{ID: "extrovert", perkID: "6accbd15b225cf16f80033c1", Name: "Экстраверт", NameEn: "Extrovert", Points: 1, Category: "squad", Summary: "−30% к скорости прокачки умений в одиночном рейде", Conflicts: []string{"introvert", "incompetent", "average", "prodigy"}, Flag: "extrovert"},

	{ID: "schizo", perkID: "6ace3ece69ee666558048e51", Name: "Шиза", NameEn: "Schizo", Points: 2, Category: "combat", Summary: "Персонаж слышит фантомные звуки"},
	{ID: "no-repairs", perkID: "6ae1c34d13281a98c807284a", Name: "Запрет ремонта", NameEn: "No Repairs", Points: 2, Category: "economy", Summary: "Ремонт оружия и брони у торговцев недоступен", Flag: "noRepairs"},
	{ID: "loose-tongue", perkID: "6ace43460ccbdf9a30010857", Name: "Язык без костей", NameEn: "Loose Tongue", Points: 2, Category: "combat", Summary: "Иногда после действия персонаж произносит реплику"},
	{ID: "three-fingered", perkID: "6abff35e2fbf92ee0b0e5da0", Name: "Трёхпалый", NameEn: "Three-Fingered", Points: 2, Category: "combat", Summary: "Шанс уронить магазин после перезарядки — 15%"},
	{ID: "no-love-from-fence", perkID: "6aec881f81ace8c719023dd6", Name: "Скупщик не одобряет", NameEn: "No Love from Fence", Points: 2, Category: "traders", Summary: "Стартовая репутация у Скупщика: −7,0", Conflicts: []string{"no-scav-runs", "street-tax"}, Flag: "fenceDisapproves"},
	{ID: "zero-to-hero", perkID: "6b086468822b55e1e9020c30", Name: "Zero to hero", NameEn: "Zero to Hero", Points: 2, Category: "stash", Summary: "Пустой персонаж без стартовых бонусов", Conflicts: []string{"kappa-protocol", "street-tax", "enhanced-secure-container", "the-tarkov-shooter", "hercules", "average", "tap-rack-roll", "fast-crafting", "kleptomaniac"}},
	{ID: "hemophilia", perkID: "69c3cd003ffdba4e68086bd7", Name: "Гемофилия", NameEn: "Hemophilia", Points: 2, Category: "survival", Summary: "Шанс кровотечения выше на 70%", Conflicts: []string{"thrombophilia", "coagulopathy"}},
	{ID: "osteoporosis", perkID: "69c3cddcfb79911cf20022d6", Name: "Остеопороз", NameEn: "Osteoporosis", Points: 2, Category: "survival", Summary: "+50% к шансу перелома конечностей и к урону от падения", Conflicts: []string{"sturdy-bones"}},
	{ID: "dr-jekyll", perkID: "69c3d4e949d7d7c52002642a", Name: "Доктор Джекил", NameEn: "Dr. Jekyll", Points: 2, Category: "survival", Summary: "Эффект «Свежие раны» сохраняется до конца рейда", Conflicts: []string{"thrombophilia"}},
	{ID: "allergic", perkID: "69c3d6a9af28f094100fe128", Name: "Аллергик", NameEn: "Allergic", Points: 2, Category: "survival", Summary: "Аллергия на 4 случайных предмета из провизии или медикаментов"},

	{ID: "shaky-aim", perkID: "6ac032680362b792d409e34d", Name: "Причина тряски", NameEn: "Shaky Aim", Points: 3, Category: "combat", Summary: "Прицеливание дольше 3 с вызывает тремор рук, боль и туннельное зрение"},
	{ID: "no-scav-runs", perkID: "6acf704f83a32465a9090a80", Name: "Никаких Диких", NameEn: "No Scav Runs", Points: 3, Category: "survival", Summary: "Игра за Дикого недоступна", Conflicts: []string{"no-love-from-fence"}, Flag: "noScav"},
	{ID: "coagulopathy", perkID: "6abe354ab9c8e746a10e3816", Name: "Коагулопатия", NameEn: "Coagulopathy", Points: 3, Category: "survival", Summary: "Любое кровотечение сразу становится тяжёлым", Conflicts: []string{"hemophilia", "thrombophilia"}},
	{ID: "deadline", perkID: "6b0703efba7b3c1bd50f023f", Name: "Зубовный скрежет", NameEn: "Deadline", Points: 3, Category: "survival", Summary: "Достигни любой концовки за 30 дней, иначе прогресс сезонного персонажа сбросится"},

	{ID: "exhaustion", perkID: "69c3ce913ffdba4e68086bdb", Name: "Истощение", NameEn: "Exhaustion", Points: 4, Category: "combat", Summary: "−20 к выносливости рук и ног", Conflicts: []string{"marathon-runner", "youth"}},

	{ID: "personality-vacuum", perkID: "69c3d43030f896ebef0ed357", Name: "Карлик Нос", NameEn: "Personality Vacuum", Points: 5, Category: "economy", Summary: "Харизма не растёт. Товары и услуги у всех торговцев дороже на 50%, бартеры — на 1 предмет", Conflicts: []string{"third-leg"}},

	{ID: "broken-secure-container", perkID: "69c3da13eaf97663fb0bb36d", Name: "Сломанный защищённый контейнер", NameEn: "Broken Secure Container", Points: 6, Category: "stash", Summary: "В подсумок можно положить только деньги, ключи, жетоны, стимуляторы, спецоборудование, некоторые контейнеры и документы боевого пропуска", Flag: "brokenPouch"},

	{ID: "incompetent", perkID: "69c3d21749d7d7c520026425", Name: "Необучаемый", NameEn: "Incompetent", Points: 8, Category: "skills", Summary: "Обычная прокачка умений недоступна; уровни дают только другие модификаторы", Conflicts: []string{"average", "prodigy", "introvert", "extrovert"}},
	{ID: "no-flea-market", perkID: "69c3da8fc0e4deb02605f3c9", Name: "Неработающая барахолка", NameEn: "No Flea Market", Points: 8, Category: "economy", Summary: "Нельзя торговать с другими игроками на барахолке", Flag: "noFlea"},
}

type ModifiersProvider interface {
	SeasonModifiers() []Modifier
}

func modifierByID(id string) *Modifier {
	for i := range season2Modifiers {
		if season2Modifiers[i].ID == id {
			return &season2Modifiers[i]
		}
	}
	return nil
}

func computeModifierFlags(ids []string) (cleanIDs []string, flags ModifierFlags, conflictErr string) {
	seen := make(map[string]*Modifier, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] != nil {
			continue
		}
		m := modifierByID(id)
		if m == nil {
			return nil, ModifierFlags{}, "Неизвестный модификатор: " + raw
		}
		for _, c := range m.Conflicts {
			if other := seen[c]; other != nil {
				return nil, ModifierFlags{}, "Конфликт модификаторов: " + other.Name + " и " + m.Name
			}
		}
		seen[id] = m
		cleanIDs = append(cleanIDs, m.ID)
		flags.Points += m.Points
		switch m.Flag {
		case "noFlea":
			flags.NoFlea = true
		case "firPouch":
			flags.FIRPouch = true
		case "brokenPouch":
			flags.BrokenPouch = true
		case "lockpicker":
			flags.Lockpicker = true
		case "safecracker":
			flags.Safecracker = true
		case "pkInsurance":
			flags.PKInsurance = true
		case "noScav":
			flags.NoScav = true
		case "noRepairs":
			flags.NoRepairs = true
		case "extrovert":
			flags.Extrovert = true
		case "introvert":
			flags.Introvert = true
		case "fenceDisapproves":
			flags.FenceDisapproves = true
		}
	}
	slices.Sort(cleanIDs)
	return cleanIDs, flags, ""
}

// A saved build may now conflict. Keep it editable, but do not grant stale effects.
func syncModifierFlags(p *Player) {
	ids, flags, problem := computeModifierFlags(p.Modifiers)
	if problem == "" {
		p.Modifiers = ids
	}
	p.ModifierFlags = flags
}

// syncPlayerKeys keeps Player.KeyList and legacy Player.Keys string in lockstep.
func syncPlayerKeys(p *Player) {
	if len(p.KeyList) == 0 && strings.TrimSpace(p.Keys) != "" {
		p.KeyList = splitKeyString(p.Keys)
	}
	seen := make(map[string]bool, len(p.KeyList))
	out := make([]string, 0, len(p.KeyList))
	for _, raw := range p.KeyList {
		k := clean(raw)
		nk := norm(k)
		if k == "" || nk == "" || seen[nk] {
			continue
		}
		seen[nk] = true
		out = append(out, k)
	}
	p.KeyList = out
	p.Keys = strings.Join(out, ", ")
}

func splitKeyString(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n'
	})
	var out []string
	for _, part := range parts {
		if k := clean(part); k != "" {
			out = append(out, k)
		}
	}
	return out
}
