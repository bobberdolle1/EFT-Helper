package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeEFTMap(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"Sandbox", "ground-zero"},
		{"Sandbox_high", "ground-zero"},
		{"Sandbox_start", "ground-zero"},
		{"Ground Zero 21+", "ground-zero"},
		{"bigmap", "customs"},
		{"Customs", "customs"},
		{"Woods", "woods"},
		{"Shoreline", "shoreline"},
		{"Interchange", "interchange"},
		{"shopping_mall", "interchange"},
		{"RezervBase", "reserve"},
		{"Lighthouse", "lighthouse"},
		{"TarkovStreets", "streets-of-tarkov"},
		{"city", "streets-of-tarkov"},
		{"factory4_day", "factory"},
		{"factory4_night", "factory"},
		{"factory_day", "factory"},
		{"laboratory", "labs"},
		{"laboratory_dark", "labs"},
		{"the-lab", "labs"},
		{"Terminal", "terminal"},
		{"EndOfTheLine", "end-of-the-line"},
		{"end_of_the_line", "end-of-the-line"},
		{"End of the Line", "end-of-the-line"},
		{"EOTL", "end-of-the-line"},
		{"Конечная", "end-of-the-line"},
		{"Конец пути", "end-of-the-line"},
		{"End_of_line", "end-of-the-line"},
		{"end_of_line_preset", "end-of-the-line"},
		{"6abfb97d7cf98258c40ebf11", "end-of-the-line"},
		{"5714dc692459777137212e12", "streets-of-tarkov"},
		{"unknown_future_map_999", ""},
	}
	for _, tc := range cases {
		got := normalizeEFTMap(tc.raw)
		if got != tc.want {
			t.Errorf("normalizeEFTMap(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestEFTLogParserLifecycleAndQuests(t *testing.T) {
	p := newEFTLogParser(nil)
	base := time.Date(2026, 12, 26, 14, 20, 0, 0, time.UTC)

	// 1. Map loading from scene preset path (Customs)
	evts := p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:21:05.123 +03:00|0.16.0|Info|application|scene preset path:maps/bigmap_preset.bundle rcid:bigmap.scenespreset.bundle`, base)
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "customs" {
		t.Fatalf("expected map_loading customs, got %+v", evts)
	}

	// 2. Raid start
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:23:10.456 +03:00|0.16.0|Info|application|GameStarted: session 12345`, base.Add(2*time.Minute))
	if len(evts) != 1 || evts[0].Type != "raid_start" || evts[0].Map != "customs" {
		t.Fatalf("expected raid_start customs, got %+v", evts)
	}

	// 3. Duplicate GameStarted within active raid should be ignored
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:23:11.000 +03:00|0.16.0|Info|application|GameStarted: duplicate`, base.Add(2*time.Minute+time.Second))
	if len(evts) != 0 {
		t.Fatalf("expected duplicate raid_start to be deduplicated, got %+v", evts)
	}

	// 4. Quest notifications (BSG JSON message types 10=start, 12=success, 11=fail)
	evts = p.ParseLine("2026.12.26_notifications_000.log",
		`2026-12-26 14:25:00.000 +03:00|0.16.0|Info|notifications|Got notification | {"type":"new_message","message":{"type":10,"templateId":"5936d90786f7742b1420ba5b description"}}`, base.Add(4*time.Minute))
	if len(evts) != 1 || evts[0].Type != "quest_started" || evts[0].QuestID != "5936d90786f7742b1420ba5b" {
		t.Fatalf("expected quest_started 5936d90786f7742b1420ba5b, got %+v", evts)
	}

	evts = p.ParseLine("2026.12.26_notifications_000.log",
		`2026-12-26 14:32:00.000 +03:00|0.16.0|Info|notifications|Got notification | {"type":"new_message","message":{"type":12,"templateId":"5936d90786f7742b1420ba5b successMessageText"}}`, base.Add(11*time.Minute))
	if len(evts) != 1 || evts[0].Type != "quest_completed" || evts[0].QuestID != "5936d90786f7742b1420ba5b" {
		t.Fatalf("expected quest_completed 5936d90786f7742b1420ba5b, got %+v", evts)
	}

	evts = p.ParseLine("2026.12.26_notifications_000.log",
		`2026-12-26 14:33:00.000 +03:00|0.16.0|Info|notifications|TaskFailed 657315e270bb0b8dba00cc48`, base.Add(12*time.Minute))
	if len(evts) != 1 || evts[0].Type != "quest_failed" || evts[0].QuestID != "657315e270bb0b8dba00cc48" {
		t.Fatalf("expected quest_failed 657315e270bb0b8dba00cc48, got %+v", evts)
	}

	// 5. Raid end (Survived)
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:40:12.000 +03:00|0.16.0|Info|application|LocalRaidEnded exitStatus: Survived`, base.Add(19*time.Minute))
	if len(evts) != 1 || evts[0].Type != "raid_end" || evts[0].Outcome != "survived" || evts[0].Map != "customs" {
		t.Fatalf("expected raid_end survived customs, got %+v", evts)
	}

	// 6. Patch 1.4.0.0 End of the Line map loading via Location KV + KIA raid end
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:50:00.000 +03:00|1.4.0.0|Info|application|TRACE-NetworkGameCreate Location: EndOfTheLine, GameMode: pvp-season`, base.Add(29*time.Minute))
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "end-of-the-line" {
		t.Fatalf("expected map_loading end-of-the-line, got %+v", evts)
	}

	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:55:00.000 +03:00|1.4.0.0|Info|application|GameStarted`, base.Add(34*time.Minute))
	if len(evts) != 1 || evts[0].Type != "raid_start" || evts[0].Map != "end-of-the-line" {
		t.Fatalf("expected raid_start end-of-the-line, got %+v", evts)
	}

	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 14:59:00.000 +03:00|1.4.0.0|Info|application|RaidEnded {"exitStatus":"Killed"}`, base.Add(38*time.Minute))
	if len(evts) != 1 || evts[0].Type != "raid_end" || evts[0].Outcome != "dead" {
		t.Fatalf("expected raid_end dead, got %+v", evts)
	}

	// 7. Multiline `Got notification | ChatMessageReceived` quest completion & `UserMatchOver` raid end
	notifFile := "2026.12.26_notifications_000.log"
	multiChat := []string{
		`2026-12-26 15:05:00.000 +03:00|1.4.0.0|Info|notifications|Got notification | ChatMessageReceived`,
		`{`,
		`  "type": "new_message",`,
		`  "message": {`,
		`    "type": 12,`,
		`    "templateId": "657315e270bb0b8dba00cc99 successMessageText"`,
		`  }`,
		`}`,
	}
	var multiRes []radioEventMsg
	for _, l := range multiChat {
		multiRes = append(multiRes, p.ParseLine(notifFile, l, base.Add(45*time.Minute))...)
	}
	if len(multiRes) != 1 || multiRes[0].Type != "quest_completed" || multiRes[0].QuestID != "657315e270bb0b8dba00cc99" {
		t.Fatalf("expected multiline quest_completed 657315e270bb0b8dba00cc99, got %+v", multiRes)
	}

	// Transit map loading (`maps/shopping_mall.bundle` and `[Transit] Locations: bigmap -> factory4_day`)
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 15:06:00.000 +03:00|1.4.0.0|Info|application|scene preset path:maps/shopping_mall.bundle`, base.Add(46*time.Minute))
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "interchange" {
		t.Fatalf("expected map_loading interchange from shopping_mall.bundle, got %+v", evts)
	}
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 15:07:00.000 +03:00|1.4.0.0|Info|application|[Transit] Locations: bigmap -> factory4_day`, base.Add(47*time.Minute))
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "factory" {
		t.Fatalf("expected map_loading factory from Transit Locations, got %+v", evts)
	}
	evts = p.ParseLine("2026.12.26_application_000.log",
		`2026-12-26 15:08:00.000 +03:00|1.4.0.0|Info|application|GameStarted`, base.Add(48*time.Minute))
	if len(evts) != 1 || evts[0].Type != "raid_start" {
		t.Fatalf("expected raid_start, got %+v", evts)
	}

	// Multiline UserMatchOver notification ends the raid cleanly
	matchOverLines := []string{
		`2026-12-26 15:12:00.000 +03:00|1.4.0.0|Info|notifications|Got notification | UserMatchOver`,
		`{"type":"userMatchOver","location":"factory4_day","shortId":"AB12CD","exitStatus":"Survived"}`,
	}
	var moRes []radioEventMsg
	for _, l := range matchOverLines {
		moRes = append(moRes, p.ParseLine(notifFile, l, base.Add(52*time.Minute))...)
	}
	if len(moRes) != 1 || moRes[0].Type != "raid_end" || moRes[0].Map != "factory" || moRes[0].Outcome != "survived" {
		t.Fatalf("expected multiline UserMatchOver raid_end survived factory, got %+v", moRes)
	}

	// 8. Defensive check: malformed / garbage lines must never panic or emit bogus events
	garbage := []string{
		"",
		"   ",
		`{"broken_json": [1, 2,`,
		`2026-12-26 15:00:00|Info|Random Patch 1.4.0.0 UNTAR checkpoint telemetry {templateId: "not-hex"}`,
	}
	for _, line := range garbage {
		if got := p.ParseLine("application.log", line, base.Add(55*time.Minute)); len(got) != 0 {
			t.Errorf("expected no events for garbage line %q, got %+v", line, got)
		}
	}
}

func TestScreenshotNameAndQuaternionToYaw(t *testing.T) {
	// Cardinal directions in Unity left-handed Y-up quaternion (rotation around +Y by theta):
	// q = (0, sin(theta/2), 0, cos(theta/2))
	cases := []struct {
		name    string
		angle   float64
		wantYaw float64
	}{
		{"North", 0, 0},
		{"East", 90, 90},
		{"South", 180, 180},
		{"West", 270, 270},
		{"NorthEast", 45, 45},
	}
	for _, tc := range cases {
		rad := tc.angle * math.Pi / 180.0
		qy := math.Sin(rad / 2.0)
		qw := math.Cos(rad / 2.0)
		got := quaternionToYawDegrees(0, qy, 0, qw)
		if math.Abs(got-tc.wantYaw) > 0.2 {
			t.Errorf("%s: quaternionToYawDegrees(0, %.4f, 0, %.4f) = %.1f, want %.1f", tc.name, qy, qw, got, tc.wantYaw)
		}
	}

	// Real BSG filename parsing (including exact TarkovMonitor sample format)
	fname := `2026-12-26[14-22]_-123.45, 22.50, 145.75_0.00000, 0.70711, 0.00000, 0.70711_1.4.0.0 (0).png`
	pos, ok := parseEFTScreenshotName(fname)
	if !ok {
		t.Fatalf("failed to parse valid BSG screenshot filename %q", fname)
	}
	if math.Abs(pos.X-(-123.45)) > 1e-6 || math.Abs(pos.Y-22.50) > 1e-6 || math.Abs(pos.Z-145.75) > 1e-6 {
		t.Fatalf("unexpected coords: %+v", pos)
	}
	if math.Abs(pos.Yaw-90.0) > 0.2 {
		t.Fatalf("expected yaw ~90.0, got %.1f", pos.Yaw)
	}

	// Exact TarkovMonitor live sample format
	tmSample := `2026-12-26[14-30]_388.36, 2.64, -114.48_0.00027, 0.98771, -0.00171, 0.15626_8.60 (0).png`
	tmPos, ok := parseEFTScreenshotName(tmSample)
	if !ok {
		t.Fatalf("failed to parse TarkovMonitor sample %q", tmSample)
	}
	if math.Abs(tmPos.X-388.36) > 1e-6 || math.Abs(tmPos.Z-(-114.48)) > 1e-6 {
		t.Fatalf("unexpected TarkovMonitor sample coords: %+v", tmPos)
	}

	// Non-coordinate screenshot must return ok=false
	if _, ok := parseEFTScreenshotName("2026-12-26[14-22]_normal_screenshot.png"); ok {
		t.Fatal("expected non-coordinate PNG to be ignored")
	}

	// 2D projection sanity check on Ground Zero (rotation=180, bounds [[249,-124],[-99,364]])
	// Sample within the ground level on GZ.
	mx, my, adjYaw, floor, ok := projectWorldToMapPercent("ground-zero", 75, 23, 120, 90)
	if !ok {
		t.Fatal("expected ground-zero projection to succeed")
	}
	// Exact formula for rot=180: mapX = (249-75)/(249-(-99))*100 = 50.0%, mapY = (120-(-124))/(364-(-124))*100 = 50.0%
	if math.Abs(mx-50.0) > 0.05 || math.Abs(my-50.0) > 0.05 {
		t.Fatalf("expected exact center (50, 50) on ground-zero, got (%.2f, %.2f)", mx, my)
	}
	if math.Abs(adjYaw-270.0) > 0.2 {
		t.Fatalf("expected rotated yaw 270.0 on 180-deg rotated map, got %.1f", adjYaw)
	}
	if floor != "1 этаж" {
		t.Fatalf("expected floor '1 этаж' for y=23 on ground-zero, got %q", floor)
	}

	// Factory: world +Z points left on the image.
	_, _, facYaw, facFloor, ok := projectWorldToMapPercent("factory", 0, 4.0, 0, 0)
	if !ok {
		t.Fatal("expected factory projection to succeed")
	}
	if math.Abs(facYaw-270.0) > 0.2 {
		t.Fatalf("expected factory rotated yaw 270.0 for worldYaw=0, got %.1f", facYaw)
	}
	if facFloor != "2 этаж" {
		t.Fatalf("expected factory floor '2 этаж' for y=4.0, got %q", facFloor)
	}
}

func TestRadioTiltedHeadingAndProjection(t *testing.T) {
	// Heading 45°, pitch 60°: q = rotationY(45°) * rotationX(60°).
	sy, cy := math.Sincos(math.Pi / 8)
	sx, cx := math.Sincos(math.Pi / 6)
	if got := quaternionToYawDegrees(cy*sx, sy*cx, -sy*sx, cy*cx); got != 45 {
		t.Errorf("tilting the camera changed yaw: %.1f", got)
	}
	for _, tc := range []struct {
		slug      string
		x, z      float64
		u, v, yaw float64
	}{
		{"customs", 430.5, 101, 25, 75, 180},
		{"factory", 41.375, -31.525, 75, 25, 270},
		{"labs", -235.25, -264, 75, 25, 90},
	} {
		u, v, yaw, _, ok := projectWorldToMapPercent(tc.slug, tc.x, 0, tc.z, 0)
		if !ok || u != tc.u || v != tc.v || yaw != tc.yaw {
			t.Errorf("%s: got %.2f/%.2f yaw %.1f ok=%t", tc.slug, u, v, yaw, ok)
		}
	}
	if _, _, _, floor, ok := projectWorldToMapPercent("end-of-the-line", 0, 0, 0, 0); ok || floor != "" {
		t.Fatal("uncalibrated map yielded a projected position")
	}
	if _, _, _, _, ok := projectWorldToMapPercent("customs", 2000, 0, 0, 0); ok {
		t.Fatal("out-of-bounds shot was mapped to an edge")
	}
}

func TestRadioRejectsChatAndStaleRaidEvents(t *testing.T) {
	p := newEFTLogParser(nil)
	now := time.Now()
	app := "application.log"
	notif := "notifications.log"
	p.ParseLine(app, "application|scene preset path:maps/bigmap.bundle", now)
	for _, line := range []string{
		`Got notification | ChatMessageReceived {"message":{"type":1,"text":"TaskFailed 5936d90786f7742b1420ba5b"}}`,
		`Got notification | ChatMessageReceived {"message":{"type":1,"templateId":"5936d90786f7742b1420ba5b success"}}`,
		`Got notification | GroupRaidSettings {"location":"woods"}`,
	} {
		if got := p.ParseLine(notif, line, now); len(got) != 0 {
			t.Errorf("unrelated notification changed user state: %+v", got)
		}
	}
	for _, line := range []string{"Matching completed", "GamePrepared", "Network game matching cancelled", "GameStarted"} {
		if got := p.ParseLine(app, line, now); len(got) != 0 {
			t.Errorf("premature raid events: %+v", got)
		}
	}
	if p.CurrentMap() != "" {
		t.Fatal("cancelled map retained for GPS")
	}
	p.ParseLine(app, `application|Location: Woods`, now)
	p.ParseLine(app, `application|GameStarted`, now)
	p.ParseLine(notif, `Got notification | UserMatchOver {"location":"bigmap"}`, now)
	if p.CurrentMap() != "woods" {
		t.Fatal("delayed end of a different raid cleared the current map")
	}
	p.ParseLine(app, `application|[Transit] Locations: woods -> future_map`, now)
	if p.CurrentMap() != "" {
		t.Fatal("unknown transit destination inherited previous map")
	}
}

func TestRadioTerminalNotificationAndQuestRestart(t *testing.T) {
	now := time.Now()
	p := newEFTLogParser(nil)
	p.ParseLine("application.log", "Location: bigmap", now)
	p.ParseLine("application.log", "GameStarted", now)
	p.ParseLine("notifications.log", "Got notification | UserMatchOver", now)
	events := p.flushMatchOver(now.Add(2 * time.Second))
	if len(events) != 1 || events[0].Outcome != "" || p.CurrentMap() != "" {
		t.Fatalf("header-only raid end: %+v", events)
	}
	events = p.ParseLine("application.log", "LocalRaidEnded exitStatus: Killed", now.Add(3*time.Second))
	if len(events) != 1 || events[0].Outcome != "dead" || events[0].Map != "customs" {
		t.Fatalf("delayed status lost: %+v", events)
	}
	for _, kind := range []string{"TaskStarted", "TaskFailed", "TaskStarted"} {
		line := kind + " 5936d90786f7742b1420ba5b"
		if got := p.ParseLine("notifications.log", line, now); len(got) != 1 {
			t.Fatalf("missed quest transition %s: %+v", kind, got)
		}
		if got := p.ParseLine("notifications.log", line, now); len(got) != 0 {
			t.Fatalf("duplicate quest transition: %+v", got)
		}
	}
}

func TestRadioRejectsRedirectsAndInvalidAcknowledgements(t *testing.T) {
	var followed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/radio/event":
			http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
		case "/bad/api/radio/event":
			io.WriteString(w, `{"ok":false,"message":"private response"}`)
		default:
			followed.Store(true)
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer srv.Close()
	fallback := &recordingTransport{}
	for _, base := range []string{srv.URL, srv.URL + "/bad"} {
		d := dualRadioTransport{primary: newHTTPRadioClient(base, "private", nil), fallback: fallback}
		err := d.Send(t.Context(), radioEventMsg{Type: "heartbeat"})
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid or sensitive error: %v", err)
		}
	}
	if followed.Load() || len(fallback.snapshot()) > 0 {
		t.Fatal("redirect or rejection forwarded a private event elsewhere")
	}
	ssh := newSSHRadioTransport("admin", nil)
	ssh.execRunner = func(context.Context, string, []string, []byte) ([]byte, error) {
		return []byte("not a JSON acknowledgement"), nil
	}
	if err := ssh.Send(t.Context(), radioEventMsg{Type: "heartbeat"}); err == nil {
		t.Fatal("missing relay acknowledgement reported as success")
	}
}

func TestHTTPRadioClientRetryBackoffAndWireFormat(t *testing.T) {
	var attempts atomic.Int32
	var gotAuth string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = body
		if r.URL.Path != "/api/radio/event" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		if n < 3 {
			http.Error(w, "temporary gateway error", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"applied":true,"message":"ok","revision":42}`))
	}))
	defer srv.Close()

	client := newHTTPRadioClient(srv.URL, "secret-radio-token", nil)
	client.baseDelay = 10 * time.Millisecond
	client.maxDelay = 30 * time.Millisecond

	err := client.Send(context.Background(), radioEventMsg{
		Type:   "hotkey",
		Map:    "customs",
		Hotkey: "car_gone",
		Label:  "Машина уехала",
		TS:     1766750000,
	})
	if err != nil {
		t.Fatalf("expected eventual success after retries, got %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	if gotAuth != "Bearer secret-radio-token" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	// Verify JSON strictly contains only contract fields.
	var decoded map[string]any
	if err := json.Unmarshal(gotBody, &decoded); err != nil {
		t.Fatalf("invalid JSON sent: %v", err)
	}
	if decoded["type"] != "hotkey" || decoded["hotkey"] != "car_gone" || decoded["map"] != "customs" {
		t.Fatalf("unexpected payload: %s", string(gotBody))
	}

	// Permanent 401 should NOT retry
	var authAttempts atomic.Int32
	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authAttempts.Add(1)
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer srv401.Close()

	client401 := newHTTPRadioClient(srv401.URL, "bad", nil)
	client401.baseDelay = 5 * time.Millisecond
	if err := client401.Send(context.Background(), radioEventMsg{Type: "heartbeat"}); err == nil {
		t.Fatal("expected 401 error")
	}
	if authAttempts.Load() != 1 {
		t.Fatalf("expected 1 attempt on permanent 401, got %d", authAttempts.Load())
	}
}

func TestSSHRadioTransportAndDualFallback(t *testing.T) {
	t.Setenv("EFT_REMOTE_BIN", ".local/bin/eft-shtab")
	var seenStdin string
	var seenArgs []string

	sshT := newSSHRadioTransport("player@192.168.1.20", nil)
	sshT.execRunner = func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
		seenArgs = args
		seenStdin = string(stdin)
		return []byte(`{"ok":true,"applied":true,"revision":7}`), nil
	}

	// Primary HTTP pointing at closed server -> triggers SSH fallback cleanly.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	badURL := badSrv.URL
	badSrv.Close()

	httpT := newHTTPRadioClient(badURL, "tok", nil)
	httpT.maxRetries = 0

	dual := &dualRadioTransport{primary: httpT, fallback: sshT}
	err := dual.Send(context.Background(), radioEventMsg{
		Type: "map_loading",
		Map:  "woods",
		TS:   1766750123,
	})
	if err != nil {
		t.Fatalf("expected SSH fallback to succeed, got %v", err)
	}
	if !strings.HasPrefix(seenStdin, "event {") || !strings.Contains(seenStdin, `"map":"woods"`) {
		t.Fatalf("unexpected SSH control.sock stdin: %q", seenStdin)
	}
	if len(seenArgs) == 0 || seenArgs[len(seenArgs)-1] != ".local/bin/eft-shtab relay-event" {
		t.Fatalf("unexpected SSH remote command args: %v", seenArgs)
	}
	// Verify parseRadioEventLine round-trip.
	parsed, err := parseRadioEventLine(seenStdin)
	if err != nil || parsed.Type != "map_loading" || parsed.Map != "woods" {
		t.Fatalf("parseRadioEventLine failed: %+v err=%v", parsed, err)
	}
}

