package main

import (
	"strings"
	"testing"
)

func TestRouteVisitIsSharedScopedAndReversible(t *testing.T) {
	s, a, b := squad(t)
	move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, b, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "map", Value: "customs"})
	move(t, s, a, Action{Kind: "pin", Extra: "rally", Value: "Мост", X: 40, Y: 30})
	move(t, s, b, Action{Kind: "pin", Extra: "quest", Value: "Цистерна", X: 43, Y: 26})
	v := move(t, s, a, Action{Kind: "launch"})
	if len(v.Route) < 2 || v.Route[0].ID == "" || v.Route[1].ID == "" || !strings.Contains(voiceBrief(v, "куда идти дальше"), "Мост") {
		t.Fatalf("missing rally: %+v", v.Route)
	}
	visit := Action{Kind: "visit", Value: v.Route[0].ID, On: true, Raid: v.Raid.Number}
	move(t, s, a, visit)
	v = s.View(b)
	if !v.Route[0].Visited || !strings.Contains(voiceBrief(v, "следующая точка"), "Цистерна") {
		t.Fatalf("did not advance: %+v", v.Route)
	}
	if _, err := s.Do(b, visit); err == nil {
		t.Fatal("stale visit advanced again")
	}
	move(t, s, b, Action{Kind: "goal", Value: "Собрать аптечки"})
	v = move(t, s, a, Action{Kind: "undo"})
	if nextStop(v.Route) != 0 || player(v, b).Goal != "Собрать аптечки" {
		t.Fatal("undo lost route or teammate change")
	}
	move(t, s, b, visit)
	v = move(t, s, a, Action{Kind: "next"})
	if len(v.Raid.Visited) != 0 {
		t.Fatal("visit survived the raid boundary")
	}
}
