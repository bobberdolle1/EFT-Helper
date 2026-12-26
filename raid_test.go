package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func squad(t *testing.T) (*server, string, string) {
	t.Helper()
	s, err := openServer(t.TempDir(), map[int64]bool{99: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	lead, ok := s.Telegram(99, "Ветер")
	if !ok {
		t.Fatal("admin")
	}
	invite, err := s.Invite(lead)
	if err != nil {
		t.Fatal(err)
	}
	buddy, err := s.Redeem(100, "Дым", invite)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Redeem(101, "Третий", invite); err == nil {
		t.Fatal("one invite accepted twice")
	}
	if _, err = s.Invite(buddy); err == nil {
		t.Fatal("non-owner issued invite")
	}
	return s, lead, buddy
}

func move(t *testing.T, s *server, id string, a Action) State {
	t.Helper()
	a.Raid = s.View(id).Raid.Number
	v, err := s.Do(id, a)
	if err != nil {
		t.Fatalf("%s: %v", a.Kind, err)
	}
	return v
}

func signMiniAppInitData(botToken string, uid int64, firstName string, authDate time.Time) string {
	vals := url.Values{}
	vals.Set("auth_date", strconv.FormatInt(authDate.Unix(), 10))
	vals.Set("query_id", "AAHdF6IQAAAAAN0XohDhrOrc")
	vals.Set("user", fmt.Sprintf(`{"id":%d,"first_name":%q,"username":"tester"}`, uid, firstName))
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		lines = append(lines, k+"="+vals.Get(k))
	}
	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(botToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	checkMAC.Write([]byte(strings.Join(lines, "\n")))
	vals.Set("hash", hex.EncodeToString(checkMAC.Sum(nil)))
	return vals.Encode()
}

func TestSquadExits(t *testing.T) {
	s, a, b := squad(t)
	do := func(id, kind, value, extra string) State {
		return move(t, s, id, Action{Kind: kind, Value: value, Extra: extra, On: true})
	}
	do(a, "join", "", "")
	do(b, "join", "", "")
	for _, k := range []string{"un", "solo", "car", "normal"} {
		do(a, "addExit", k, k)
	}
	do(a, "launch", "", "")
	for _, k := range []string{"un", "solo", "car", "normal"} {
		do(a, "confirm", k, "")
	}
	verdict := func(k, want string) {
		t.Helper()
		for _, e := range s.View(a).Raid.Exits {
			if e.Name == k {
				if e.Verdict != want {
					t.Errorf("%s: %s (%s), want %s", k, e.Verdict, e.Reason, want)
				}
				return
			}
		}
		t.Fatal("missing exit")
	}
	verdict("un", "check")
	verdict("solo", "no")
	for _, k := range []string{"un", "solo", "car"} {
		do(b, "confirm", k, "")
	}
	verdict("un", "yes")
	verdict("solo", "no")
	verdict("car", "yes")
	do(a, "hostile", "", "")
	do(a, "closeExit", "car", "")
	verdict("un", "no")
	verdict("car", "no")
	if !strings.Contains(s.View(a).Plan[0], "Нет подтверждённого") {
		t.Fatal("recommended an exit with no overlap")
	}
	do(b, "status", "dead", "")
	verdict("solo", "no")
	verdict("normal", "yes")
	do(a, "addExit", "normal", "un")
	verdict("normal", "no")
	v := do(a, "next", "", "")
	if v.Raid.Group || v.Raid.Active || len(player(v, a).Exits) != 0 || player(v, a).Hostile {
		t.Fatal("raid-specific conditions leaked")
	}
	// Season-persistent exit overrides MUST survive `next` raid!
	foundUN := false
	for _, e := range v.Raid.Exits {
		if e.Name == "normal" && e.Kind == "un" {
			foundUN = true
		}
	}
	if !foundUN {
		t.Fatal("season-persistent exit override lost on next raid")
	}
	if _, err := s.Do(a, Action{Kind: "status", Raid: 1, Value: "dead"}); err != errStale {
		t.Fatal("old card still active")
	}
}

func TestCarCapacityAndAdminAFKControl(t *testing.T) {
	s, lead, b := squad(t)
	// Add 3 more players (total 5) using a multi-use invite link!
	multi, _, err := s.InviteMulti(lead)
	if err != nil {
		t.Fatal(err)
	}
	p3, err := s.Redeem(103, "Три", multi)
	if err != nil {
		t.Fatal(err)
	}
	p4, err := s.Redeem(104, "Четыре", multi)
	if err != nil {
		t.Fatal(err)
	}
	p5, err := s.Redeem(105, "Пять", multi)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{lead, b, p3, p4, p5}
	for _, id := range all[:4] {
		move(t, s, id, Action{Kind: "join", On: true})
	}
	move(t, s, lead, Action{Kind: "launch"})
	// Late join during active raid works for p5!
	move(t, s, p5, Action{Kind: "join", On: true})

	carName := "А-Выход полицейский кордон"
	for _, id := range all {
		move(t, s, id, Action{Kind: "confirm", Value: carName, On: true})
	}
	// 5 alive PMCs -> car verdict must be "check" with 4-seat warning!
	v := s.View(lead)
	var carExit Exit
	for _, e := range v.Raid.Exits {
		if e.Name == carName {
			carExit = e
		}
	}
	if carExit.Verdict != "check" || !strings.Contains(carExit.Reason, "только 4 из 5") {
		t.Fatalf("expected 4-seat cap check, got %+v", carExit)
	}

	// Non-admin cannot bench another player.
	if _, err := s.Do(b, Action{Kind: "join", Raid: 1, Target: p5, On: false}); err == nil {
		t.Fatal("non-admin benched teammate")
	}
	// Admin benches AFK p5 -> now 4 alive PMCs -> car becomes "yes"!
	v = move(t, s, lead, Action{Kind: "join", Target: p5, On: false})
	for _, e := range v.Raid.Exits {
		if e.Name == carName && e.Verdict != "yes" {
			t.Fatalf("expected car yes after benching 5th, got %+v", e)
		}
	}
	// Admin marks AFK p4 as dead.
	v = move(t, s, lead, Action{Kind: "status", Target: p4, Value: "dead"})
	if player(v, p4).Status != "dead" {
		t.Fatal("admin could not set target status")
	}
}

func TestLootPerPlayerUndoAndConcurrency(t *testing.T) {
	s, a, b := squad(t)
	for _, id := range []string{a, b} {
		move(t, s, id, Action{Kind: "join", On: true})
		move(t, s, id, Action{Kind: "need", Value: "Salewa", Count: 3, On: true})
	}
	move(t, s, a, Action{Kind: "launch"})

	// Non-conflicting concurrent action with stale global revision succeeds!
	staleRev := s.View(a).Revision
	move(t, s, b, Action{Kind: "found", Value: "Salewa", Count: 1})
	v, err := s.Do(a, Action{Kind: "found", Raid: 1, Revision: &staleRev, Value: "Salewa", Count: 2})
	if err != nil {
		t.Fatalf("teammate edit blocked non-conflicting action: %v", err)
	}
	if player(v, a).Needs[0].Count != 3 || player(v, a).Needs[0].Found != 2 {
		t.Fatal("loot counted before exit")
	}

	// Same-player double settle across two devices is still caught!
	settle := Action{Kind: "settle", Value: "Salewa", Count: 1, Raid: 1, Revision: &v.Revision}
	move(t, s, a, settle)
	if _, err := s.Do(a, settle); err == nil {
		t.Fatal("double application from second device")
	}

	// Teammate `b` undoes ONLY `b`'s own action, never touching `a`'s settled Salewa!
	v = move(t, s, b, Action{Kind: "undo"})
	if player(v, a).Needs[0].Count != 2 {
		t.Fatalf("teammate undo touched a's progress: %+v", player(v, a).Needs[0])
	}
	if player(v, b).Needs[0].Found != 0 {
		t.Fatalf("b's own undo did not restore b's found count: %+v", player(v, b).Needs[0])
	}

	// Player `a` can STILL undo their own settle even though `b` acted after them!
	v = move(t, s, a, Action{Kind: "undo"})
	if n := player(v, a).Needs[0]; n.Count != 3 || n.Found != 2 {
		t.Fatalf("a's per-player undo failed: %+v", n)
	}

	// Re-apply settle and verify backup + restore preserves everything.
	curRev := v.Revision
	move(t, s, a, Action{Kind: "settle", Value: "Salewa", Count: 1, Revision: &curRev})
	if err := s.maintain(); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "backup", "*.db"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	dir := t.TempDir()
	if err := os.Rename(files[0], filepath.Join(dir, "shtab.db")); err != nil {
		t.Fatal(err)
	}
	restored, err := openServer(dir, s.admins)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	v = restored.View(a)
	if !v.Admin || !v.Raid.Group || player(v, a).Needs[0].Count != 2 || player(v, b).Needs[0].Count != 3 {
		t.Fatal("lost or misapplied progress on restore")
	}
}

func TestBatchKeysModifiersSettleAllAndQuestBundle(t *testing.T) {
	s, a, _ := squad(t)

	// Structured keys + legacy Keys string sync.
	v := move(t, s, a, Action{Kind: "add_key", Value: "Ключ 206"})
	v = move(t, s, a, Action{Kind: "add_key", Value: "Tarcone"})
	if len(player(v, a).KeyList) != 2 || !strings.Contains(player(v, a).Keys, "Tarcone") {
		t.Fatalf("keys not synced: %+v", player(v, a))
	}
	v = move(t, s, a, Action{Kind: "toggle_key", Value: "Ключ 206"})
	if len(player(v, a).KeyList) != 1 || player(v, a).Keys != "Tarcone" {
		t.Fatalf("toggle_key failed: %+v", player(v, a))
	}

	// Quest bundle adds quest + needs + keys in 1 action.
	v = move(t, s, a, Action{Kind: "add_quest_bundle", Value: "aquarius", On: true})
	pa := player(v, a)
	if len(pa.Tasks) != 1 || pa.Tasks[0] != "aquarius" || len(pa.Needs) == 0 || len(pa.KeyList) < 2 {
		t.Fatalf("add_quest_bundle incomplete: %+v", pa)
	}

	// UNTAR modifiers: conflict rejected, valid combo computes flags & points.
	if _, err := s.Do(a, Action{Kind: "set_modifiers", Raid: 1, Items: []string{"enhanced-secure-container", "kappa-protocol"}}); err == nil {
		t.Fatal("accepted conflicting modifiers")
	}
	v = move(t, s, a, Action{Kind: "set_modifiers", Items: []string{"enhanced-secure-container", "no-flea-market", "lockpicker"}})
	mf := player(v, a).ModifierFlags
	if !mf.FIRPouch || !mf.NoFlea || !mf.Lockpicker || mf.Points != 5 {
		t.Fatalf("unexpected modifier flags: %+v", mf)
	}

	// Atomic batch actions: join + need (non-FIR) + launch + confirm_preset + found both items.
	v, err := s.DoBatch(a, []Action{
		{Kind: "join", Raid: 1, On: true},
		{Kind: "need", Raid: 1, Value: "Болты", Count: 2, On: false},
		{Kind: "launch", Raid: 1},
		{Kind: "confirm_preset", Raid: 1, Value: "all_normal", On: true},
		{Kind: "found", Raid: 1, Value: "Бутылка воды 0.6л", Count: 2},
		{Kind: "found", Raid: 1, Value: "Болты", Count: 2},
	})
	if err != nil {
		t.Fatalf("DoBatch failed: %v", err)
	}
	if len(player(v, a).Exits) == 0 {
		t.Fatal("confirm_preset all_normal confirmed 0 exits")
	}

	// `next` must NOT silently wipe unsettled Found loot!
	v = move(t, s, a, Action{Kind: "next"})
	foundWater := false
	for _, n := range player(v, a).Needs {
		if n.Item == "Бутылка воды 0.6л" && n.Found == 2 {
			foundWater = true
		}
	}
	if !foundWater {
		t.Fatal("next raid wiped unsettled Found loot")
	}

	// Re-launch raid 2 and test settle_all dead with FIRPouch preserving FIR item.
	move(t, s, a, Action{Kind: "launch"})
	v = move(t, s, a, Action{Kind: "settle_all", Value: "dead", On: true})
	for _, n := range player(v, a).Needs {
		if n.FIR && n.Found != 2 {
			t.Fatalf("FIRPouch should keep FIR item found on death: %+v", n)
		}
		if !n.FIR && n.Found != 0 {
			t.Fatalf("non-FIR item should be cleared on death: %+v", n)
		}
	}
	// settle_all survived subtracts remaining found items cleanly.
	v = move(t, s, a, Action{Kind: "settle_all", Value: "survived"})
	for _, n := range player(v, a).Needs {
		if n.Item == "Бутылка воды 0.6л" && (n.Count != 1 || n.Found != 0) {
			t.Fatalf("settle_all survived wrong count: %+v", n)
		}
	}

	// NaN pin coordinate rejected cleanly.
	if _, err := s.Do(a, Action{Kind: "pin", Raid: 2, Value: "Bad", X: math.NaN(), Y: 50}); err == nil {
		t.Fatal("NaN pin coordinate accepted")
	}
}

func radioEvent(t *testing.T, s *server, id string, ev RadioEvent, applied bool) RadioEventResp {
	t.Helper()
	resp, err := s.IngestRadioEvent(id, ev)
	if err != nil || !resp.OK || resp.Applied != applied {
		t.Fatalf("%+v: got %+v, %v; want applied=%v", ev, resp, err, applied)
	}
	return resp
}

func TestRadioRaidLifecycle(t *testing.T) {
	s, a, b := squad(t)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "unknown"}, false)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start"}, false)
	radioEvent(t, s, b, RadioEvent{Type: "hotkey", Hotkey: "car_gone"}, false)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "bigmap", TS: 10}, true)
	radioEvent(t, s, b, RadioEvent{Type: "map_loading", Map: "woods"}, false)
	radioEvent(t, s, b, RadioEvent{Type: "raid_start", Map: "woods"}, false)
	radioEvent(t, s, b, RadioEvent{Type: "hotkey", Hotkey: "dead"}, false)
	if v := s.View(a); v.Raid.Map != "customs" || v.Raid.Group || player(v, b).Joined {
		t.Fatalf("unrelated player changed raid: %+v", v)
	}
	radioEvent(t, s, b, RadioEvent{Type: "raid_start", Map: "customs", TS: 12}, true)
	move(t, s, a, Action{Kind: "need", Value: "Болты", Count: 3})
	move(t, s, a, Action{Kind: "found", Value: "Болты", Count: 2})
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Map: "woods", Outcome: "dead"}, false)
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Outcome: "survived", TS: 20}, true)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs", TS: 21}, false)
	radioEvent(t, s, b, RadioEvent{Type: "raid_end", Outcome: "dead", TS: 30}, true)
	radioEvent(t, s, b, RadioEvent{Type: "raid_end", Outcome: "survived", TS: 31}, false)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs", TS: 10}, false)
	v := s.View(a)
	if !v.Raid.Group || player(v, a).Status != "out" || player(v, b).Status != "dead" || !v.CanUndo {
		t.Fatalf("lost individual outcomes: %+v", v)
	}
	radioEvent(t, s, a, RadioEvent{Type: "map_loading", Map: "woods", TS: 40}, true)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "woods", TS: 41}, true)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "woods", TS: 41}, false)
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Outcome: "dead", TS: 20}, false)
	v = s.View(a)
	if v.Raid.Number != 2 || !v.Raid.Active || v.Raid.Map != "woods" || v.Raid.Group || player(v, b).Joined ||
		v.CanUndo || player(v, a).Status != "alive" || player(v, a).Needs[0].Found != 2 {
		t.Fatalf("bad next raid state: %+v", v)
	}
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Outcome: "runthrough", TS: 60}, true)
	if player(s.View(a), a).Status != "run" {
		t.Fatal("run-through was counted as an extraction")
	}
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "woods", TS: 70}, true)
	if s.View(a).Raid.Number != 3 {
		t.Fatal("second run on the same map reused the previous raid")
	}
}

