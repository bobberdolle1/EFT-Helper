package main

import "context"

// State is a point-in-time view. Clients cannot replace it, only submit actions.
type Player struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Joined  bool     `json:"joined"`
	Ready   bool     `json:"ready"`
	Status  string   `json:"status"` // alive, dead, out, run
	Hostile bool     `json:"hostile"`
	Exits   []string `json:"exits"` // confirmed by player from the game
	Tasks   []string `json:"tasks"` // guide IDs
	Done    []string `json:"done"`
	Goal    string   `json:"goal"`
	Keys    string   `json:"keys"`
	Needs   []Need   `json:"needs"`
}
type Need struct {
	Item  string `json:"item"`
	Count int    `json:"count"`
	Found int    `json:"found"` // held, not yet extracted
	FIR   bool   `json:"fir"`
}
type Exit struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // normal, un, solo, car
	Closed  bool   `json:"closed"`
	Verdict string `json:"verdict"` // yes, check, no
	Reason  string `json:"reason"`
}
type Pin struct {
	ID    string  `json:"id"`
	Owner string  `json:"owner"`
	Label string  `json:"label"`
	X     float64 `json:"x"` // percentage of map, 0..100
	Y     float64 `json:"y"`
}
type Raid struct {
	Number int    `json:"number"`
	Map    string `json:"map"` // normalized map id
	Active bool   `json:"active"`
	Group  bool   `json:"group"` // locked on departure
	Exits  []Exit `json:"exits"`
	Pins   []Pin  `json:"pins"`
}
type State struct {
	Revision int64    `json:"revision"`
	Me       string   `json:"me"`
	Admin    bool     `json:"admin"`
	Players  []Player `json:"players"`
	Raid     Raid     `json:"raid"`
	Plan     []string `json:"plan"`   // ordered plain text lines
	Season   string   `json:"season"` // status notice
	AI       bool     `json:"ai"`
}
type Action struct {
	Kind     string  `json:"kind"`
	Raid     int     `json:"raid"`
	Revision *int64  `json:"revision,omitempty"` // protect read-modify-write actions across devices
	Value    string  `json:"value"`              // name, id, label, status etc
	Extra    string  `json:"extra"`              // kind of exit
	On       bool    `json:"on"`
	Count    int     `json:"count"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
}

type Guide struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // quest, build, ammo, tip, hideout, map
	Map   string `json:"map"`
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
	Tags  string `json:"tags"`
}
type Location struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"` // local URL
	URL   string `json:"url"`   // full external map
	Exits []Exit `json:"exits"` // candidates only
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
