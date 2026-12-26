package main

import "time"

// The importer keeps IDs and attachment constraints, never infers fit from display names.
type armSlot struct {
	ID, NameID string
	Required   bool
	Filters    struct {
		AllowedItems, AllowedCategories, ExcludedItems, ExcludedCategories []string
	}
}

type armProps struct {
	PropertiesType, BaseItem, DefaultPreset, Caliber, Material, ArmorType                         string    `json:",omitempty"`
	Default, BlocksHeadset                                                                        bool      `json:",omitempty"`
	RecoilVertical, RecoilHorizontal, Ergonomics, RecoilModifier                                  float64   `json:",omitempty"`
	SpeedPenalty, ErgoPenalty, TurnPenalty                                                        float64   `json:",omitempty"`
	Damage, PenetrationPower, ProjectileCount, ArmorDamage, Class, Durability, Capacity, FireRate int       `json:",omitempty"`
	Hitpoints                                                                                     int       `json:",omitempty"`
	DistanceModifier                                                                              float64   `json:",omitempty"`
	AllowedAmmo, Zones, Cures                                                                     []string  `json:",omitempty"`
	Slots                                                                                         []armSlot `json:",omitempty"`
	ArmorSlots                                                                                    []struct {
		NameID        string
		Class         int      `json:",omitempty"`
		AllowedPlates []string `json:",omitempty"`
	} `json:",omitempty"`
	Grids []struct{ Width, Height int } `json:",omitempty"`
}

type armQuote struct {
	Vendor    string `json:"vendor"`
	Level     int    `json:"level"`
	Unit      int    `json:"unit"`  // RUB equivalent per item
	Price     int    `json:"price"` // in the original currency
	Currency  string `json:"currency"`
	Limit     int    `json:"limit,omitempty"`
	FleaLevel int    `json:"fleaLevel,omitempty"`
}

type armItem struct {
	ID, Name, Short, Slug                                                          string
	Guide                                                                          string `json:",omitempty"`
	Weight                                                                         float64
	Width, Height                                                                  int
	Types, Categories, ConflictingItems, ConflictingCategories, ConflictingSlotIDs []string `json:",omitempty"`
	ContainsItems                                                                  []struct {
		Item  string
		Count int
	} `json:",omitempty"`
	Properties            armProps
	Offers                []armOffer `json:",omitempty"`
	Flea, MinLevelForFlea int        `json:",omitempty"`
	Scan, UpdatedAt       int64      `json:",omitempty"`
}

type armOffer struct {
	armQuote
	Unlock string `json:",omitempty"`
	Trader string
}

type armFilter struct {
	Map    string `json:"map"`
	Budget int    `json:"budget"`
	Level  int    `json:"level"`
	Flea   bool   `json:"flea"`
	Style  string `json:"style"` // push, flex, range
	Task   string `json:"task"`  // pvp, quest, loot
	Mode   string `json:"mode"`  // regular, untar
}

type armMarket struct {
	Items  map[string]*armItem
	List   []*armItem // sorted by ID
	Filter armFilter
	Prices map[string]armQuote   // only obtainable offers; no locked barters or quest gates
	backup map[string][]armQuote // other offers, if a trader's limit is too low
}

type armLine struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Short string `json:"short"`
	Slot  string `json:"slot"`
	Count int    `json:"count"`
	URL   string `json:"url"`
	armQuote
	Alternatives []armLine `json:"alternatives,omitempty"`
}

type armGun struct {
	ID         string    `json:"id"` // stable weapon preset ID and tier
	Title      string    `json:"title"`
	Tier       string    `json:"tier"` // budget, balanced, meta
	Caliber    string    `json:"caliber"`
	Style      string    `json:"style"`
	Image      string    `json:"image"`
	Source     string    `json:"source"`
	Guide      string    `json:"guide,omitempty"`
	Vertical   int       `json:"vertical"`
	Horizontal int       `json:"horizontal"`
	Ergo       float64   `json:"ergo"`
	RPM        int       `json:"rpm"`
	Total      int       `json:"total"`
	Level      int       `json:"level"`
	Lines      []armLine `json:"lines"`
	Remove     []string  `json:"remove,omitempty"`
	Included   []string  `json:"included,omitempty"`
	BaseID     string    `json:"-"`
	MagazineID string    `json:"-"`
}

type armKit struct {
	Gun    armGun    `json:"gun"`
	Reason string    `json:"reason"`
	Total  int       `json:"total"`
	Gear   []armLine `json:"gear"`
}

type armStat struct {
	armLine
	Caliber     string  `json:"caliber,omitempty"`
	Damage      int     `json:"damage,omitempty"`
	Projectiles int     `json:"projectiles,omitempty"`
	Pen         int     `json:"pen,omitempty"`
	ArmorDamage int     `json:"armorDamage,omitempty"`
	Class       int     `json:"class,omitempty"`
	Durability  int     `json:"durability,omitempty"`
	Weight      float64 `json:"weight,omitempty"`
	Material    string  `json:"material,omitempty"`
}

type armResult struct {
	Filter  armFilter `json:"filter"`
	Mode    string    `json:"mode"`
	Patch   string    `json:"patch"`
	Updated time.Time `json:"updated"`
	Notice  string    `json:"notice"`
	NoFlea  bool      `json:"noFlea"`
	Kits    []armKit  `json:"kits"`
	Guns    []armGun  `json:"guns"`
	Ammo    []armStat `json:"ammo"`
	Plates  []armStat `json:"plates"`
}
