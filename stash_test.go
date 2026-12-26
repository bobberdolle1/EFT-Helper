package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestStashImageBounds(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 2, 1))
	img.SetGray(1, 0, color.Gray{Y: 240})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pic, err := stashDecode(buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte("P5\n6 3\n255\n"), bytes.Repeat([]byte{255, 255, 255, 0, 0, 0}, 3)...)
	if pgm := stashPGM(pic); !bytes.Equal(pgm, want) {
		t.Fatalf("expected enlarged dark-on-white text, got %q", pgm)
	}
	if _, err := stashDecode(buf.Bytes(), "image/jpeg"); err == nil {
		t.Fatal("accepted PNG with JPEG content type")
	}
	// Valid IHDR with no corresponding pixel data. Reject on dimensions alone.
	raw := buf.Bytes()
	binary.BigEndian.PutUint32(raw[16:], 4096)
	binary.BigEndian.PutUint32(raw[20:], 4096)
	binary.BigEndian.PutUint32(raw[29:], crc32.ChecksumIEEE(raw[12:29]))
	if _, err := stashDecode(raw, "image/png"); err == nil || !strings.Contains(err.Error(), "большой кадр") {
		t.Fatalf("did not reject dimensions before decode: %v", err)
	}
	buf.Reset()
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	if pic, err := stashDecode(buf.Bytes(), "image/jpeg"); err != nil || pic.Bounds() != img.Bounds() {
		t.Fatalf("JPEG failed: %v", err)
	}
}

func TestStashUploadLimits(t *testing.T) {
	s := &server{idx: &index{}}
	s.idx.current.Store(&catalogSnapshot{})
	for _, tc := range []struct {
		media string
		size  int
		code  int
	}{
		{"image/gif", 1, 415},
		{"image/png", stashMaxBytes + 1, 413},
		{"image/jpeg", 1, 422},
	} {
		r := httptest.NewRequest("POST", "/api/stash", bytes.NewReader(make([]byte, tc.size)))
		r.Header.Set("Content-Type", tc.media)
		r.ContentLength = -1 // A chunked body still has to respect the limit.
		w := httptest.NewRecorder()
		s.scanStash(w, r, "me")
		if w.Code != tc.code {
			t.Fatalf("%s size %d: %d %s", tc.media, tc.size, w.Code, w.Body)
		}
	}
}

func stashTestWord(x, confidence int, text string) string {
	return fmt.Sprintf("5\t1\t1\t1\t1\t1\t%d\t0\t50\t16\t%d.0000\t%s\n", x, confidence, text)
}

func TestStashLabelAmbiguity(t *testing.T) {
	snap := &catalogSnapshot{rows: []catalogEntry{
		{ItemID: "gas", Hit: Hit{Title: "Газоанализатор"}, Names: catalogNames("Gas analyzer", "Газоанализатор", "GasAn")},
		{ItemID: "gpu", Names: catalogNames("GPU")},
		{ItemID: "a", Names: catalogNames("Battery", "1234", "AA")},
		{ItemID: "b", Names: catalogNames("Battery")},
		{ItemID: "drive", Names: catalogNames("Flash drive")},
	}}
	// A close word pair, a separate cell on the same line, mixed alphabets,
	// a duplicate, a shared short name and a longer non-matching phrase.
	tsv := stashTestWord(0, 88, "Gas") + stashTestWord(56, 90, "analyzer") + stashTestWord(180, 59, "GPU") +
		stashTestWord(0, 38, "GаsAn|") + stashTestWord(200, 99, "Battery") +
		stashTestWord(0, 99, "1234") + stashTestWord(100, 99, "AA") +
		stashTestWord(0, 85, "Fake") + stashTestWord(56, 90, "Flash") + stashTestWord(112, 90, "drive")
	tsv = stashTestWord(0, 41, "GasAn.") + tsv
	out := stashMatch(tsv, snap, []Player{{ID: "p", Needs: []Need{{ItemID: "a", Count: 1}}}}, nil, "p")
	if len(out.Items) != 1 || out.Items[0].Title != "Газоанализатор" || out.Items[0].Label != "Gas analyzer" {
		t.Fatalf("false positive or failed word grouping: %+v", out)
	}
	if !slices.Equal(out.Review, []string{"GPU", "Battery"}) {
		t.Fatalf("ambiguous labels: %v", out.Review)
	}
}

func TestStashRequirements(t *testing.T) {
	snap := &catalogSnapshot{rows: []catalogEntry{
		{ItemID: "gpu", Hit: Hit{Title: "Видеокарта", Text: "Сдать (вариант): «Выбор» ×2 (FIR)"}, Names: catalogNames("Видеокарта", "GPU")},
		{Hit: Hit{Title: "Модуль · ур. 2", URL: catalogHelp + "hideout-areas", Text: "Убежище: Видеокарта ×5 (FIR); Видеокарта Pro ×7"}},
	}}
	players := []Player{
		{ID: "p", Tasks: []string{"q"}, Done: []string{"done", "variant"}, Needs: []Need{{Item: "Видеокарта", ItemID: "gpu", Count: 3, Found: 1, FIR: true}}},
		{ID: "b", Name: "Друг", Tasks: []string{"variant"}, Needs: []Need{{Item: "видюха", Count: 2}, {Item: "GPU", ItemID: "other", Count: 9}}},
	}
	needs := []GuideNeed{{ItemID: "gpu", Count: 4, FIR: true}}
	guides := []Guide{
		{ID: "q", Kind: "quest", Title: "Открыто", Needs: needs},
		{ID: "future", Kind: "quest", Title: "Потом", Needs: needs},
		{ID: "done", Kind: "quest", Title: "Закрыто", Needs: needs},
		{ID: "variant", Kind: "quest", Title: "Выбор"},
	}
	want := []stashReason{
		{Kind: "list", Title: "Список", Amount: "×3 · из них в рейде: 1", FIR: true},
		{Kind: "list", Title: "Список · видюха", Player: "Друг", Amount: "×2"},
		{Kind: "quest", Title: "Открыто", Amount: "×4", FIR: true},
		{Kind: "later", Title: "Потом", Amount: "×4", FIR: true},
		{Kind: "quest", Player: "Друг", Title: "Выбор", Amount: "×2 · вариант", FIR: true},
		{Kind: "hideout", Title: "Модуль · ур. 2", Amount: "×5", FIR: true},
	}
	for _, builders := range []bool{false, true} {
		if builders {
			players[0].Modifiers = []string{"refs-builders"}
			want = want[:len(want)-1]
		}
		out := stashMatch(stashTestWord(0, 90, "GРU"), snap, players, guides, "p")
		if len(out.Items) != 1 {
			t.Fatalf("mixed-alphabet label missed: %+v", out)
		}
		if got := out.Items[0].Reasons; !slices.Equal(got, want) {
			t.Fatalf("builders %t: got %+v, want %+v", builders, got, want)
		}
	}
}