func TestRadioGPSAndRally(t *testing.T) {
	s, a, _ := squad(t)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "factory"}, true)
	rally := RadioEvent{Type: "hotkey", Hotkey: "rally_pin", TS: 100}
	radioEvent(t, s, a, rally, false)
	for _, m := range []string{"unknown", "woods"} {
		radioEvent(t, s, a, RadioEvent{Type: "position", Map: m}, false)
		radioEvent(t, s, a, RadioEvent{Type: "hotkey", Map: m, Hotkey: "dead"}, false)
	}
	radioEvent(t, s, a, RadioEvent{Type: "position", X: 500}, false)
	radioEvent(t, s, a, RadioEvent{Type: "position", X: 77, Z: -64.5, TS: 90}, true)
	pos := s.View(a).Positions[a]
	if !pos.HasMapXY || pos.MapX != 100 || pos.MapY != 0 || pos.Yaw != 270 {
		t.Fatalf("factory corner/direction: %+v", pos)
	}
	radioEvent(t, s, a, RadioEvent{Type: "position", HasMapXY: true, MapX: 26, MapY: 72, Yaw: 135, TS: 95}, true)
	radioEvent(t, s, a, RadioEvent{Type: "position", TS: 91}, false)
	radioEvent(t, s, a, rally, true)
	radioEvent(t, s, a, rally, false)
	rally.TS += 200
	radioEvent(t, s, a, rally, false)
	v := s.View(a)
	if v.Positions[a].Yaw != 135 || len(v.Raid.Pins) != 1 || v.Raid.Pins[0].X != 26 || v.Raid.Pins[0].Y != 72 {
		t.Fatalf("incorrect preprojected position/rally: %+v", v)
	}
	radioEvent(t, s, a, RadioEvent{Type: "hotkey", Hotkey: "dead"}, true)
	if len(s.View(a).Positions) != 0 {
		t.Fatal("dead player's GPS still visible")
	}
}

