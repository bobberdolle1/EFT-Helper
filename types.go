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
	RadioOnline   bool          `json:"radioOnline,omitempty"`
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
	Name    string  `json:"name"`
	Kind    string  `json:"kind"` // normal, un, solo, car
	Closed  bool    `json:"closed"`
	Verdict string  `json:"verdict"` // yes, check, no
	Reason  string  `json:"reason"`
	X       float64 `json:"x,omitempty"`
	Y       float64 `json:"y,omitempty"`
	HasPos  bool    `json:"hasPos,omitempty"`
	Side    string  `json:"side,omitempty"`
	Note    string  `json:"note,omitempty"`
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
	Number         int    `json:"number"`
	Map            string `json:"map"` // normalized map id
	Active         bool   `json:"active"`
	Group          bool   `json:"group"` // locked on departure
	Exits          []Exit `json:"exits"`
	Pins           []Pin  `json:"pins"`
	RecommendedMap string `json:"recommendedMap,omitempty"`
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
	Plan           []string                  `json:"plan"`   // ordered plain text lines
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

// Season 2 UNTAR Control personal modifiers catalog — full 56-modifier set
// verified from tarkovhideout.com/season-2. Positive perks cost negative points,
// negative drawbacks grant positive points; balance must stay >= 0.
var season2Modifiers = []Modifier{
	// 31 Positive Modifiers (negative point cost)
	{ID: "lockpicker", Name: "Взломщик", NameEn: "Lockpicker", Points: -1, Category: "loot", Summary: "Открытие навесных замков мультитулом Leatherman", Flag: "lockpicker"},
	{ID: "introvert", Name: "Интроверт", NameEn: "Introvert", Points: -1, Category: "squad", Summary: "+30% опыта умений в одиночном рейде", Conflicts: []string{"extrovert", "average", "incompetent"}, Flag: "introvert"},
	{ID: "tap-rack-roll", Name: "Tap, Rack, Roll", NameEn: "Tap, Rack, Roll", Points: -1, Category: "combat", Summary: "Умение «Устранение неисправностей» ур. 40, без осмотра клина", Conflicts: []string{"average"}},
	{ID: "juice-time", Name: "Время сока", NameEn: "Juice Time", Points: -1, Category: "survival", Summary: "Сок даёт эффект обезболивающего на 240 с"},
	{ID: "diet", Name: "Диета", NameEn: "Diet", Points: -1, Category: "survival", Summary: "−50% расхода еды и воды при использовании"},
	{ID: "lucky", Name: "Везунчик", NameEn: "Lucky", Points: -1, Category: "loot", Summary: "Повышенный шанс редкого лута", Conflicts: []string{"unlucky"}},

	{ID: "enhanced-secure-container", Name: "Улучшенный подсумок (Epsilon X)", NameEn: "Enhanced Secure Container", Points: -2, Category: "stash", Summary: "Содержимое подсумка сохраняет статус FIR даже при гибели", Conflicts: []string{"broken-secure-container", "zero-to-hero"}, Flag: "firPouch"},
	{ID: "fast-crafting", Name: "Быстрый крафт", NameEn: "Fast Crafting", Points: -2, Category: "economy", Summary: "Крафтинг ур. 40 и +100% к опыту крафта", Conflicts: []string{"average"}},
	{ID: "refs-builders", Name: "Строители Рефа", NameEn: "Ref's Builders", Points: -2, Category: "economy", Summary: "Постройка модулей убежища за GP и Lega", Conflicts: []string{"advanced-hideout"}},
	{ID: "kleptomaniac", Name: "Клептоман", NameEn: "Kleptomaniac", Points: -2, Category: "loot", Summary: "Поиск ур. 40 и +100% к опыту поиска", Conflicts: []string{"average", "three-fingered", "shaky-aim"}},
	{ID: "friends-extract", Name: "Дружеский выход", NameEn: "Friend's Extract", Points: -2, Category: "squad", Summary: "+1 дополнительный выход Диких для твоего ЧВК"},
	{ID: "heavyweight", Name: "Тяжеловес", NameEn: "Heavyweight", Points: -2, Category: "combat", Summary: "−5% к скорости, +30 кг переносимого веса", Conflicts: []string{"sprinter"}},
	{ID: "sailors-nostalgia", Name: "Морская ностальгия", NameEn: "Sailor's Nostalgia", Points: -2, Category: "survival", Summary: "Консервированная рыба даёт +1 HP/с на 600 с"},
	{ID: "street-tax", Name: "Уличный налог", NameEn: "Street Tax", Points: -2, Category: "economy", Summary: "Еженедельная дань от Диких"},
	{ID: "the-tarkov-shooter", Name: "Тарковский стрелок", NameEn: "The Tarkov Shooter", Points: -2, Category: "combat", Summary: "Болтовые винтовки ур. 51", Conflicts: []string{"average", "shaky-aim"}},
	{ID: "hypodipsia", Name: "Гиподипсия", NameEn: "Hypodipsia", Points: -2, Category: "survival", Summary: "−50% к потере гидратации", Conflicts: []string{"polydipsia"}},
	{ID: "polyphagia", Name: "Полифагия", NameEn: "Polyphagia", Points: -2, Category: "survival", Summary: "−45% к потере энергии", Conflicts: []string{"youth", "chronic-fatigue-syndrome"}},
	{ID: "sturdy-bones", Name: "Крепкие кости", NameEn: "Sturdy Bones", Points: -2, Category: "survival", Summary: "−50% шанс перелома и −30% урона от падения", Conflicts: []string{"osteoporosis"}},

	{ID: "peacekeepers-insurance", Name: "Страховка Миротворца", NameEn: "Peacekeeper's Insurance", Points: -4, Category: "economy", Summary: "Доступна страховка в евро вопреки глобальному отключению", Flag: "pkInsurance"},
	{ID: "safecracker", Name: "Медвежатник", NameEn: "Safecracker", Points: -4, Category: "loot", Summary: "50% шанс не потратить прочность ключа или карты", Flag: "safecracker"},
	{ID: "cold-blooded", Name: "Хладнокровный", NameEn: "Cold-Blooded", Points: -4, Category: "combat", Summary: "Слабее виден в тепловизорах"},
	{ID: "advanced-hideout", Name: "Развитое убежище", NameEn: "Advanced Hideout", Points: -4, Category: "economy", Summary: "Стартовые Биткоин-ферма, Спортзал, Ящик Диких+", Conflicts: []string{"refs-builders"}},
	{ID: "bushborne", Name: "Леший", NameEn: "Bushborne", Points: -4, Category: "combat", Summary: "−75% шума в кустах и без замедления"},
	{ID: "sprinter", Name: "Спринтер", NameEn: "Sprinter", Points: -4, Category: "combat", Summary: "+15% к скорости бега", Conflicts: []string{"third-leg", "marathon-runner", "heavyweight"}},
	{ID: "prodigy", Name: "Вундеркинд", NameEn: "Prodigy", Points: -4, Category: "skills", Summary: "+20% к прокачке всех умений", Conflicts: []string{"average", "incompetent"}},

	{ID: "marathon-runner", Name: "Марафонец", NameEn: "Marathon Runner", Points: -5, Category: "combat", Summary: "−25% расхода выносливости", Conflicts: []string{"sprinter"}},

	{ID: "youth", Name: "Молодость", NameEn: "Youth", Points: -6, Category: "survival", Summary: "−20% расхода энергии и +25 к выносливости", Conflicts: []string{"polyphagia", "chronic-fatigue-syndrome", "exhaustion"}},
	{ID: "hercules", Name: "Геракл", NameEn: "Hercules", Points: -6, Category: "skills", Summary: "Стартовые Сила и Выносливость ур. 20", Conflicts: []string{"average"}},
	{ID: "thrombophilia", Name: "Тромбофилия", NameEn: "Thrombophilia", Points: -6, Category: "survival", Summary: "−100% шанс кровотечения", Conflicts: []string{"hemophilia", "coagulopathy"}},

	{ID: "average", Name: "Середнячок", NameEn: "Average", Points: -8, Category: "skills", Summary: "Все умения зафиксированы на ур. 30", Conflicts: []string{"prodigy", "hercules", "the-tarkov-shooter", "incompetent", "tap-rack-roll", "fast-crafting", "kleptomaniac", "introvert", "extrovert"}},
	{ID: "kappa-protocol", Name: "Протокол Каппа", NameEn: "Kappa Protocol", Points: -8, Category: "stash", Summary: "Старт сразу с защищённым контейнером Каппа", Conflicts: []string{"zero-to-hero"}},

	// 25 Negative Modifiers (positive point grant)
	{ID: "well-that-hurt", Name: "Больно же!", NameEn: "Well, That Hurt", Points: 1, Category: "survival", Summary: "+33% расхода аптечек"},
	{ID: "polydipsia", Name: "Полидипсия", NameEn: "Polydipsia", Points: 1, Category: "survival", Summary: "+25% к потере гидратации", Conflicts: []string{"hypodipsia"}},
	{ID: "chronic-fatigue-syndrome", Name: "Хроническая усталость", NameEn: "Chronic Fatigue Syndrome", Points: 1, Category: "survival", Summary: "+20% к потере энергии", Conflicts: []string{"polyphagia", "youth"}},
	{ID: "third-leg", Name: "Третья нога", NameEn: "Third Leg", Points: 1, Category: "combat", Summary: "−2% к скорости, −5% к ценам Терапевта", Conflicts: []string{"sprinter", "personality-vacuum"}},
	{ID: "unlucky", Name: "Невезучий", NameEn: "Unlucky", Points: 1, Category: "loot", Summary: "Пониженное качество лута в контейнерах", Conflicts: []string{"lucky"}},

	{ID: "schizo", Name: "Шизофрения", NameEn: "Schizo", Points: 2, Category: "combat", Summary: "Фантомные звуки в рейде"},
	{ID: "no-repairs", Name: "Без ремонта", NameEn: "No Repairs", Points: 2, Category: "economy", Summary: "Нельзя чинить броню и оружие у торговцев", Flag: "noRepairs"},
	{ID: "loose-tongue", Name: "Длинный язык", NameEn: "Loose Tongue", Points: 2, Category: "combat", Summary: "Случайные реплики персонажа в рейде"},
	{ID: "three-fingered", Name: "Трёхпалый", NameEn: "Three-Fingered", Points: 2, Category: "combat", Summary: "15% шанс уронить магазин при перезарядке", Conflicts: []string{"kleptomaniac"}},
	{ID: "no-love-from-fence", Name: "Немилость Скупщика", NameEn: "No Love From Fence", Points: 2, Category: "traders", Summary: "−7.0 к репутации Скупщика (дорогие платники и агр)", Flag: "fenceDisapproves"},
	{ID: "zero-to-hero", Name: "С нуля в герои", NameEn: "Zero to Hero", Points: 2, Category: "stash", Summary: "Пустой стартовый схрон", Conflicts: []string{"kappa-protocol", "enhanced-secure-container"}},
	{ID: "hemophilia", Name: "Гемофилия", NameEn: "Hemophilia", Points: 2, Category: "survival", Summary: "+70% шанс кровотечения", Conflicts: []string{"thrombophilia"}},
	{ID: "osteoporosis", Name: "Остеопороз", NameEn: "Osteoporosis", Points: 2, Category: "survival", Summary: "+50% шанс перелома и урона от падения", Conflicts: []string{"sturdy-bones"}},
	{ID: "dr-jekyll", Name: "Доктор Джекил", NameEn: "Dr. Jekyll", Points: 2, Category: "survival", Summary: "Свежая рана держится весь рейд"},
	{ID: "allergic", Name: "Аллергик", NameEn: "Allergic", Points: 2, Category: "survival", Summary: "Аллергия на 4 случайных медикамента/продукта"},

	{ID: "extrovert", Name: "Экстраверт", NameEn: "Extrovert", Points: 3, Category: "squad", Summary: "−30% опыта умений в соло (бонус в группе)", Conflicts: []string{"introvert", "average"}, Flag: "extrovert"},
	{ID: "shaky-aim", Name: "Дрожащие руки", NameEn: "Shaky Aim", Points: 3, Category: "combat", Summary: ">3 с прицеливания вызывают тремор, боль и туннельное зрение", Conflicts: []string{"kleptomaniac", "the-tarkov-shooter"}},
	{ID: "no-scav-runs", Name: "Без рейдов за Дикого", NameEn: "No Scav Runs", Points: 3, Category: "survival", Summary: "Игра только за ЧВК, рейды Диким закрыты", Flag: "noScav"},
	{ID: "coagulopathy", Name: "Коагулопатия", NameEn: "Coagulopathy", Points: 3, Category: "survival", Summary: "Все кровотечения становятся тяжёлыми", Conflicts: []string{"thrombophilia"}},

	{ID: "deadline", Name: "Дедлайн", NameEn: "Deadline", Points: 4, Category: "survival", Summary: "Лимит 30 дней на достижение финала вайпа"},
	{ID: "exhaustion", Name: "Истощение", NameEn: "Exhaustion", Points: 5, Category: "combat", Summary: "−20 к выносливости рук и ног", Conflicts: []string{"youth"}},

	{ID: "personality-vacuum", Name: "Вакуум харизмы", NameEn: "Personality Vacuum", Points: 6, Category: "economy", Summary: "+50% к ценам торговцев, нет опыта Харизмы", Conflicts: []string{"third-leg"}},
	{ID: "broken-secure-container", Name: "Сломанный подсумок", NameEn: "Broken Secure Container", Points: 6, Category: "stash", Summary: "В подсумок кладутся только деньги, ключи, жетоны, стимуляторы и спецслоты", Conflicts: []string{"enhanced-secure-container"}, Flag: "brokenPouch"},

	{ID: "incompetent", Name: "Неспособный", NameEn: "Incompetent", Points: 8, Category: "skills", Summary: "−100% опыта умений", Conflicts: []string{"average", "prodigy", "introvert"}},
	{ID: "no-flea-market", Name: "Без барахолки", NameEn: "No Flea Market", Points: 8, Category: "economy", Summary: "Личный запрет рынка даже после открытия Peace Market", Flag: "noFlea"},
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
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] {
			continue
		}
		m := modifierByID(id)
		if m == nil {
			return nil, ModifierFlags{}, "Неизвестный модификатор: " + raw
		}
		seen[id] = true
		cleanIDs = append(cleanIDs, m.ID)
	}
	for _, id := range cleanIDs {
		m := modifierByID(id)
		for _, c := range m.Conflicts {
			if seen[c] {
				other := modifierByID(c)
				name := c
				if other != nil {
					name = other.Name
				}
				return nil, ModifierFlags{}, "Конфликт модификаторов: " + m.Name + " и " + name
			}
		}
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
