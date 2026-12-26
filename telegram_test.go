package main

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestTelegramGroupVisibility(t *testing.T) {
	for _, c := range []tgChat{
		{ID: -42, Type: "supergroup", Username: "public"},
		{ID: -42, Type: "supergroup", Aliases: []string{"alternate"}},
		{ID: -42, Type: "supergroup", Linked: -100},
		{ID: -42, Type: "channel"},
		{ID: 42, Type: "private"},
	} {
		if c.privateGroup() {
			t.Errorf("unsafe squad chat accepted: %+v", c)
		}
	}
	if !(tgChat{ID: -42, Type: "supergroup"}).privateGroup() {
		t.Error("closed supergroup rejected")
	}
}

func TestTelegramOldFindingCannotSettleDifferentItem(t *testing.T) {
	s := State{Me: "a", Revision: 51, Raid: Raid{Number: 37, Active: true}, Players: []Player{
		{ID: "a", Joined: true, Needs: []Need{{Item: "Ключ", Count: 1, Found: 1}, {Item: "Бинт", Count: 2, Found: 1}}},
	}}
	p := tgNeeds(s, true, 0)
	var click string
	for _, row := range p.rows {
		for _, button := range row {
			if strings.Contains(button.Text, "Ключ") && strings.HasPrefix(button.Text, "Вынес") {
				click = button.Data
			}
		}
	}
	if op, _ := tgOperation(s, click); op == "" {
		t.Fatal("could not settle a current finding")
	}
	if err := s.apply(Catalog{}, "a", false, Action{Raid: 37, Kind: "settle", Value: "Ключ", Count: 1}); err != nil {
		t.Fatal(err)
	}
	s.Revision++
	if op, _ := tgOperation(s, click); op != "" {
		t.Error("a repeated click can settle the next item")
	}
	s.Revision--
	s.Raid.Number++
	if op, _ := tgOperation(s, click); op != "" {
		t.Error("old finding accepted in a different raid")
	}
}

func TestTelegramClipUTF16(t *testing.T) {
	prefix := strings.Repeat("я", 4095)
	text := tgClip(prefix+"\U00010400", 4096)
	if !utf8.ValidString(text) || len(utf16.Encode([]rune(text))) > 4096 || !strings.HasPrefix(text, prefix) {
		t.Fatal("Telegram text lost its prefix or exceeded its UTF-16 limit")
	}
}