func TestRadioManualExitsWithoutCalibration(t *testing.T) {
	s, a, _ := squad(t)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "end-of-the-line"}, true)
	radioEvent(t, s, a, RadioEvent{Type: "position", X: 10, Z: 20}, false)
	radioEvent(t, s, a, RadioEvent{Type: "position", HasMapXY: true, MapX: 22, MapY: 33}, false)
	radioEvent(t, s, a, RadioEvent{Type: "hotkey", Hotkey: "rally_pin", HasMapXY: true, MapX: 22, MapY: 33}, false)
	move(t, s, a, Action{Kind: "addExit", Extra: "normal", Value: "Из игры"})
	v := move(t, s, a, Action{Kind: "confirm", Value: "Из игры", On: true})
	if s.Catalog().location(v.Raid.Map).Bounds != nil || len(v.Positions) != 0 || len(v.Raid.Pins) != 0 ||
		!strings.Contains(v.Plan[0], "Из игры") {
		t.Fatalf("unexpected uncalibrated map guidance: %+v", v)
	}
}

func TestUndoPreservesRadioAndTeamEdits(t *testing.T) {
	s, a, b := squad(t)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	radioEvent(t, s, b, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	move(t, s, a, Action{Kind: "goal", Value: "Первая"})
	move(t, s, a, Action{Kind: "goal", Value: "Вторая"})
	radioEvent(t, s, a, RadioEvent{Type: "quest_completed", QuestID: "aquarius"}, true)
	radioEvent(t, s, b, RadioEvent{Type: "hotkey", Hotkey: "dead"}, true)
	rev := s.View(a).Revision
	undo := Action{Kind: "undo", Raid: 1, Revision: &rev}
	v := move(t, s, a, undo)
	if player(v, a).Goal != "Первая" || len(player(v, a).Done) != 1 || player(v, b).Status != "dead" {
		t.Fatalf("undo discarded radio edits: %+v", v)
	}
	if _, err := s.Do(a, undo); err == nil {
		t.Fatal("same undo button rolled back a second change")
	}
	move(t, s, a, Action{Kind: "pin", Value: "Точка А"})
	move(t, s, b, Action{Kind: "pin", Value: "Точка Б"})
	v = move(t, s, a, Action{Kind: "undo"})
	if len(v.Raid.Pins) != 1 || v.Raid.Pins[0].Owner != b {
		t.Fatalf("wrong pin removed: %+v", v.Raid.Pins)
	}
}

func TestExitOverrideResetPreservesClosures(t *testing.T) {
	s, a, _ := squad(t)
	move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "addExit", Value: "Личный", Extra: "normal"})
	move(t, s, a, Action{Kind: "confirm", Value: "Личный", On: true})
	name := s.View(a).Raid.Exits[0].Name
	move(t, s, a, Action{Kind: "closeExit", Value: name, On: true})
	v := move(t, s, a, Action{Kind: "remove_exit_override", Value: "Личный"})
	if !v.Raid.Exits[0].Closed || len(player(v, a).Exits) != 0 {
		t.Fatalf("reopened another exit or kept stale confirmations: %+v", v)
	}
}

