package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestUNTARPerkImport(t *testing.T) {
	// Price changes used to drop these seven personal perks at import. A name
	// change or a failed dictionary fetch must not create a new profile key.
	var raw []apiSeasonPerk
	err := json.Unmarshal([]byte(`[
		{"id":"6a578102e7737aa469066518","points":-3},
		{"id":"6accbd15b225cf16f80033c1","points":1},
		{"id":"6b0703efba7b3c1bd50f023f","points":3},
		{"id":"69c3ce913ffdba4e68086bdb","points":4},
		{"id":"69c3d43030f896ebef0ed357","name":"new label","points":5},
		{"id":"6acf6f9283a32465a9090a7d","points":-2},
		{"id":"6ae1c2eb0fc988b86c0100b0","points":-3},
		{"id":"6ad9c731ed908ed04708dddd","points":-5},
		{"id":"unknown","points":1}
	]`), &raw)
	if err != nil {
		t.Fatal(err)
	}
	mods := parseSeasonModifiers(raw, nil, map[string]string{"new label": "Новая вывеска"})
	want := map[string]string{
		"prodigy": "Вундеркинд", "extrovert": "Экстраверт", "deadline": "Зубовный скрежет",
		"exhaustion": "Истощение", "personality-vacuum": "Новая вывеска",
		"cold-blooded": "Хладнокровный", "peacekeepers-insurance": "Страховка Миротворца",
	}
	for _, m := range mods {
		if name, ok := want[m.ID]; !ok || m.Name != name {
			t.Errorf("unexpected or misidentified perk: %+v", m)
		}
		delete(want, m.ID)
	}
	if len(want) != 0 {
		t.Errorf("missing perks: %v", want)
	}
}

func TestUNTARPerkPairs(t *testing.T) {
	for _, pair := range [][2]string{
		{"exhaustion", "marathon-runner"}, // upstream lists only one direction
		{"no-scav-runs", "no-love-from-fence"},
		{"zero-to-hero", "fast-crafting"},
		{"heavyweight", "third-leg"},
		{"extrovert", "prodigy"},
	} {
		for _, ids := range [][]string{{pair[0], pair[1]}, {pair[1], pair[0]}} {
			if _, _, msg := computeModifierFlags(ids); !strings.Contains(msg, "Конфликт") {
				t.Errorf("expected a conflict for %v, got %q", ids, msg)
			}
		}
	}
	_, flags, msg := computeModifierFlags([]string{"broken-secure-container", "enhanced-secure-container", "kleptomaniac", "shaky-aim"})
	if msg != "" || !flags.BrokenPouch || !flags.FIRPouch || flags.Points != 5 {
		t.Fatalf("valid restricted FIR pouch build: %+v, %s", flags, msg)
	}
}

func TestUNTARSavedModifierConflicts(t *testing.T) {
	s, lead, buddy := squad(t)
	legacy := s.state
	conflict := []string{"no-love-from-fence", "no-scav-runs"}
	p := player(legacy, lead)
	p.Modifiers = conflict
	p.ModifierFlags = ModifierFlags{Points: 5, NoScav: true, FenceDisapproves: true}
	other := player(legacy, buddy)
	other.Modifiers = []string{"no-flea-market", "peacekeepers-insurance"}
	other.ModifierFlags = ModifierFlags{Points: 4, NoFlea: true, PKInsurance: true}
	before, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	legacy.Revision++
	current, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE squad SET current=? WHERE slot=1", current); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("INSERT INTO undo_history(actor,raid,snapshot,created) VALUES(?,?,?,?)", lead, legacy.Raid.Number, before, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openServer(s.dir, s.admins)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.db.Close()
	for _, v := range []State{reopened.View(lead), move(t, reopened, lead, Action{Kind: "undo"})} {
		if p := player(v, lead); !slices.Equal(p.Modifiers, conflict) || p.ModifierFlags != (ModifierFlags{}) {
			t.Fatalf("lost legacy choices or retained invalid effects: %+v", p)
		}
		if p := player(v, buddy); !p.ModifierFlags.PKInsurance || !p.ModifierFlags.NoFlea || p.ModifierFlags.Points != 5 {
			t.Fatalf("valid legacy build not recalculated: %+v", p)
		}
	}
	v := move(t, reopened, lead, Action{Kind: "set_modifiers", Items: []string{"no-scav-runs"}})
	if p := player(v, lead); !p.ModifierFlags.NoScav || p.ModifierFlags.Points != 3 {
		t.Fatalf("removing conflict did not restore effects: %+v", p)
	}
}
