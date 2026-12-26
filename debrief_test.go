package main

import (
	"strings"
	"testing"
)

func checkDebrief(t *testing.T, v State, want, absent []string) {
	t.Helper()
	text := strings.Join(v.After, "\n")
	for _, part := range want {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q in %q", part, text)
		}
	}
	for _, part := range absent {
		if strings.Contains(text, part) {
			t.Errorf("unexpected %q in %q", part, text)
		}
	}
}

func TestDebriefPersonalProgressAndSettlement(t *testing.T) {
	s, a, b := squad(t)
	move(t, s, a, Action{Kind: "done", Value: "mole", On: true})
	move(t, s, a, Action{Kind: "need", Value: "Салева", Count: 3, On: true})
	move(t, s, a, Action{Kind: "task", Value: "shortage", On: true})
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	radioEvent(t, s, a, RadioEvent{Type: "quest_started", QuestID: "debut"}, true)
	move(t, s, a, Action{Kind: "found", Value: "Салева", Count: 2})
	v := move(t, s, a, Action{Kind: "found", Value: "Салева", Count: 3})
	if v.After != nil {
		t.Fatalf("unfinished raid: %v", v.After)
	}
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Outcome: "survived"}, true)
	v = s.View(a)
	checkDebrief(t, v, []string{"Рейд №1 · " + s.cat.location("customs").Name + " · вышел", "Проба пера", "Салева ×3", "FIR"}, []string{"Зачтено", "Спасение крота"})
	if other := s.View(b); other.After != nil || player(other, a).Debrief != nil {
		t.Fatal("leaked a personal debrief to another member")
	}
	// Quest notifications and hand-ins can arrive after the personal exit.
	radioEvent(t, s, a, RadioEvent{Type: "quest_completed", QuestID: "shortage"}, true)
	radioEvent(t, s, a, RadioEvent{Type: "quest_failed", QuestID: "debut"}, true)
	move(t, s, a, Action{Kind: "task", Value: "first-in-line", On: true})
	v = move(t, s, a, Action{Kind: "next"})
	checkDebrief(t, v, []string{"Рейд №1", "Выполнено: Дефицит", "Провалено: Проба пера", "Дальше: Первый в очереди"}, []string{"Зачтено", "Спасение крота"})
	move(t, s, a, Action{Kind: "map", Value: "woods"})
	v = move(t, s, a, Action{Kind: "settle", Value: "Салева", Count: 1})
	checkDebrief(t, v, []string{s.cat.location("customs").Name, "Зачтено: Салева ×1", "Ещё нужно по списку: Салева ×2 с FIR"}, []string{"Салева ×3"})
	v = move(t, s, a, Action{Kind: "settle", Value: "Салева", Count: 2})
	checkDebrief(t, v, []string{"Зачтено: Салева ×3"}, []string{"FIR", "Ещё нужно", "потери"})
	if v = move(t, s, a, Action{Kind: "launch"}); v.After != nil {
		t.Fatalf("old result during new raid: %v", v.After)
	}
}

func TestDebriefAdminUndoAndCorrections(t *testing.T) {
	s, admin, b := squad(t)
	move(t, s, admin, Action{Kind: "join", On: true})
	move(t, s, admin, Action{Kind: "launch"})
	move(t, s, b, Action{Kind: "done", Value: "mole", On: true})
	move(t, s, b, Action{Kind: "need", Value: "Болты", Count: 2})
	move(t, s, b, Action{Kind: "found", Value: "Болты", Count: 2}) // automatic late join
	move(t, s, b, Action{Kind: "done", Value: "shortage", On: true})
	v := move(t, s, admin, Action{Kind: "status", Target: b, Value: "dead"})
	if v.After != nil || player(v, b).Debrief != nil {
		t.Fatal("admin received target's report")
	}
	checkDebrief(t, s.View(b), []string{"погиб", "Возможные потери: Болты ×2", "Выполнено: Дефицит"}, []string{"Спасение крота"})
	move(t, s, b, Action{Kind: "settle", Value: "Болты", Count: 1})
	radioEvent(t, s, b, RadioEvent{Type: "quest_completed", QuestID: "debut"}, true)
	move(t, s, admin, Action{Kind: "undo"})
	if v = s.View(b); v.After != nil || player(v, b).Status != "alive" {
		t.Fatalf("admin undo left a death report: %v", v.After)
	}
	radioEvent(t, s, b, RadioEvent{Type: "hotkey", Hotkey: "dead"}, true)
	checkDebrief(t, s.View(b), []string{"погиб", "Зачтено: Болты ×1", "Возможные потери: Болты ×1", "Проба пера"}, nil)
	v = move(t, s, b, Action{Kind: "undo"})
	checkDebrief(t, v, []string{"погиб", "Возможные потери: Болты ×2", "Проба пера"}, []string{"Зачтено"})
	v = move(t, s, b, Action{Kind: "status", Value: "alive"})
	if v.After != nil {
		t.Fatalf("manual correction left a report: %v", v.After)
	}
	v = move(t, s, b, Action{Kind: "status", Value: "run"})
	checkDebrief(t, v, []string{"пробежка", "Болты ×2"}, []string{"погиб", "потери", "Зачтено"})
	v = move(t, s, b, Action{Kind: "settle_all", Value: "survived"})
	checkDebrief(t, v, []string{"вышел", "Зачтено: Болты ×2"}, []string{"Проверь", "Ещё нужно"})
	if _, err := s.WipeSeason(admin); err != nil {
		t.Fatal(err)
	}
	if v = s.View(b); v.After != nil || player(v, b).Debrief != nil {
		t.Fatal("report survived a season wipe")
	}
}