func TestSavedExitsRefreshedOnLoadAndUndo(t *testing.T) {
	s, a, _ := squad(t)
	move(t, s, a, Action{Kind: "map", Value: "end-of-the-line"})
	move(t, s, a, Action{Kind: "addExit", Extra: "normal", Value: "Свой выход"})
	move(t, s, a, Action{Kind: "closeExit", Value: "Свой выход", On: true})
	legacy := s.state
	legacy.Raid.Exits = append(legacy.Raid.Exits, Exit{Name: "Западный туннель", Kind: "normal", HasPos: true})
	legacy.Positions = map[string]PlayerPos{a: {Map: legacy.Raid.Map, HasMapXY: true}}
	old, err := json.Marshal(legacy)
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
	if _, err := s.db.Exec("INSERT INTO undo_history(actor,raid,snapshot,created) VALUES(?,?,?,?)", a, legacy.Raid.Number, old, 1); err != nil {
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
	for _, v := range []State{reopened.View(a), move(t, reopened, a, Action{Kind: "undo"})} {
		if len(v.Positions) != 0 || len(v.Raid.Exits) != 1 || v.Raid.Exits[0].Name != "Свой выход" || !v.Raid.Exits[0].Closed {
			t.Fatalf("bad migration: %+v", v)
		}
	}
}

func TestRadioHotkeysUseCurrentExitConditions(t *testing.T) {
	s, a, _ := squad(t)
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	for _, kind := range []string{"normal", "car", "un"} {
		move(t, s, a, Action{Kind: "addExit", Value: kind, Extra: kind})
		move(t, s, a, Action{Kind: "confirm", Value: kind, On: true})
	}
	plan := RadioEvent{Type: "hotkey", Hotkey: "plan_b"}
	if resp := radioEvent(t, s, a, plan, false); resp.Message != "План Б: car" {
		t.Fatal(resp.Message)
	}
	radioEvent(t, s, a, RadioEvent{Type: "hotkey", Hotkey: "car_gone"}, true)
	if resp := radioEvent(t, s, a, plan, false); resp.Message != "План Б: un" {
		t.Fatal(resp.Message)
	}
	radioEvent(t, s, a, RadioEvent{Type: "hotkey", Hotkey: "un_hostile"}, true)
	if resp := radioEvent(t, s, a, plan, false); strings.Contains(resp.Message, "План Б:") {
		t.Fatal(resp.Message)
	}
}

func TestClearLastKey(t *testing.T) {
	s, a, _ := squad(t)
	for _, action := range []Action{{Kind: "remove_key", Value: "206"}, {Kind: "toggle_key", Value: "206"}, {Kind: "keys"}} {
		move(t, s, a, Action{Kind: "add_key", Value: "206"})
		p := player(move(t, s, a, action), a)
		if len(p.KeyList) != 0 || p.Keys != "" {
			t.Fatalf("%s restored a deleted key: %+v", action.Kind, p)
		}
	}
}

func TestQuestionWithQuestTitle(t *testing.T) {
	s, _, _ := squad(t)
	hits := s.evidence("Что проверять перед выполнением «По коням», если машина уехала?")
	if len(hits) == 0 || hits[0].Title != "По коням" || !strings.Contains(hits[0].Text, "кордон") {
		t.Fatalf("missing quest instructions: %v", hits)
	}
	hits = s.evidence("Кратко в одну строку: сколько аптечек Salewa с галкой сдать Терапевту по «Дефициту» в обычном PvP?")
	if len(hits) != 1 || hits[0].Title != "Дефицит" || !strings.Contains(hits[0].Text, "3 Salewa") {
		t.Fatalf("missing inflected quest title or unrelated sources: %v", hits)
	}
}

func TestPrivatePortalMiniAppRadioAndAdmin(t *testing.T) {
	s, a, b := squad(t)
	s.botToken = "123456:TEST-BOT-TOKEN"
	s.SetBotUsername("my_custom_eft_bot")
	h := s.handler()

	request := func(method, path, body, origin, bearer string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://eft.test/api/"+path, strings.NewReader(body))
		if method == "POST" {
			req.Header.Set("Content-Type", "application/json")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// /api/me returns 200 (never 401!) with dynamic botUsername.
	meAnon := request("GET", "me", "", "", "", nil)
	if meAnon.Code != 200 || !strings.Contains(meAnon.Body.String(), `"authenticated":false`) || !strings.Contains(meAnon.Body.String(), `"my_custom_eft_bot"`) {
		t.Fatalf("unexpected /api/me anon: %d %s", meAnon.Code, meAnon.Body.String())
	}
	if request("GET", "state", "", "", "", nil).Code != 401 {
		t.Fatal("anonymous read")
	}

	// Telegram Mini App initData login (zero codes!).
	initData := signMiniAppInitData(s.botToken, 99, "Ветер", time.Now())
	bodyBytes, _ := json.Marshal(map[string]string{"initData": initData})
	tgLogin := request("POST", "auth/telegram", string(bodyBytes), "", "", nil)
	if tgLogin.Code != 200 {
		t.Fatalf("telegram mini app auth failed: %d %s", tgLogin.Code, tgLogin.Body.String())
	}
	adminCookie := tgLogin.Result().Cookies()[0]

	// Unenrolled TG user gets 403 on Mini App auth.
	strangerInit := signMiniAppInitData(s.botToken, 777777, "Stranger", time.Now())
	strangerBody, _ := json.Marshal(map[string]string{"initData": strangerInit})
	if got := request("POST", "auth/telegram", string(strangerBody), "", "", nil).Code; got != 403 {
		t.Fatalf("expected 403 for unenrolled TG user, got %d", got)
	}

	// Pair code login + replay rejection + cross-origin protection.
	code, _ := s.Pair(a)
	body := `{"code":"` + code + `"}`
	w := request("POST", "login", body, "", "", nil)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	c := w.Result().Cookies()[0]
	update := request("GET", "changes?since=0&ai=true", "", "", "", c)
	var latest State
	if update.Code != 200 || json.Unmarshal(update.Body.Bytes(), &latest) != nil || latest.Me != a || latest.Revision != s.View(a).Revision {
		t.Fatal("late listener missed current squad state")
	}
	if request("GET", "changes?since=0&ai=false", "", "", "", nil).Code != 401 {
		t.Fatal("anonymous subscription")
	}
	if request("POST", "login", body, "", "", nil).Code != 401 {
		t.Fatal("replay")
	}
	action := `{"kind":"join","raid":1,"on":true}`
	if request("POST", "action", action, "https://other.invalid", "", c).Code != 403 {
		t.Fatal("cross-origin action")
	}
	if request("POST", "action", action, "http://eft.test", "", c).Code != 200 || !player(s.View(a), a).Joined {
		t.Fatal("authenticated user not enrolled in raid")
	}

	// Per-player Radio Token + live GPS position + hotkeys via Bearer auth!
	rtResp := request("POST", "radio/token", `{}`, "", "", adminCookie)
	if rtResp.Code != 200 {
		t.Fatalf("mint radio token: %d %s", rtResp.Code, rtResp.Body.String())
	}
	var rt struct{ Token string }
	json.Unmarshal(rtResp.Body.Bytes(), &rt)
	if rt.Token == "" {
		t.Fatal("empty radio token")
	}
	if request("POST", "radio/event", `{"type":"raid_start","map":"customs"}`, "", "bad-token", nil).Code != 401 {
		t.Fatal("accepted invalid bearer token")
	}
	for _, label := range []string{"v2.6.0:auto", "", "v2.6.0", "not a version"} {
		r := request("POST", "radio/event", fmt.Sprintf(`{"type":"heartbeat","label":%q}`, label), "", rt.Token, nil)
		own, other := player(s.View(a), a), player(s.View(b), a)
		if r.Code != 200 || !own.RadioOnline || own.RadioAuto != (label == "v2.6.0:auto") ||
			(own.RadioVersion == "v2.6.0") != strings.HasPrefix(label, "v2.") || other.RadioVersion != "" || other.RadioAuto {
			t.Fatalf("incorrect radio status for %q: own=%+v other=%+v", label, own, other)
		}
	}
	if r := request("POST", "radio/event", `{"type":"map_loading","map":"bigmap"}`, "", rt.Token, nil); r.Code != 200 {
		t.Fatalf("radio map_loading: %d %s", r.Code, r.Body.String())
	}
	if s.View(a).Raid.Map != "customs" {
		t.Fatalf("expected map customs, got %s", s.View(a).Raid.Map)
	}
	if r := request("POST", "radio/event", `{"type":"raid_start"}`, "", rt.Token, nil); r.Code != 200 || !s.View(a).Raid.Active {
		t.Fatalf("radio raid_start failed: %d %s", r.Code, r.Body.String())
	}
	// A raw position includes world yaw; rotate it once for the map image.
	if r := request("POST", "radio/event", `{"type":"position","map":"customs","x":163,"y":2.5,"z":-35,"yaw":90,"floor":"Ground"}`, "", rt.Token, nil); r.Code != 200 {
		t.Fatalf("radio position failed: %d %s", r.Code, r.Body.String())
	}
	pos, ok := s.View(a).Positions[a]
	if !ok || !pos.HasMapXY || pos.MapX != 50 || pos.MapY != 50 || pos.Yaw != 270 {
		t.Fatalf("unexpected projected position: %+v", pos)
	}
	if !player(s.View(a), a).RadioOnline {
		t.Fatal("expected RadioOnline=true after radio event")
	}
	// Hotkey rally_pin drops a pin at the player's latest GPS coordinates!
	if r := request("POST", "radio/event", `{"type":"hotkey","hotkey":"rally_pin"}`, "", rt.Token, nil); r.Code != 200 {
		t.Fatalf("hotkey rally_pin failed: %d %s", r.Code, r.Body.String())
	}
	if pins := s.View(a).Raid.Pins; len(pins) != 1 || pins[0].Kind != "rally" {
		t.Fatalf("expected rally pin, got %+v", pins)
	}

	// /api/modifiers and /api/cultist endpoints work.
	if mResp := request("GET", "modifiers", "", "", "", adminCookie); mResp.Code != 200 || !strings.Contains(mResp.Body.String(), "no-flea-market") {
		t.Fatalf("modifiers endpoint failed: %d %s", mResp.Code, mResp.Body.String())
	}
	if cResp := request("GET", "cultist", "", "", "", adminCookie); cResp.Code != 200 || !strings.Contains(cResp.Body.String(), "400000") {
		t.Fatalf("cultist endpoint failed: %d %s", cResp.Code, cResp.Body.String())
	}

	// Admin wipe resets progress & bumps seasonId while preserving squad members & sessions!
	move(t, s, a, Action{Kind: "need", Value: "Salewa", Count: 3, On: true})
	wipeResp := request("POST", "admin/wipe", `{"confirm":true}`, "", "", adminCookie)
	if wipeResp.Code != 200 {
		t.Fatalf("wipe failed: %d %s", wipeResp.Code, wipeResp.Body.String())
	}
	wiped := s.View(a)
	if wiped.SeasonID != 2 || len(wiped.Players) != 2 || len(player(wiped, a).Needs) != 0 || wiped.Raid.Active {
		t.Fatalf("unexpected post-wipe state: %+v", wiped)
	}

	// Admin kick removes buddy cleanly.
	kickBody := fmt.Sprintf(`{"playerId":%q}`, b)
	if kr := request("POST", "admin/kick", kickBody, "", "", adminCookie); kr.Code != 200 || len(s.View(a).Players) != 1 {
		t.Fatalf("kick failed: %d %s", kr.Code, kr.Body.String())
	}

	// Logout revokes cookie.
	request("POST", "logout", "{}", "", "", c)
	if request("GET", "state", "", "", "", c).Code != 401 {
		t.Fatal("logout did not revoke session")
	}

	// Rate limiter stops brute-force on /api/login.
	hit429 := false
	for i := 0; i < 20; i++ {
		if request("POST", "login", `{"code":"BOGUSCODE123456"}`, "", "", nil).Code == 429 {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("login rate limiter did not trigger")
	}
}

func TestControlSocketStaleCleanupAndEvents(t *testing.T) {
	s, lead, _ := squad(t)
	sockPath := controlSocketPath(s.dir)
	// Pre-create a stale file/socket path to verify control() recovers cleanly.
	if err := os.WriteFile(sockPath, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	// Remove non-socket dummy only on non-Windows; on Windows Lstat handles it.
	if err := os.Remove(sockPath); err != nil {
		t.Fatal(err)
	}
	if err := s.control(ctx, &wg); err != nil {
		t.Fatalf("control listen failed: %v", err)
	}
	defer func() {
		cancel()
		wg.Wait()
	}()

	c, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial control socket: %v", err)
	}
	fmt.Fprintln(c, `event {"type":"map_loading","map":"woods"}`)
	respBytes, err := io.ReadAll(c)
	c.Close()
	if err != nil {
		t.Fatal(err)
	}
	var resp RadioEventResp
	if err := json.Unmarshal(respBytes, &resp); err != nil || !resp.OK || !resp.Applied {
		t.Fatalf("unexpected socket event response: %v %s", err, string(respBytes))
	}
	if s.View(lead).Raid.Map != "woods" {
		t.Fatalf("expected map woods from control.sock event, got %s", s.View(lead).Raid.Map)
	}
}

func TestPortalLinkFlexibleDomains(t *testing.T) {
	dir := t.TempDir()
	// Fallback works for named Cloudflare Tunnel / Tailscale domains.
	if got := portalLink("https://shtab.example.com", dir); got != "https://shtab.example.com" {
		t.Fatalf("fallback failed: %s", got)
	}
	// Custom HTTPS public-url file (not restricted to .trycloudflare.com anymore!).
	if err := os.WriteFile(filepath.Join(dir, "public-url"), []byte("https://helper.tail1234.ts.net/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := portalLink("http://localhost:8765", dir); got != "https://helper.tail1234.ts.net" {
		t.Fatalf("custom https public-url rejected: %s", got)
	}
	if got := portalLink("https://shtab.example.com/", dir); got != "https://shtab.example.com" {
		t.Fatalf("configured HTTPS shadowed by old address: %s", got)
	}
	// Rejects URLs with embedded credentials.
	if err := os.WriteFile(filepath.Join(dir, "public-url"), []byte("https://user:pass@evil.example/"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := portalLink("http://localhost:8765", dir); got != "http://localhost:8765" {
		t.Fatalf("accepted URL with userinfo: %s", got)
	}
}

func TestMCPReadOnlyAndAliases(t *testing.T) {
	s, _, _ := squad(t)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"raid_brief"}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"invite"}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"map_guides","arguments":{"map":"streets"}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"map_guides","arguments":{"map":"nonexistent-map"}}}
`)
	var out bytes.Buffer
	s.mcp(in, &out)
	d := json.NewDecoder(&out)
	for _, want := range []string{"2025-06-18", "Ветер", "Неизвестный инструмент", "Улицы Таркова", `"isError":true`} {
		var msg json.RawMessage
		if err := d.Decode(&msg); err != nil || !strings.Contains(string(msg), want) {
			t.Fatalf("want %q, got err=%v msg=%s", want, err, msg)
		}
	}
	if err := d.Decode(new(any)); err != io.EOF {
		t.Fatal("responded to notification")
	}
}

func TestSquadNeedSearchAliasesAndPinFloor(t *testing.T) {
	s, lead, buddy := squad(t)
	move(t, s, lead, Action{Kind: "join", On: true})
	move(t, s, lead, Action{Kind: "need", Value: "Аптечка Salewa", Count: 2, On: true})
	move(t, s, lead, Action{Kind: "need", Value: "Gas analyzer", Count: 3, On: true})
	move(t, s, buddy, Action{Kind: "need", Value: "Secure Flash drive", Count: 2, On: true})
	move(t, s, buddy, Action{Kind: "need", Value: "Morphine injector", Count: 4, On: true})
	move(t, s, lead, Action{Kind: "need", Value: "Spark plug", Count: 1, On: true})

	cases := []struct {
		query string
		want  string
	}{
		{"Салева", "Аптечка Salewa → Ветер"},
		{"Salewa", "Аптечка Salewa → Ветер"},
		{"Газоанализатор", "Gas analyzer → Ветер"},
		{"газан", "Gas analyzer → Ветер"},
		{"Флешка", "Secure Flash drive → Дым"},
		{"флэшка", "Secure Flash drive → Дым"},
		{"Морфий", "Morphine injector → Дым"},
		{"Свеча", "Spark plug → Ветер"},
	}
	for _, tc := range cases {
		hits := s.Search(tc.query)
		found := false
		for _, h := range hits {
			if h.Title == tc.want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Search(%q) did not include squad need %q; got %+v", tc.query, tc.want, hits)
		}
	}

	// Ensure unrelated query does not spuriously match squad needs.
	for _, h := range s.Search("Газоанализатор") {
		if strings.Contains(h.Title, "Salewa") || strings.Contains(h.Title, "Flash") {
			t.Errorf("Search(Газоанализатор) matched unrelated need: %+v", h)
		}
	}

	// Verify manual pin preserves floor tag passed via Action.Items[0].
	v := move(t, s, lead, Action{Kind: "pin", Value: "Враг наверху", Extra: "enemy", X: 42.5, Y: 61.0, Items: []string{"2 этаж"}})
	if len(v.Raid.Pins) != 1 || v.Raid.Pins[0].Floor != "2 этаж" || v.Raid.Pins[0].Kind != "enemy" {
		t.Fatalf("expected pin with floor '2 этаж' and kind 'enemy', got %+v", v.Raid.Pins)
	}
}