func TestFileTailerRotationAndSessionSwitching(t *testing.T) {
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, "Logs")
	sess1 := filepath.Join(logsDir, "log_2026.12.26_12-00-00_1.4.0.0")
	if err := os.MkdirAll(sess1, 0o755); err != nil {
		t.Fatal(err)
	}
	app1 := filepath.Join(sess1, "2026.12.26_12-00-00_application_000.log")
	initialContent := "2026-12-26 12:00:01.000 +03:00|1.4.0.0|Info|application|scene preset path:maps/woods_preset.bundle\n"
	if err := os.WriteFile(app1, []byte(initialContent), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	parser := newEFTLogParser(nil)

	// Without --backfill, initial existing lines are skipped (offset starts at EOF).
	w := newEFTLogWatcher(logsDir, false, 30*time.Minute, 50*time.Millisecond, parser, nil)
	if evts := w.Poll(now); len(evts) != 0 {
		t.Fatalf("expected 0 events on initial poll without backfill, got %+v", evts)
	}

	// Append a partial line, then complete it.
	f, err := os.OpenFile(app1, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("2026-12-26 12:05:00.000 +03:00|1.4.0.0|Info|application|scene preset path:maps/shore")
	_ = f.Close()
	if evts := w.Poll(now.Add(time.Second)); len(evts) != 0 {
		t.Fatalf("expected 0 events for incomplete line, got %+v", evts)
	}

	f, err = os.OpenFile(app1, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line_preset.bundle\n")
	_ = f.Close()
	evts := w.Poll(now.Add(2 * time.Second))
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "shoreline" {
		t.Fatalf("expected map_loading shoreline after partial line completion, got %+v", evts)
	}

	// Truncate file to simulate log rotation/reset and write GameStarted.
	if err := os.WriteFile(app1, []byte("2026-12-26 12:06:00.000 +03:00|1.4.0.0|Info|application|GameStarted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	evts = w.Poll(now.Add(3 * time.Second))
	if len(evts) != 1 || evts[0].Type != "raid_start" {
		t.Fatalf("expected raid_start after file truncation/reset, got %+v", evts)
	}

	// Simulate game restart creating a brand-new log_* session folder.
	sess2 := filepath.Join(logsDir, "log_2026.12.26_13-00-00_1.4.0.0")
	if err := os.MkdirAll(sess2, 0o755); err != nil {
		t.Fatal(err)
	}
	futureTime := time.Date(2026, 12, 26, 10, 0, 5, 0, time.UTC)
	app2 := filepath.Join(sess2, "2026.12.26_13-00-00_application_000.log")
	if err := os.WriteFile(app2, []byte("2026-12-26 13:00:05.000 +03:00|1.4.0.0|Info|application|Location: EndOfTheLine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(sess2, futureTime, futureTime)

	evts = w.Poll(now.Add(10 * time.Second))
	if len(evts) != 1 || evts[0].Type != "map_loading" || evts[0].Map != "end-of-the-line" {
		t.Fatalf("expected watcher to switch to new session folder and read from byte 0, got %+v", evts)
	}

	evts = w.Poll(now.Add(11 * time.Second))
	if len(evts) != 0 {
		t.Fatalf("idle poll replayed session: %+v", evts)
	}
	// A recently touched directory is not evidence that the raid is recent.
	parserBF := newEFTLogParser(nil)
	wBF := newEFTLogWatcher(logsDir, true, 30*time.Minute, 50*time.Millisecond, parserBF, nil)
	evts = wBF.Poll(futureTime.Add(time.Minute))
	if len(evts) != 1 || evts[0].Map != "end-of-the-line" {
		t.Fatalf("expected --backfill to read recent session, got %+v", evts)
	}

	parserStale := newEFTLogParser(nil)
	wStale := newEFTLogWatcher(logsDir, true, 10*time.Minute, 50*time.Millisecond, parserStale, nil)
	evts = wStale.Poll(futureTime.Add(2 * time.Hour))
	if len(evts) != 0 {
		t.Fatalf("expected --backfill to skip stale session, got %+v", evts)
	}
}

func TestRadioFirstLaunchWithMissingDirectories(t *testing.T) {
	root := t.TempDir()
	logs, shots := filepath.Join(root, "Игра", "Logs"), filepath.Join(root, "Мои документы", "Screenshots")
	now := time.Now().Add(-time.Second)
	var diagnostic bytes.Buffer
	logger := newRadioLogger("", 0)
	logger.mirror = &diagnostic
	p := newEFTLogParser(logger.Printf)
	w := newEFTLogWatcher(logs, false, 0, 0, p, logger.Printf)
	s := newEFTScreenshotWatcher(shots, true, 0, p.CurrentMap, logger.Printf)
	w.Poll(now)
	s.Poll(now)
	session := filepath.Join(logs, "log_2026.12.26_13-00-00")
	for _, dir := range []string{session, shots} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	data := "\ufeffapplication|scene preset path:maps/shopping_mall.bundle\r\napplication|GameStarted\r\n"
	if err := os.WriteFile(filepath.Join(session, "application.log"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got := w.Poll(now.Add(time.Second))
	if len(got) != 2 || got[0].Map != "interchange" || got[1].Type != "raid_start" {
		t.Fatalf("first lines after startup lost: %+v", got)
	}
	shot := filepath.Join(shots, "2026-12-26[13-05]_10.00, 29.00, 20.00_0, 0, 0, 1_8.60 (0).PNG")
	if err := os.WriteFile(shot, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = s.Poll(now.Add(2 * time.Second))
	if len(got) != 1 || got[0].Map != "interchange" || got[0].Floor != "1 этаж" {
		t.Fatalf("first screenshot lost or misplaced: %+v", got)
	}
	p.ParseLine("application.log", "Location: EndOfTheLine", now)
	if err := os.WriteFile(shot, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got = s.Poll(now.Add(5 * time.Second)); len(got) != 0 || !strings.Contains(diagnostic.String(), "нет калибровки") {
		t.Fatalf("uncalibrated shot not skipped with warning: %+v, %s", got, diagnostic.String())
	}
	if _, err := os.Stat(shot); err != nil {
		t.Fatalf("unprocessed screenshot was deleted: %v", err)
	}
	if strings.Contains(diagnostic.String(), filepath.Base(shot)) {
		t.Fatal("screenshot coordinates leaked into diagnostic log")
	}
}

func TestScreenshotWatcherDebounceAndPrune(t *testing.T) {
	tmp := t.TempDir()
	// Existing old screenshot should be ignored on startup.
	oldShot := filepath.Join(tmp, "2026-12-25[10-00]_10.0, 1.0, 10.0_0.0, 0.0, 0.0, 1.0_1.4.0.0 (0).png")
	if err := os.WriteFile(oldShot, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	w := newEFTScreenshotWatcher(tmp, true, 50*time.Millisecond, func() string { return "customs" }, nil)
	if evts := w.Poll(now); len(evts) != 0 {
		t.Fatalf("expected 0 events on initial seed, got %+v", evts)
	}

	// New PrtScn screenshot appears.
	shot1 := filepath.Join(tmp, "2026-12-26[14-22]_120.5, 4.2, -50.1_0.0, 0.0, 0.0, 1.0_1.4.0.0 (0).png")
	if err := os.WriteFile(shot1, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	evts := w.Poll(now.Add(100 * time.Millisecond))
	if len(evts) != 1 || evts[0].Type != "position" || !evts[0].HasMapXY || evts[0].Map != "customs" {
		t.Fatalf("expected position event with 2D projection, got %+v", evts)
	}
	// Verify pruning deleted shot1 while keeping oldShot intact.
	if _, err := os.Stat(shot1); !os.IsNotExist(err) {
		t.Fatalf("expected nav screenshot to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(oldShot); err != nil {
		t.Fatalf("expected pre-existing screenshot NOT to be pruned, err=%v", err)
	}

	// Rapid duplicate screenshot with identical coordinates within debounce window -> suppressed.
	shot2 := filepath.Join(tmp, "2026-12-26[14-22]_120.5, 4.2, -50.1_0.0, 0.0, 0.0, 1.0_1.4.0.0 (1).png")
	if err := os.WriteFile(shot2, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if evts := w.Poll(now.Add(500 * time.Millisecond)); len(evts) != 0 {
		t.Fatalf("expected duplicate coords within 1.5s to be debounced, got %+v", evts)
	}
}

func TestRadioLoggerSizeRotation(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "radio.log")
	var mirror bytes.Buffer
	l := newRadioLogger(logPath, 180)
	l.mirror = &mirror

	for i := 0; i < 12; i++ {
		l.Printf("INFO rotation test entry number %02d payload=abcdefghijklmnopqrstuvwxyz", i)
	}

	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("expected active radio.log: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated radio.log.1: %v", err)
	}
	if mirror.Len() == 0 {
		t.Fatal("expected mirror buffer to receive log output")
	}
}

type recordingTransport struct {
	mu     sync.Mutex
	events []radioEventMsg
}

func (r *recordingTransport) Send(ctx context.Context, ev radioEventMsg) error {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	return nil
}

func (r *recordingTransport) snapshot() []radioEventMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]radioEventMsg, len(r.events))
	copy(out, r.events)
	return out
}

func TestRunRadioCompanionEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, "Logs")
	sessDir := filepath.Join(logsDir, "log_2026.12.26_15-00-00_1.4.0.0")
	shotsDir := filepath.Join(tmp, "Screenshots")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shotsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	appLog := filepath.Join(sessDir, "2026.12.26_15-00-00_application_000.log")
	if err := os.WriteFile(appLog, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := &recordingTransport{}
	logger := newRadioLogger(filepath.Join(tmp, "radio.log"), 1<<20)
	cfg := radioConfig{
		PortalURL:      "http://127.0.0.1:8765",
		Token:          "test-tok",
		LogsDir:        logsDir,
		ScreenshotsDir: shotsDir,
		LogFile:        filepath.Join(tmp, "radio.log"),
		EnableHotkeys:  false, // keep test hermetic without touching global Windows hotkey table
		LogPollEvery:   25 * time.Millisecond,
		ShotPollEvery:  25 * time.Millisecond,
		HeartbeatEvery: 5 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runRadioCompanionWithTransport(ctx, cfg, rec, logger)
	}()

	defer cancel()
	// The first heartbeat is queued after both watcher baselines are taken.
	deadline := time.Now().Add(2 * time.Second)
	for len(rec.snapshot()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no initial heartbeat")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Append map load (real BSG scenePath maps/shopping_mall.bundle!) + raid start to log file.
	f, err := os.OpenFile(appLog, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("2026-12-26 15:01:00.000 +03:00|1.4.0.0|Info|application|scene preset path:maps/shopping_mall.bundle\n")
	_, _ = f.WriteString("2026-12-26 15:02:00.000 +03:00|1.4.0.0|Info|application|GameStarted\n")
	_ = f.Close()

	// The shot may be discovered before the next regular log poll.
	shotPath := filepath.Join(shotsDir, "2026-12-26[15-03]_10.0, 36.0, 20.0_0.0, 0.0, 0.0, 1.0_1.4.0.0 (0).png")
	if err := os.WriteFile(shotPath, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var sawHeartbeat, sawMap, sawStart, sawPos bool
		for _, ev := range rec.snapshot() {
			switch ev.Type {
			case "heartbeat":
				sawHeartbeat = true
			case "map_loading":
				if ev.Map == "interchange" {
					sawMap = true
				}
			case "raid_start":
				if ev.Map == "interchange" {
					sawStart = true
				}
			case "position":
				if ev.Map == "interchange" && ev.HasMapXY && ev.Floor == "2 этаж" {
					sawPos = true
				}
			}
		}
		if sawHeartbeat && sawMap && sawStart && sawPos {
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("companion returned error: %v", err)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}

	cancel()
	<-done
	t.Fatalf("timed out waiting for full event pipeline; received: %+v", rec.snapshot())
}

func TestParseRadioArgsPortalAndURLAlias(t *testing.T) {
	t.Setenv("EFT_PORTAL_URL", "")
	t.Setenv("EFT_RADIO_TOKEN", "")
	t.Setenv("EFT_SSH_HOST", "")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"portal double dash", []string{"--portal", "https://portal.example", "--token", "tok123"}, "https://portal.example"},
		{"portal single dash", []string{"-portal", "http://192.168.1.20:8765", "-token", "tok123"}, "http://192.168.1.20:8765"},
		{"url double dash alias", []string{"--url", "https://alias.example", "--token", "tok123"}, "https://alias.example"},
		{"url single dash alias", []string{"-url", "https://alias2.example", "-token", "tok123"}, "https://alias2.example"},
	}
	for _, tc := range cases {
		cfg, err := parseRadioArgs(tc.args)
		if err != nil {
			t.Fatalf("%s: parseRadioArgs(%v) failed: %v", tc.name, tc.args, err)
		}
		if cfg.PortalURL != tc.want || cfg.Token != "tok123" {
			t.Fatalf("%s: got portal=%q token=%q, want portal=%q token=tok123", tc.name, cfg.PortalURL, cfg.Token, tc.want)
		}
	}
}