func TestDebriefUnmarkedAndCarryOver(t *testing.T) {
	s, a, _ := squad(t)
	move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "need", Value: "Провод", Count: 4})
	move(t, s, a, Action{Kind: "launch"})
	move(t, s, a, Action{Kind: "found", Value: "Провод", Count: 3})
	move(t, s, a, Action{Kind: "next"})
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := openServer(s.dir, s.admins)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.db.Close()
	checkDebrief(t, restored.View(a), []string{"исход не отмечен", "Провод ×3"}, []string{"Зачтено", "потери"})
	move(t, restored, a, Action{Kind: "launch"})
	move(t, restored, a, Action{Kind: "found", Value: "Провод", Count: 4})
	v := move(t, restored, a, Action{Kind: "settle_all", Value: "survived"})
	checkDebrief(t, v, []string{"Рейд №2", "Зачтено: Провод ×1"}, []string{"Провод ×4", "Ещё нужно"})
}

func TestDebriefCorrectMistakenDeath(t *testing.T) {
	s, a, _ := squad(t)
	move(t, s, a, Action{Kind: "join", On: true})
	move(t, s, a, Action{Kind: "need", Value: "Салева", Count: 3, On: true})
	move(t, s, a, Action{Kind: "launch"})
	move(t, s, a, Action{Kind: "found", Value: "Салева", Count: 3})
	v := move(t, s, a, Action{Kind: "settle_all", Value: "dead"})
	checkDebrief(t, v, []string{"Возможные потери (проверь FIR): Салева ×3"}, []string{"Зачтено"})
	move(t, s, a, Action{Kind: "status", Value: "out"})
	v = move(t, s, a, Action{Kind: "found", Value: "Салева", Count: 3})
	checkDebrief(t, v, []string{"вышел", "FIR"}, []string{"потери", "Салева ×6", "Зачтено"})
	v = move(t, s, a, Action{Kind: "settle_all", Value: "survived"})
	checkDebrief(t, v, []string{"Зачтено: Салева ×3"}, []string{"потери", "FIR", "Ещё нужно"})
}

func TestDebriefRadioLateJoinAndUnverifiedPouch(t *testing.T) {
	s, a, b := squad(t)
	move(t, s, b, Action{Kind: "set_modifiers", Items: []string{"enhanced-secure-container"}})
	move(t, s, b, Action{Kind: "need", Value: "Вода", Count: 2, On: true})
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	radioEvent(t, s, b, RadioEvent{Type: "raid_start", Map: "customs"}, true)
	move(t, s, b, Action{Kind: "found", Value: "Вода", Count: 2})
	radioEvent(t, s, b, RadioEvent{Type: "raid_end", Outcome: "mia"}, true)
	v := move(t, s, b, Action{Kind: "settle_all", Value: "dead", On: true})
	checkDebrief(t, v, []string{"пропал без вести", "Возможные потери", "проверь FIR", "Вода ×2"}, []string{"Зачтено"})
	radioEvent(t, s, a, RadioEvent{Type: "raid_end", Outcome: "runthrough"}, true)
	checkDebrief(t, s.View(a), []string{"пробежка"}, []string{"Вода"})
	radioEvent(t, s, a, RadioEvent{Type: "raid_start", Map: "woods"}, true)
	v = move(t, s, b, Action{Kind: "settle", Value: "Вода", Count: 1})
	checkDebrief(t, v, []string{"Рейд №1", "Зачтено: Вода ×1", "проверь FIR): Вода ×1"}, []string{"Вода ×2"})
}
