package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// radioConfig controls the passive, BattlEye-safe EFT Windows companion watcher.
// Strictly read-only file tailing (Logs/, Screenshots/) + OS global hotkeys (RegisterHotKey)
// + HTTP/SSH event delivery. Zero memory reading, hooks, overlays, or simulated inputs.
type radioConfig struct {
	PortalURL      string
	Token          string
	SSHHost        string // optional SSH destination for admin relay fallback
	LogsDir        string // override for EFT Logs directory (EFT_LOGS_DIR)
	ScreenshotsDir string // override for EFT Screenshots directory (EFT_SCREENSHOTS_DIR)
	LogFile        string // structured companion log path (default %LOCALAPPDATA%\EftShtab\radio.log)
	Backfill       bool   // read recent session logs on startup without replaying stale raids
	PruneNavShots  bool   // optionally delete PrtScn screenshots after extracting coordinates
	EnableHotkeys  bool   // enable Ctrl+Alt+1..5 global hotkeys on Windows
	Beep           bool   // play non-intrusive system beep on hotkey trigger
	LogPollEvery   time.Duration
	ShotPollEvery  time.Duration
	HeartbeatEvery time.Duration
	BackfillMaxAge time.Duration
}

// radioEventMsg matches the POST /api/radio/event wire contract (zero unknown fields).
type radioEventMsg struct {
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

type radioEventResponse struct {
	OK       bool   `json:"ok"`
	Applied  bool   `json:"applied"`
	Message  string `json:"message"`
	Revision int64  `json:"revision"`
}

// radioHotkey defines one OS-level Ctrl+Alt+<key> binding.
type radioHotkey struct {
	ID     int
	VK     uint32
	Combo  string
	Action string
	Label  string
}

// defaultRadioHotkeys maps Ctrl+Alt+1..5 to tactical mid-raid pings.
func defaultRadioHotkeys() []radioHotkey {
	return []radioHotkey{
		{ID: 1, VK: 0x31, Combo: "Ctrl+Alt+1", Action: "car_gone", Label: "Машина уехала"},
		{ID: 2, VK: 0x32, Combo: "Ctrl+Alt+2", Action: "un_hostile", Label: "ООН враждебна"},
		{ID: 3, VK: 0x33, Combo: "Ctrl+Alt+3", Action: "dead", Label: "Я погиб"},
		{ID: 4, VK: 0x34, Combo: "Ctrl+Alt+4", Action: "rally_pin", Label: "Точка сбора"},
		{ID: 5, VK: 0x35, Combo: "Ctrl+Alt+5", Action: "plan_b", Label: "План Б / пересчёт"},
	}
}

// radioMapBounds describes 3D world bounds and rotation for projecting Tarkov (X, Z)
// onto a 0..100% 2D tactical map.
type radioMapBounds struct {
	// Bounds matches tarkov.dev maps.json [[minX, minZ], [maxX, maxZ]] (two opposite corners).
	Bounds   [2][2]float64
	Rotation float64 // coordinateRotation in degrees (0, 90, 180, 270)
	Floors   []radioFloorBand
}

type radioFloorBand struct {
	Name string
	MinY float64
	MaxY float64
}

// defaultRadioMapBounds holds exact tarkov.dev `svgBounds ?? bounds` and `coordinateRotation`
// verified directly against our embedded `web/maps/*.webp` assets (plus TarkovMonitor floor bands).
var defaultRadioMapBounds = map[string]radioMapBounds{
	"ground-zero": {
		Bounds:   [2][2]float64{{249, -124}, {-99, 364}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Гараж", MinY: -100, MaxY: 21},
			{Name: "1 этаж", MinY: 21, MaxY: 27},
			{Name: "2 этаж", MinY: 27, MaxY: 32.3},
			{Name: "3+ этаж", MinY: 32.3, MaxY: 200},
		},
	},
	"customs": {
		Bounds:   [2][2]float64{{698, -307}, {-372, 237}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Подземка", MinY: -100, MaxY: 0.5},
			{Name: "1 этаж", MinY: 0.5, MaxY: 3.0},
			{Name: "2 этаж", MinY: 3.0, MaxY: 6.5},
			{Name: "3 этаж", MinY: 6.5, MaxY: 11.2},
			{Name: "4+ этаж", MinY: 11.2, MaxY: 200},
		},
	},
	"woods": {
		Bounds:   [2][2]float64{{646, -914}, {-761, 442}},
		Rotation: 180,
	},
	"shoreline": {
		Bounds:   [2][2]float64{{504, -415}, {-1056, 618}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Подвал", MinY: -100, MaxY: -5},
			{Name: "1 этаж", MinY: -5, MaxY: -1},
			{Name: "2 этаж", MinY: -1, MaxY: 2},
			{Name: "3+ этаж", MinY: 2, MaxY: 200},
		},
	},
	"interchange": {
		Bounds:   [2][2]float64{{598, -442}, {-433, 426}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Гараж / 1 эт.", MinY: -100, MaxY: 25},
			{Name: "2 этаж", MinY: 25, MaxY: 34},
			{Name: "3+ этаж", MinY: 34, MaxY: 200},
		},
	},
	"reserve": {
		Bounds:   [2][2]float64{{289, -274}, {-303, 272}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Бункер", MinY: -100, MaxY: -4.6},
			{Name: "Поверхность", MinY: -4.6, MaxY: 200},
		},
	},
	"lighthouse": {
		Bounds:   [2][2]float64{{515, -998}, {-545, 725}},
		Rotation: 180,
	},
	"streets-of-tarkov": {
		Bounds:   [2][2]float64{{323, -295}, {-280, 532}},
		Rotation: 180,
		Floors: []radioFloorBand{
			{Name: "Подземка", MinY: -100, MaxY: 0},
			{Name: "1 этаж", MinY: 0, MaxY: 5},
			{Name: "2 этаж", MinY: 5, MaxY: 15},
			{Name: "3 этаж", MinY: 15, MaxY: 20},
			{Name: "4 этаж", MinY: 20, MaxY: 25},
			{Name: "5+ этаж", MinY: 25, MaxY: 200},
		},
	},
	"factory": {
		Bounds:   [2][2]float64{{77, -64.5}, {-65.5, 67.4}},
		Rotation: 90,
		Floors: []radioFloorBand{
			{Name: "Туннели", MinY: -100, MaxY: -1},
			{Name: "1 этаж", MinY: -1, MaxY: 3},
			{Name: "2 этаж", MinY: 3, MaxY: 6},
			{Name: "3 этаж", MinY: 6, MaxY: 200},
		},
	},
	"labs": {
		Bounds:   [2][2]float64{{-80, -477}, {-287, -193}},
		Rotation: 270,
		Floors: []radioFloorBand{
			{Name: "Тех. уровень", MinY: -100, MaxY: -0.9},
			{Name: "1 этаж", MinY: -0.9, MaxY: 3},
			{Name: "2 этаж", MinY: 3, MaxY: 200},
		},
	},
	"terminal": {
		Bounds:   [2][2]float64{{463, -580}, {-433, 475}},
		Rotation: 180,
	},
	"end-of-the-line": {
		Bounds:   [2][2]float64{{400, -400}, {-400, 400}},
		Rotation: 180,
	},
}

func defaultRadioConfig() radioConfig {
	return radioConfig{
		PortalURL:      strings.TrimSpace(os.Getenv("EFT_PORTAL_URL")),
		Token:          strings.TrimSpace(os.Getenv("EFT_RADIO_TOKEN")),
		SSHHost:        strings.TrimSpace(os.Getenv("EFT_SSH_HOST")),
		LogsDir:        strings.TrimSpace(os.Getenv("EFT_LOGS_DIR")),
		ScreenshotsDir: strings.TrimSpace(os.Getenv("EFT_SCREENSHOTS_DIR")),
		LogFile:        defaultRadioLogPath(),
		Backfill:       envBool("EFT_RADIO_BACKFILL", false),
		PruneNavShots:  envBool("EFT_PRUNE_NAV_SHOTS", false),
		EnableHotkeys:  envBool("EFT_RADIO_HOTKEYS", true),
		Beep:           envBool("EFT_RADIO_BEEP", true),
		LogPollEvery:   350 * time.Millisecond,
		ShotPollEvery:  250 * time.Millisecond,
		HeartbeatEvery: 45 * time.Second,
		BackfillMaxAge: 45 * time.Minute,
	}
}

func envBool(key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func defaultRadioLogPath() string {
	if custom := strings.TrimSpace(os.Getenv("EFT_RADIO_LOG")); custom != "" {
		return custom
	}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		return filepath.Join(local, "EftShtab", "radio.log")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "eft-shtab", "radio.log")
	}
	return "radio.log"
}

// parseRadioArgs parses flags for `eft-radio radio ...` or companion flags passed from main.go.
func parseRadioArgs(args []string) (radioConfig, error) {
	cfg := defaultRadioConfig()
	fs := flag.NewFlagSet("radio", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.PortalURL, "portal", cfg.PortalURL, "EFT Helper portal URL")
	fs.StringVar(&cfg.PortalURL, "url", cfg.PortalURL, "Alias for -portal (EFT Helper portal URL)")
	fs.StringVar(&cfg.Token, "token", cfg.Token, "Personal radio bearer token")
	fs.StringVar(&cfg.SSHHost, "ssh", cfg.SSHHost, "Optional SSH destination user@host for admin relay")
	fs.StringVar(&cfg.LogsDir, "logs-dir", cfg.LogsDir, "Override EFT Logs directory")
	fs.StringVar(&cfg.ScreenshotsDir, "screenshots-dir", cfg.ScreenshotsDir, "Override EFT Screenshots directory")
	fs.StringVar(&cfg.LogFile, "log-file", cfg.LogFile, "Companion log file path")
	fs.BoolVar(&cfg.Backfill, "backfill", cfg.Backfill, "Read recent session logs on startup")
	fs.BoolVar(&cfg.PruneNavShots, "prune-nav-shots", cfg.PruneNavShots, "Delete PrtScn nav screenshots after parsing coordinates")
	fs.BoolVar(&cfg.EnableHotkeys, "hotkeys", cfg.EnableHotkeys, "Enable Windows global hotkeys Ctrl+Alt+1..5")
	fs.BoolVar(&cfg.Beep, "beep", cfg.Beep, "Play short system beep on hotkey trigger")
	if err := fs.Parse(args); err != nil {
		return radioConfig{}, err
	}
	if err := cfg.validate(); err != nil {
		return radioConfig{}, err
	}
	return cfg, nil
}

func (c *radioConfig) normalize() {
	if c.LogPollEvery <= 0 {
		c.LogPollEvery = 350 * time.Millisecond
	}
	if c.ShotPollEvery <= 0 {
		c.ShotPollEvery = 250 * time.Millisecond
	}
	if c.HeartbeatEvery <= 0 {
		c.HeartbeatEvery = 45 * time.Second
	}
	if c.BackfillMaxAge <= 0 {
		c.BackfillMaxAge = 45 * time.Minute
	}
	if c.LogFile == "" {
		c.LogFile = defaultRadioLogPath()
	}
	c.PortalURL = strings.TrimRight(strings.TrimSpace(c.PortalURL), "/")
	c.Token = strings.TrimSpace(c.Token)
	c.SSHHost = strings.TrimSpace(c.SSHHost)
}

func (c radioConfig) validate() error {
	hasHTTP := c.PortalURL != "" && c.Token != ""
	hasSSH := c.SSHHost != ""
	if !hasHTTP && !hasSSH {
		return errors.New("configure --portal + --token (or EFT_PORTAL_URL + EFT_RADIO_TOKEN) or --ssh user@host")
	}
	if c.PortalURL != "" {
		u, err := url.Parse(c.PortalURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("invalid portal URL %q", c.PortalURL)
		}
		if c.Token == "" {
			return errors.New("radio token is required when portal URL is set")
		}
	}
	return nil
}

// radioLogger writes structured timestamped lines with automatic ~2MB size rotation.
type radioLogger struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	mirror  io.Writer // optional stderr/buffer mirror for tests
}

func newRadioLogger(path string, maxSize int64) *radioLogger {
	if maxSize <= 0 {
		maxSize = 2 << 20 // 2 MiB
	}
	return &radioLogger{path: path, maxSize: maxSize}
}

func (l *radioLogger) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	line := fmt.Sprintf("%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.mirror != nil {
		_, _ = io.WriteString(l.mirror, line)
	}
	if l.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(l.path); err == nil && info.Size()+int64(len(line)) > l.maxSize {
		backup := l.path + ".1"
		_ = os.Remove(backup)
		_ = os.Rename(l.path, backup)
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = io.WriteString(f, line)
	_ = f.Close()
}

// radioTransport delivers companion events to eft-shtab over HTTP or SSH control.sock relay.
type radioTransport interface {
	Send(ctx context.Context, ev radioEventMsg) error
}

// httpRadioClient posts RadioEvent payloads to POST /api/radio/event with Bearer auth
// and exponential backoff retries on transient network / 5xx / 429 failures.
type httpRadioClient struct {
	endpoint   string
	token      string
	client     *http.Client
	maxRetries int
	baseDelay  time.Duration
	maxDelay   time.Duration
	logf       func(string, ...any)
}

func newHTTPRadioClient(portalURL, token string, logf func(string, ...any)) *httpRadioClient {
	return &httpRadioClient{
		endpoint:   strings.TrimRight(portalURL, "/") + "/api/radio/event",
		token:      token,
		client:     &http.Client{Timeout: 10 * time.Second},
		maxRetries: 4,
		baseDelay:  350 * time.Millisecond,
		maxDelay:   6 * time.Second,
		logf:       logf,
	}
}

func (c *httpRadioClient) Send(ctx context.Context, ev radioEventMsg) error {
	if ev.TS == 0 {
		ev.TS = time.Now().Unix()
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	delay := c.baseDelay
	if delay <= 0 {
		delay = 350 * time.Millisecond
	}
	maxDelay := c.maxDelay
	if maxDelay <= 0 {
		maxDelay = 6 * time.Second
	}
	attempts := c.maxRetries + 1
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("User-Agent", "eft-radio/2.1")

		resp, err := c.client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if c.logf != nil && ev.Type != "heartbeat" {
					c.logf("INFO http: sent event=%s status=%d resp=%s", ev.Type, resp.StatusCode, strings.TrimSpace(string(body)))
				}
				return nil
			}
			// Permanent client errors (400/401/403/404) should not retry blindly.
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
				return fmt.Errorf("radio event rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
			lastErr = fmt.Errorf("radio endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		} else {
			lastErr = err
		}

		if attempt == attempts {
			break
		}
		if c.logf != nil {
			c.logf("WARN http: attempt %d/%d for event=%s failed (%v); retrying in %s", attempt, attempts, ev.Type, lastErr, delay)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
	return lastErr
}

// sshRadioTransport relays radio events over the admin's existing SSH connection into
// `control.sock` (`event <json>\n` protocol via `.local/bin/eft-shtab relay-event` or fallback).
type sshRadioTransport struct {
	host       string
	remoteCmd  string
	execRunner func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
	logf       func(string, ...any)
}

func newSSHRadioTransport(host string, logf func(string, ...any)) *sshRadioTransport {
	return &sshRadioTransport{
		host:      host,
		remoteCmd: ".local/bin/eft-shtab relay-event",
		execRunner: func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin = bytes.NewReader(stdin)
			return cmd.CombinedOutput()
		},
		logf: logf,
	}
}

func (s *sshRadioTransport) Send(ctx context.Context, ev radioEventMsg) error {
	if ev.TS == 0 {
		ev.TS = time.Now().Unix()
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	// Prefix with "event " line format supported by control.sock.
	line := append([]byte("event "), raw...)
	line = append(line, '\n')

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := []string{
		"-T",
		"-oBatchMode=yes",
		"-oConnectTimeout=6",
		"-oServerAliveInterval=20",
		s.host,
		s.remoteCmd,
	}
	out, err := s.execRunner(reqCtx, "ssh", args, line)
	if err != nil {
		return fmt.Errorf("ssh radio relay failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	// Always validate JSON response when relay-event replies with a RadioEventResp.
	trimmedOut := strings.TrimSpace(string(out))
	if trimmedOut != "" {
		var resp radioEventResponse
		if jsonErr := json.Unmarshal([]byte(trimmedOut), &resp); jsonErr == nil && !resp.OK && resp.Message != "" {
			return fmt.Errorf("ssh radio relay rejected event: %s", resp.Message)
		}
	}
	if s.logf != nil && ev.Type != "heartbeat" {
		s.logf("INFO ssh: relayed event=%s to %s resp=%s", ev.Type, s.host, trimmedOut)
	}
	return nil
}

// dualRadioTransport tries the primary transport (HTTP radio token) first and falls back
// to SSH control.sock relay when configured.
type dualRadioTransport struct {
	primary  radioTransport
	fallback radioTransport
	logf     func(string, ...any)
}

func (d *dualRadioTransport) Send(ctx context.Context, ev radioEventMsg) error {
	if d.primary != nil {
		err := d.primary.Send(ctx, ev)
		if err == nil || d.fallback == nil {
			return err
		}
		if d.logf != nil {
			d.logf("WARN transport: primary failed (%v), trying SSH fallback", err)
		}
	}
	if d.fallback != nil {
		return d.fallback.Send(ctx, ev)
	}
	return errors.New("no radio transport configured")
}

// buildRadioTransport constructs the configured HTTP/SSH event transport.
func buildRadioTransport(cfg radioConfig, logf func(string, ...any)) (radioTransport, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	var primary, fallback radioTransport
	if cfg.PortalURL != "" && cfg.Token != "" {
		primary = newHTTPRadioClient(cfg.PortalURL, cfg.Token, logf)
	}
	if cfg.SSHHost != "" {
		sshT := newSSHRadioTransport(cfg.SSHHost, logf)
		if primary == nil {
			primary = sshT
		} else {
			fallback = sshT
		}
	}
	return &dualRadioTransport{primary: primary, fallback: fallback, logf: logf}, nil
}

// discoverEFTLogsDir locates Escape from Tarkov's Logs directory via override, Windows registry,
// and standard BSG install paths.
func discoverEFTLogsDir(override string) string {
	if dir := strings.TrimSpace(override); dir != "" {
		return dir
	}
	candidates := make([]string, 0, 12)
	for _, installDir := range discoverEFTInstallFromRegistry() {
		candidates = append(candidates,
			filepath.Join(installDir, "Logs"),
			filepath.Join(installDir, "EFT", "Logs"),
		)
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Battlestate Games", "Escape from Tarkov", "Logs"),
			filepath.Join(pf, "Battlestate Games", "EFT", "Logs"),
		)
	}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		candidates = append(candidates,
			filepath.Join(pf86, "Battlestate Games", "Escape from Tarkov", "Logs"),
			filepath.Join(pf86, "Battlestate Games", "EFT", "Logs"),
		)
	}
	for _, drive := range []string{"C:", "D:", "E:", "F:"} {
		candidates = append(candidates,
			filepath.Join(drive+`\`, "Battlestate Games", "EFT", "Logs"),
			filepath.Join(drive+`\`, "Battlestate Games", "Escape from Tarkov", "Logs"),
			filepath.Join(drive+`\`, "EFT", "Logs"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// discoverEFTScreenshotsDir locates `%USERPROFILE%\Documents\Escape from Tarkov\Screenshots`
// (or explicit EFT_SCREENSHOTS_DIR override).
func discoverEFTScreenshotsDir(override string) string {
	if dir := strings.TrimSpace(override); dir != "" {
		return dir
	}
	var homes []string
	if up := strings.TrimSpace(os.Getenv("USERPROFILE")); up != "" {
		homes = append(homes, up)
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		homes = append(homes, h)
	}
	var candidates []string
	for _, home := range homes {
		candidates = append(candidates,
			filepath.Join(home, "Documents", "Escape from Tarkov", "Screenshots"),
			filepath.Join(home, "OneDrive", "Documents", "Escape from Tarkov", "Screenshots"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

// --- Map name normalization ---

var eftMapNameAliases = map[string]string{
	// Ground Zero
	"sandbox":                  "ground-zero",
	"sandbox_high":             "ground-zero",
	"sandbox_start":            "ground-zero",
	"sandboxhigh":              "ground-zero",
	"sandboxstart":             "ground-zero",
	"groundzero":               "ground-zero",
	"ground-zero":              "ground-zero",
	"ground-zero-21":           "ground-zero",
	"ground-zero-tutorial":     "ground-zero",
	"ground_zero":              "ground-zero",
	"ground zero":              "ground-zero",
	"ground zero 21+":          "ground-zero",
	"эпицентр":                 "ground-zero",
	"653e6760052c01c1c805532f": "ground-zero",
	"65b8d6f5cdde2479cb2a3125": "ground-zero",
	// Customs
	"bigmap":                   "customs",
	"customs":                  "customs",
	"таможня":                  "customs",
	"56f40101d2720b2a4d8b45d6": "customs",
	// Woods
	"woods":                    "woods",
	"лес":                      "woods",
	"5704e3c2d2720bac5b8b4567": "woods",
	// Shoreline
	"shoreline":                "shoreline",
	"берег":                    "shoreline",
	"5704e554d2720bac5b8b456e": "shoreline",
	// Interchange
	"interchange":              "interchange",
	"shopping_mall":            "interchange",
	"shoppingmall":             "interchange",
	"развязка":                 "interchange",
	"5714dbc024597771384a510d": "interchange",
	// Reserve
	"rezervbase":               "reserve",
	"rezerv_base":              "reserve",
	"reserve":                  "reserve",
	"резерв":                   "reserve",
	"5704e5fad2720bc05b8b4567": "reserve",
	// Lighthouse
	"lighthouse":               "lighthouse",
	"маяк":                     "lighthouse",
	"5704e4dad2720bb55b8b4567": "lighthouse",
	// Streets of Tarkov
	"tarkovstreets":            "streets-of-tarkov",
	"tarkov_streets":           "streets-of-tarkov",
	"city":                     "streets-of-tarkov",
	"streets":                  "streets-of-tarkov",
	"streetsoftarkov":          "streets-of-tarkov",
	"streets-of-tarkov":        "streets-of-tarkov",
	"streets of tarkov":        "streets-of-tarkov",
	"улицы таркова":            "streets-of-tarkov",
	"5714dc692459777137212e12": "streets-of-tarkov",
	// Factory
	"factory4_day":             "factory",
	"factory4_night":           "factory",
	"factory_day":              "factory",
	"factory_night":            "factory",
	"night-factory":            "factory",
	"factory4":                 "factory",
	"factory":                  "factory",
	"завод":                    "factory",
	"55f2d3fd4bdc2d5f408b4567": "factory",
	"59fc81d786f774390775787e": "factory",
	// The Lab
	"laboratory":               "labs",
	"laboratory_dark":          "labs",
	"the-lab-dark":             "labs",
	"labs":                     "labs",
	"thelab":                   "labs",
	"the lab":                  "labs",
	"the-lab":                  "labs",
	"лаборатория":              "labs",
	"5b0fc42d86f7744a585f9105": "labs",
	"6a294a5b5eb5f9a1700417b7": "labs",
	// Terminal
	"terminal":                 "terminal",
	"терминал":                 "terminal",
	"65cc8f81a9aac3e77d0cfd3e": "terminal",
	// End of the Line (Patch 1.4.0.0 12th map — cover likely BSG internal IDs & display names)
	"endoftheline":    "end-of-the-line",
	"end-of-the-line": "end-of-the-line",
	"end_of_the_line": "end-of-the-line",
	"end of the line": "end-of-the-line",
	"eotl":            "end-of-the-line",
	"endline":         "end-of-the-line",
	"end_line":        "end-of-the-line",
	"metro":           "end-of-the-line",
	"depot":           "end-of-the-line",
	"конечная":        "end-of-the-line",
	"тупик":           "end-of-the-line",
}

// normalizeEFTMap converts BSG internal location codes (bigmap, Sandbox_high, TarkovStreets,
// shopping_mall, city, RezervBase, factory4_day, EndOfTheLine, etc.), ObjectIDs, or RU/EN titles into canonical slugs.
func normalizeEFTMap(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, `"'.,;:`))
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if slug, ok := eftMapNameAliases[lower]; ok {
		return slug
	}
	compact := strings.NewReplacer(" ", "", "-", "", "_", "", ".", "").Replace(lower)
	if slug, ok := eftMapNameAliases[compact]; ok {
		return slug
	}
	// Defensive substring matching for BSG variants like "Sandbox_high_preset" or "EndOfTheLine_01"
	switch {
	case strings.Contains(compact, "endoftheline") || strings.Contains(compact, "endline") || strings.Contains(lower, "конечн"):
		return "end-of-the-line"
	case strings.Contains(compact, "sandbox") || strings.Contains(compact, "groundzero"):
		return "ground-zero"
	case strings.Contains(compact, "bigmap") || strings.Contains(compact, "customs"):
		return "customs"
	case strings.Contains(compact, "tarkovstreets") || strings.Contains(compact, "streets") || compact == "city" || strings.HasPrefix(compact, "citypreset"):
		return "streets-of-tarkov"
	case strings.Contains(compact, "rezerv") || strings.Contains(compact, "reserve"):
		return "reserve"
	case strings.Contains(compact, "factory"):
		return "factory"
	case strings.Contains(compact, "interchange") || strings.Contains(compact, "shoppingmall"):
		return "interchange"
	case strings.Contains(compact, "shoreline"):
		return "shoreline"
	case strings.Contains(compact, "lighthouse"):
		return "lighthouse"
	case strings.Contains(compact, "woods"):
		return "woods"
	case strings.Contains(compact, "laboratory") || compact == "labs":
		return "labs"
	case strings.Contains(compact, "terminal"):
		return "terminal"
	default:
		return ""
	}
}

// --- Passive EFT Client Log Parser (TarkovMonitor-compatible, defensive for Patch 1.4.0.0) ---

var (
	// Timestamp at start of BSG client log lines: "2026-12-26 14:21:05.123 +03:00|..."
	reEFTLogTimestamp = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:\s*[+-]\d{2}:\d{2})?)\|`)

	// Application log: scene preset / map loading lines (TarkovMonitor + Tarkov-Nexus patterns).
	// Examples:
	//   application|scene preset path:maps/shopping_mall.bundle
	//   application|scene preset path:maps/city_preset.bundle
	//   application|TRACE-NetworkGameCreate profileStatus: ... Location: Sandbox_high, shortId: ABC123
	//   application|[Transit] Locations: bigmap -> factory4_day
	reMapPresetPath = regexp.MustCompile(`(?i)scene preset path:maps/([a-z0-9_-]+?)(?:_preset)?\.bundle`)
	reMapLocationKV = regexp.MustCompile(`(?i)\bLocation\s*[:=]\s*["']?([A-Za-z0-9 _-]+?)["']?(?:[,;|\}\]]|\s+\w+[:=]|\s*$)`)
	reMapTransit    = regexp.MustCompile(`(?i)\[Transit\].*\bLocations:\s*([^\r\n]+)`)
	reMapGroupJSON  = regexp.MustCompile(`(?i)"location"\s*:\s*"([^"]+)"`)

	// Raid start / matching complete / entering game world.
	// Examples:
	//   application|GameStarted / application|MatchingCompleted / GameWorld.OnGameStarted
	reRaidStart = regexp.MustCompile(`(?i)(?:\bGameStarted\b|GameWorld\.OnGameStarted|\bStartGame\b|Session mode:.*GameStarted|matching completed|client ready to start raid|GamePrepared)`)

	// Raid end / extraction / KIA / MIA / Run-through / post-raid menu return.
	// Examples:
	//   Got notification | UserMatchOver
	//   LocalRaidEnded exitStatus: Survived
	//   application|Init: pstrGameVersion: ... (when returning to menu from an active raid)
	//   application|Network game matching aborted / cancelled
	reRaidEndLine     = regexp.MustCompile(`(?i)(?:\bGameEnded\b|\bRaidEnded\b|\bLocalRaidEnded\b|exitStatus\s*[:=]|SessionEnded|NetworkGameSession\.Disconnect|StopGame\b|Got notification\s*\|\s*UserMatchOver)`)
	rePostRaidInit    = regexp.MustCompile(`(?i)application\|Init:\s*pstrGameVersion:`)
	reMatchAborted    = regexp.MustCompile(`(?i)Network game matching (?:aborted|cancelled)`)
	reExitStatusVal   = regexp.MustCompile(`(?i)["']?exitStatus["']?\s*[:=]\s*["']?([A-Za-z_ ]+)["']?`)
	reNotifChatHeader = regexp.MustCompile(`(?i)Got notification\s*\|\s*ChatMessageReceived`)
	reNotifMatchOver  = regexp.MustCompile(`(?i)Got notification\s*\|\s*UserMatchOver`)

	// Notification / quest events (from *notifications*.log or JSON notification lines).
	// BSG notification message types:
	//   10 = QuestStart, 11 = QuestFail, 12 = QuestSuccess (in ChatMessage / NotificationManager)
	//   Also explicit string types like "QuestStart", "QuestSuccess", "QuestFail",
	//   "TaskStarted", "TaskCompleted", "TaskFailed", or templateId in JSON payload.
	reQuestNotifJSON = regexp.MustCompile(`(?i)"type"\s*:\s*(?:"?(?:10|11|12|QuestStart|QuestFail|QuestSuccess|TaskStarted|TaskCompleted|TaskFailed|new_message)"?).*"templateId"\s*:\s*"([a-f0-9]{24})`)
	reTemplateID     = regexp.MustCompile(`(?i)"templateId"\s*:\s*"([a-f0-9]{24})([^"]*)"`)
	reNotifTypeNum   = regexp.MustCompile(`(?i)"type"\s*:\s*(\d+)`)
	reNotifTypeStr   = regexp.MustCompile(`(?i)"type"\s*:\s*"([A-Za-z_]+)"`)
	reQuestTextEvent = regexp.MustCompile(`(?i)\b(QuestStart|QuestSuccess|QuestFail|TaskStarted|TaskCompleted|TaskFailed)\b[^a-f0-9]{0,40}([a-f0-9]{24})`)
)

// eftLogParser maintains lightweight per-session deduplication state and multiline
// JSON notification buffers (for BSG's multiline `Got notification | ChatMessageReceived` blocks).
type eftLogParser struct {
	mu              sync.Mutex
	currentMap      string
	raidActive      bool
	lastEventKey    string
	lastEventAt     time.Time
	seenQuestEvents map[string]time.Time
	pendingJSON     map[string]*pendingNotifBlock
	logf            func(string, ...any)
}

type pendingNotifBlock struct {
	kind    string // "chat" or "match_over"
	ts      time.Time
	buf     strings.Builder
	depth   int
	started bool
}

func newEFTLogParser(logf func(string, ...any)) *eftLogParser {
	return &eftLogParser{
		seenQuestEvents: make(map[string]time.Time),
		pendingJSON:     make(map[string]*pendingNotifBlock),
		logf:            logf,
	}
}

func (p *eftLogParser) CurrentMap() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.currentMap
}

// ParseLine inspects a single EFT log line (from *application*.log or *notifications*.log)
// and emits 0 or more normalized radioEventMsg values. Supports both single-line and
// TarkovMonitor-style multiline JSON notification payloads. Never panics on malformed lines.
func (p *eftLogParser) ParseLine(sourceFile, line string, now time.Time) []radioEventMsg {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	ts := parseEFTLineTimestamp(line, now)
	fileKey := strings.ToLower(filepath.Base(sourceFile))
	isNotifFile := strings.Contains(fileKey, "notification")

	// 0. Continue accumulating any active multiline JSON notification block for this file.
	var events []radioEventMsg
	if completed, kind, blockTS, handled := p.feedMultilineNotification(fileKey, line); handled {
		if completed != "" {
			if kind == "chat" {
				if qEv, ok := parseQuestLogLine(completed, blockTS); ok {
					if p.allowQuestEvent(qEv.Type+":"+qEv.QuestID, now) {
						return []radioEventMsg{qEv}
					}
				}
			} else if kind == "match_over" {
				outcome := parseRaidOutcome(completed)
				mapSlug := parseMapLoadingLine(completed)
				p.mu.Lock()
				if mapSlug == "" {
					mapSlug = p.currentMap
				}
				p.raidActive = false
				p.mu.Unlock()
				if p.allowEvent("raid_end:"+mapSlug+":"+outcome, now, 5*time.Second) {
					return []radioEventMsg{{
						Type:    "raid_end",
						Map:     mapSlug,
						Outcome: outcome,
						TS:      blockTS.Unix(),
					}}
				}
			}
		}
		return nil
	} else if kind == "match_over" {
		// Header-only UserMatchOver followed immediately by another timestamped log entry:
		// flush raid_end before parsing the current line.
		p.mu.Lock()
		mapSlug := p.currentMap
		p.raidActive = false
		p.mu.Unlock()
		if p.allowEvent("raid_end:"+mapSlug+":", now, 5*time.Second) {
			events = append(events, radioEventMsg{Type: "raid_end", Map: mapSlug, TS: blockTS.Unix()})
		}
	}

	// 1. Quest notifications (single-line JSON, multiline `Got notification | ChatMessageReceived`, or explicit text).
	if qEv, ok := parseQuestLogLine(line, ts); ok {
		if p.allowQuestEvent(qEv.Type+":"+qEv.QuestID, now) {
			events = append(events, qEv)
		}
		return events
	}
	if reNotifChatHeader.MatchString(line) {
		// No inline JSON succeeded on header line -> start multiline JSON collector for following lines.
		p.startMultilineNotification(fileKey, "chat", ts, line)
		return nil
	}
	if reNotifMatchOver.MatchString(line) {
		// If inline JSON has outcome/location, emit immediately; otherwise wait briefly or emit on complete block.
		if strings.Contains(line, "{") && strings.Contains(line, "}") {
			outcome := parseRaidOutcome(line)
			mapSlug := parseMapLoadingLine(line)
			p.mu.Lock()
			if mapSlug == "" {
				mapSlug = p.currentMap
			}
			p.raidActive = false
			p.mu.Unlock()
			if p.allowEvent("raid_end:"+mapSlug+":"+outcome, now, 5*time.Second) {
				events = append(events, radioEventMsg{Type: "raid_end", Map: mapSlug, Outcome: outcome, TS: ts.Unix()})
			}
			return events
		}
		p.startMultilineNotification(fileKey, "match_over", ts, line)
		// Also emit raid_end cleanly if there is no JSON body after UserMatchOver by waiting for '{' or
		// letting a subsequent timestamped line flush it.
		return nil
	}
	if isNotifFile {
		// Notifications logs can also occasionally contain location/exitStatus messages, skip unrelated noise.
		lower := strings.ToLower(line)
		if !strings.Contains(lower, "location") && !strings.Contains(lower, "exitstatus") {
			return nil
		}
	}

	// 2. Map loading detection (scene preset path, TRACE-NetworkGameCreate Location, or [Transit] Locations).
	if mapSlug := parseMapLoadingLine(line); mapSlug != "" {
		p.mu.Lock()
		changed := p.currentMap != mapSlug || !p.raidActive
		p.currentMap = mapSlug
		p.mu.Unlock()
		if changed && p.allowEvent("map_loading:"+mapSlug, now, 3*time.Second) {
			events = append(events, radioEventMsg{
				Type: "map_loading",
				Map:  mapSlug,
				TS:   ts.Unix(),
			})
		}
	}

	// 3. Matching aborted/cancelled (reset active flag without emitting raid_end).
	if reMatchAborted.MatchString(line) {
		p.mu.Lock()
		p.raidActive = false
		p.mu.Unlock()
		return events
	}

	// 4. Raid end detection (explicit raid end lines OR post-raid menu return `application|Init: pstrGameVersion:`).
	if reRaidEndLine.MatchString(line) || rePostRaidInit.MatchString(line) {
		outcome := parseRaidOutcome(line)
		p.mu.Lock()
		mapSlug := p.currentMap
		wasActive := p.raidActive
		p.raidActive = false
		p.mu.Unlock()
		if (wasActive || outcome != "") && p.allowEvent("raid_end:"+mapSlug+":"+outcome, now, 5*time.Second) {
			events = append(events, radioEventMsg{
				Type:    "raid_end",
				Map:     mapSlug,
				Outcome: outcome,
				TS:      ts.Unix(),
			})
		}
		return events
	}

	// 5. Raid start detection.
	if reRaidStart.MatchString(line) {
		p.mu.Lock()
		mapSlug := p.currentMap
		alreadyActive := p.raidActive
		p.raidActive = true
		p.mu.Unlock()
		if !alreadyActive && p.allowEvent("raid_start:"+mapSlug, now, 5*time.Second) {
			events = append(events, radioEventMsg{
				Type: "raid_start",
				Map:  mapSlug,
				TS:   ts.Unix(),
			})
		}
	}

	return events
}

func (p *eftLogParser) startMultilineNotification(fileKey, kind string, ts time.Time, headerLine string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	blk := &pendingNotifBlock{kind: kind, ts: ts}
	if idx := strings.IndexByte(headerLine, '{'); idx >= 0 {
		frag := headerLine[idx:]
		blk.buf.WriteString(frag)
		blk.started = true
		blk.depth = braceDelta(frag)
	}
	p.pendingJSON[fileKey] = blk
}

// feedMultilineNotification appends continuation lines to an open multiline notification block.
// Returns handled=true if the line was consumed as part of the JSON block; if a new timestamped
// log entry starts before '{' was seen (e.g. header-only `UserMatchOver`), it flushes and returns handled=false.
func (p *eftLogParser) feedMultilineNotification(fileKey, line string) (payload, kind string, ts time.Time, handled bool) {
	p.mu.Lock()
	blk, ok := p.pendingJSON[fileKey]
	if !ok {
		p.mu.Unlock()
		return "", "", time.Time{}, false
	}

	// If a brand-new timestamped log entry begins before a JSON object completed, abandon/flush the block.
	if reEFTLogTimestamp.MatchString(line) {
		k := blk.kind
		t := blk.ts
		wasStarted := blk.started
		delete(p.pendingJSON, fileKey)
		p.mu.Unlock()
		if k == "match_over" && !wasStarted {
			return "", "match_over", t, false
		}
		return "", "", time.Time{}, false
	}

	if !blk.started {
		idx := strings.IndexByte(line, '{')
		if idx < 0 {
			delete(p.pendingJSON, fileKey)
			p.mu.Unlock()
			return "", "", time.Time{}, false
		}
		frag := line[idx:]
		blk.buf.WriteString(frag)
		blk.started = true
		blk.depth = braceDelta(frag)
	} else {
		blk.buf.WriteByte('\n')
		blk.buf.WriteString(line)
		blk.depth += braceDelta(line)
	}

	// Guard against runaway unbalanced JSON blocks (>64KB).
	if blk.buf.Len() > 64<<10 {
		delete(p.pendingJSON, fileKey)
		p.mu.Unlock()
		return "", "", time.Time{}, true
	}

	if blk.started && blk.depth <= 0 {
		out := blk.buf.String()
		k := blk.kind
		t := blk.ts
		delete(p.pendingJSON, fileKey)
		p.mu.Unlock()
		return out, k, t, true
	}
	p.mu.Unlock()
	return "", "", time.Time{}, true
}

func braceDelta(s string) int {
	delta := 0
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inStr {
			escaped = true
			continue
		}
		if c == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		if c == '{' {
			delta++
		} else if c == '}' {
			delta--
		}
	}
	return delta
}

func (p *eftLogParser) allowEvent(key string, now time.Time, window time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastEventKey == key && now.Sub(p.lastEventAt) < window {
		return false
	}
	p.lastEventKey = key
	p.lastEventAt = now
	return true
}

func (p *eftLogParser) allowQuestEvent(key string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prev, ok := p.seenQuestEvents[key]; ok && now.Sub(prev) < 2*time.Minute {
		return false
	}
	// Bound map size defensively.
	if len(p.seenQuestEvents) > 256 {
		for k, t := range p.seenQuestEvents {
			if now.Sub(t) > 10*time.Minute {
				delete(p.seenQuestEvents, k)
			}
		}
	}
	p.seenQuestEvents[key] = now
	return true
}

func parseEFTLineTimestamp(line string, fallback time.Time) time.Time {
	m := reEFTLogTimestamp.FindStringSubmatch(line)
	if len(m) < 2 {
		return fallback
	}
	raw := m[1]
	layouts := []string{
		"2006-01-02 15:04:05.999 -07:00",
		"2006-01-02 15:04:05.999999 -07:00",
		"2006-01-02 15:04:05 -07:00",
		"2006-01-02 15:04:05.999-07:00",
		"2006-01-02 15:04:05.999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return fallback
}

func parseMapLoadingLine(line string) string {
	if m := reMapPresetPath.FindStringSubmatch(line); len(m) == 2 {
		if slug := normalizeEFTMap(m[1]); slug != "" {
			return slug
		}
	}
	if m := reMapTransit.FindStringSubmatch(line); len(m) == 2 {
		parts := strings.Split(m[1], "->")
		for i := len(parts) - 1; i >= 0; i-- {
			if slug := normalizeEFTMap(parts[i]); slug != "" {
				return slug
			}
		}
	}
	if m := reMapLocationKV.FindStringSubmatch(line); len(m) == 2 {
		if slug := normalizeEFTMap(m[1]); slug != "" {
			return slug
		}
	}
	if m := reMapGroupJSON.FindStringSubmatch(line); len(m) == 2 {
		if slug := normalizeEFTMap(m[1]); slug != "" {
			return slug
		}
	}
	return ""
}

func parseRaidOutcome(line string) string {
	if m := reExitStatusVal.FindStringSubmatch(line); len(m) == 2 {
		switch strings.ToLower(strings.TrimSpace(m[1])) {
		case "survived", "transit":
			return "survived"
		case "killed", "kia", "left":
			return "dead"
		case "missinginaction", "mia":
			return "mia"
		case "runner", "runthrough", "run_through":
			return "run"
		}
	}
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "survived"):
		return "survived"
	case strings.Contains(lower, "missinginaction"):
		return "mia"
	case strings.Contains(lower, "runner") || strings.Contains(lower, "runthrough"):
		return "run"
	case strings.Contains(lower, "killed") || strings.Contains(lower, "playerdied"):
		return "dead"
	default:
		return ""
	}
}

func parseQuestLogLine(line string, ts time.Time) (radioEventMsg, bool) {
	// Fast path: check for explicit text event + 24-hex templateId.
	if m := reQuestTextEvent.FindStringSubmatch(line); len(m) == 3 {
		evType := mapQuestEventKind(m[1])
		if evType != "" {
			return radioEventMsg{
				Type:    evType,
				QuestID: strings.ToLower(m[2]),
				TS:      ts.Unix(),
			}, true
		}
	}

	// JSON notification payload (BSG ChatMessage / NotificationManager).
	if strings.Contains(line, "{") && strings.Contains(strings.ToLower(line), "templateid") {
		if ev, ok := parseQuestJSONNotification(line, ts); ok {
			return ev, true
		}
		// Fallback regex for partially truncated/escaped notification JSON lines.
		if m := reTemplateID.FindStringSubmatch(line); len(m) >= 2 {
			questID := strings.ToLower(m[1])
			suffix := strings.ToLower(m[2])
			evType := ""
			switch {
			case strings.Contains(suffix, "success") || strings.Contains(suffix, "complete"):
				evType = "quest_completed"
			case strings.Contains(suffix, "fail"):
				evType = "quest_failed"
			case strings.Contains(suffix, "start") || strings.Contains(suffix, "description"):
				evType = "quest_started"
			}
			if evType == "" {
				if tm := reNotifTypeNum.FindStringSubmatch(line); len(tm) == 2 {
					evType = mapBSGMessageTypeCode(tm[1])
				} else if sm := reNotifTypeStr.FindStringSubmatch(line); len(sm) == 2 {
					evType = mapQuestEventKind(sm[1])
				}
			}
			if evType != "" {
				return radioEventMsg{Type: evType, QuestID: questID, TS: ts.Unix()}, true
			}
		}
	}
	return radioEventMsg{}, false
}

func parseQuestJSONNotification(line string, ts time.Time) (radioEventMsg, bool) {
	idx := strings.IndexByte(line, '{')
	if idx < 0 {
		return radioEventMsg{}, false
	}
	raw := line[idx:]
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return radioEventMsg{}, false
	}
	// BSG wraps notifications either flat or inside {"type":"new_message","message":{...}}.
	msgObj := payload
	if nested, ok := payload["message"].(map[string]any); ok {
		msgObj = nested
	} else if nested, ok := payload["data"].(map[string]any); ok {
		if m2, ok := nested["message"].(map[string]any); ok {
			msgObj = m2
		} else {
			msgObj = nested
		}
	}

	tmpl, _ := msgObj["templateId"].(string)
	if tmpl == "" {
		tmpl, _ = payload["templateId"].(string)
	}
	if len(tmpl) < 24 {
		return radioEventMsg{}, false
	}
	questID := strings.ToLower(tmpl[:24])
	if !isHex24(questID) {
		return radioEventMsg{}, false
	}
	suffix := strings.ToLower(tmpl[24:])

	evType := ""
	switch v := msgObj["type"].(type) {
	case float64:
		evType = mapBSGMessageTypeCode(strconv.Itoa(int(v)))
	case string:
		evType = mapQuestEventKind(v)
		if evType == "" {
			evType = mapBSGMessageTypeCode(v)
		}
	}
	if evType == "" {
		switch {
		case strings.Contains(suffix, "success") || strings.Contains(suffix, "complete"):
			evType = "quest_completed"
		case strings.Contains(suffix, "fail"):
			evType = "quest_failed"
		case strings.Contains(suffix, "start") || strings.Contains(suffix, "description"):
			evType = "quest_started"
		}
	}
	if evType == "" {
		return radioEventMsg{}, false
	}
	return radioEventMsg{
		Type:    evType,
		QuestID: questID,
		TS:      ts.Unix(),
	}, true
}

func mapBSGMessageTypeCode(code string) string {
	switch strings.TrimSpace(code) {
	case "10":
		return "quest_started"
	case "11":
		return "quest_failed"
	case "12":
		return "quest_completed"
	default:
		return ""
	}
}

func mapQuestEventKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "queststart", "taskstarted", "quest_started":
		return "quest_started"
	case "questsuccess", "taskcompleted", "quest_completed":
		return "quest_completed"
	case "questfail", "taskfailed", "quest_failed":
		return "quest_failed"
	default:
		return ""
	}
}

func isHex24(s string) bool {
	if len(s) != 24 {
		return false
	}
	for i := 0; i < 24; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// --- Passive PrtScn Screenshot GPS Parser & 3D->2D / Quaternion->Yaw Math ---

// BSG native screenshot filename format (verified against TarkovMonitor GameWatcher.cs):
//
//	YYYY-MM-DD[HH-MM]_X, Y, Z_rx, ry, rz, rw_version (0).png
//
// Example:
//
//	2026-12-26[14-30]_388.36, 2.64, -114.48_0.00027, 0.98771, -0.00171, 0.15626_8.60 (0).png
var reScreenshotCoords = regexp.MustCompile(
	`^\d{4}-\d{2}-\d{2}\[\d{2}-\d{2}\]_?` +
		`(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?)_?` +
		`(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?)` +
		`(?:_.*|\s*\(\d+\))?\.png$`,
)

// radioScreenshotPos holds parsed 3D coordinates and heading from a native BSG screenshot filename.
type radioScreenshotPos struct {
	X, Y, Z        float64
	QX, QY, QZ, QW float64
	Yaw            float64 // 0..360 degrees (0 = North, 90 = East, 180 = South, 270 = West)
}

// parseEFTScreenshotName parses BSG's native PrtScn screenshot filename into 3D position + yaw.
func parseEFTScreenshotName(name string) (radioScreenshotPos, bool) {
	base := filepath.Base(strings.TrimSpace(name))
	m := reScreenshotCoords.FindStringSubmatch(base)
	if len(m) != 8 {
		return radioScreenshotPos{}, false
	}
	vals := make([]float64, 7)
	for i := 0; i < 7; i++ {
		v, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return radioScreenshotPos{}, false
		}
		vals[i] = v
	}
	pos := radioScreenshotPos{
		X:  vals[0],
		Y:  vals[1],
		Z:  vals[2],
		QX: vals[3],
		QY: vals[4],
		QZ: vals[5],
		QW: vals[6],
	}
	pos.Yaw = quaternionToYawDegrees(pos.QX, pos.QY, pos.QZ, pos.QW)
	return pos, true
}

// quaternionToYawDegrees computes TarkovMonitor's exact world yaw in [0, 360) degrees
// from BSG's screenshot quaternion (rx, ry, rz, rw).
// Matches TarkovMonitor `GameWatcher.cs` QuarternionsToYaw(x=rx, z=ry, y=rz, w=rw):
//
//	sinyCosp = 2 * (rw*ry + rx*rz)
//	cosyCosp = 1 - 2 * (rz*rz + ry*ry)
//	worldYaw = atan2(sinyCosp, cosyCosp) * (180 / pi)
func quaternionToYawDegrees(rx, ry, rz, rw float64) float64 {
	norm := math.Sqrt(rx*rx + ry*ry + rz*rz + rw*rw)
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return 0
	}
	rx /= norm
	ry /= norm
	rz /= norm
	rw /= norm

	sinyCosp := 2.0 * (rw*ry + rx*rz)
	cosyCosp := 1.0 - 2.0*(rz*rz+ry*ry)
	deg := math.Atan2(sinyCosp, cosyCosp) * (180.0 / math.Pi)
	deg = math.Mod(math.Mod(deg, 360.0)+360.0, 360.0)
	if deg >= 360.0 || math.IsNaN(deg) {
		deg = 0
	}
	return math.Round(deg*10) / 10
}

// projectWorldToMapPercent maps Tarkov 3D world (X, Z) into 0..100% map coordinates
// using tarkov.dev bounds [[b0x, b0z], [b1x, b1z]] and coordinateRotation (0/90/180/270 deg).
// Also rotates yaw into map-image orientation so the facing cone matches the displayed map.
func projectWorldToMapPercent(mapSlug string, x, y, z, worldYaw float64) (mapX, mapY, mapYaw float64, floor string, ok bool) {
	spec, exists := defaultRadioMapBounds[mapSlug]
	if !exists {
		return 0, 0, worldYaw, "", false
	}
	return projectWithBounds(spec, x, y, z, worldYaw)
}

func projectWithBounds(spec radioMapBounds, x, y, z, worldYaw float64) (mapX, mapY, mapYaw float64, floor string, ok bool) {
	b0x, b0z := spec.Bounds[0][0], spec.Bounds[0][1]
	b1x, b1z := spec.Bounds[1][0], spec.Bounds[1][1]
	if b0x == b1x || b0z == b1z {
		return 0, 0, worldYaw, "", false
	}

	// Normalize within bounds preserving corner direction (tarkov.dev bounds are oriented
	// to match the SVG coordinate system; apply coordinateRotation for 90/270 swaps).
	rad := spec.Rotation * math.Pi / 180.0
	cosR := math.Round(math.Cos(rad))
	sinR := math.Round(math.Sin(rad))

	rot := func(px, pz float64) (float64, float64) {
		return px*cosR - pz*sinR, px*sinR + pz*cosR
	}

	rx, rz := rot(x, z)
	r0x, r0z := rot(b0x, b0z)
	r1x, r1z := rot(b1x, b1z)

	minX, maxX := math.Min(r0x, r1x), math.Max(r0x, r1x)
	minZ, maxZ := math.Min(r0z, r1z), math.Max(r0z, r1z)
	if maxX == minX || maxZ == minZ {
		return 0, 0, worldYaw, "", false
	}

	u := ((rx - minX) / (maxX - minX)) * 100.0
	// Image Y grows downward while world +Z grows upward (North).
	v := (1.0 - (rz-minZ)/(maxZ-minZ)) * 100.0

	if u < 0 {
		u = 0
	} else if u > 100 {
		u = 100
	}
	if v < 0 {
		v = 0
	} else if v > 100 {
		v = 100
	}

	// Screen icon rotation (0° = pointing UP on map image, clockwise), matching tarkov-dev index.jsx:2360-2364.
	addRot := spec.Rotation
	if spec.Rotation == 90 || spec.Rotation == 270 {
		addRot += 180
	}
	adjYaw := math.Mod(math.Mod(worldYaw+addRot, 360.0)+360.0, 360.0)
	if adjYaw >= 360.0 {
		adjYaw = 0
	}

	for _, f := range spec.Floors {
		if y >= f.MinY && y < f.MaxY {
			floor = f.Name
			break
		}
	}

	return math.Round(u*100) / 100, math.Round(v*100) / 100, math.Round(adjYaw*10) / 10, floor, true
}

// --- Passive File Tailer & Session Directory Watcher ---

// radioFileTailer tails a single log file read-only without locking it against EFT writes.
// Handles file truncation/rotation and partial trailing lines cleanly.
type radioFileTailer struct {
	path    string
	offset  int64
	partial string
}

func newRadioFileTailer(path string, fromStart bool) (*radioFileTailer, error) {
	t := &radioFileTailer{path: path}
	if !fromStart {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		t.offset = info.Size()
	}
	return t, nil
}

// ReadLines reads any newly appended complete lines from the file in read-only mode.
func (t *radioFileTailer) ReadLines() ([]string, error) {
	f, err := os.Open(t.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// Handle log truncation / recreation cleanly.
	if info.Size() < t.offset {
		t.offset = 0
		t.partial = ""
	}
	if info.Size() == t.offset {
		return nil, nil
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil, err
	}

	// Read bounded chunk per poll tick so huge historic logs cannot spike memory.
	const maxChunk = 512 << 10
	buf := make([]byte, min(info.Size()-t.offset, maxChunk))
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	t.offset += int64(n)

	data := t.partial + string(buf[:n])
	var lines []string
	for {
		nl := strings.IndexByte(data, '\n')
		if nl < 0 {
			t.partial = data
			break
		}
		line := strings.TrimRight(data[:nl], "\r")
		if line != "" {
			lines = append(lines, line)
		}
		data = data[nl+1:]
	}
	return lines, nil
}

// newestEFTLogSession returns the newest `log_*` subfolder under logsDir (by modtime, then name).
func newestEFTLogSession(logsDir string) (string, time.Time, error) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return "", time.Time{}, err
	}
	type candidate struct {
		path    string
		name    string
		modTime time.Time
	}
	var dirs []candidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(e.Name()), "log_") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		dirs = append(dirs, candidate{
			path:    filepath.Join(logsDir, e.Name()),
			name:    e.Name(),
			modTime: info.ModTime(),
		})
	}
	if len(dirs) == 0 {
		return "", time.Time{}, nil
	}
	sort.Slice(dirs, func(i, j int) bool {
		if !dirs[i].modTime.Equal(dirs[j].modTime) {
			return dirs[i].modTime.After(dirs[j].modTime)
		}
		return dirs[i].name > dirs[j].name
	})
	return dirs[0].path, dirs[0].modTime, nil
}

// findSessionLogFiles returns `*application*.log` and `*notifications*.log` inside a session folder.
func findSessionLogFiles(sessionDir string) ([]string, error) {
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !strings.HasSuffix(name, ".log") {
			continue
		}
		if strings.Contains(name, "application") || strings.Contains(name, "notifications") {
			out = append(out, filepath.Join(sessionDir, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// eftLogWatcher dynamically discovers the latest `log_*` directory and tails its logs.
type eftLogWatcher struct {
	logsDir        string
	backfill       bool
	backfillMaxAge time.Duration
	pollEvery      time.Duration
	parser         *eftLogParser
	logf           func(string, ...any)

	currentSession string
	tailers        map[string]*radioFileTailer
	initialized    bool
}

func newEFTLogWatcher(logsDir string, backfill bool, backfillMaxAge, pollEvery time.Duration, parser *eftLogParser, logf func(string, ...any)) *eftLogWatcher {
	if pollEvery <= 0 {
		pollEvery = 350 * time.Millisecond
	}
	if backfillMaxAge <= 0 {
		backfillMaxAge = 45 * time.Minute
	}
	return &eftLogWatcher{
		logsDir:        logsDir,
		backfill:       backfill,
		backfillMaxAge: backfillMaxAge,
		pollEvery:      pollEvery,
		parser:         parser,
		logf:           logf,
		tailers:        make(map[string]*radioFileTailer),
	}
}

// Poll scans for new `log_*` session folders, registers new target log files,
// and parses newly appended lines into events.
func (w *eftLogWatcher) Poll(now time.Time) []radioEventMsg {
	if w.logsDir == "" {
		return nil
	}
	sessionDir, modTime, err := newestEFTLogSession(w.logsDir)
	if err != nil || sessionDir == "" {
		return nil
	}

	switched := sessionDir != w.currentSession
	if switched {
		isFirstAttach := !w.initialized
		w.currentSession = sessionDir
		w.tailers = make(map[string]*radioFileTailer)
		w.initialized = true
		if w.logf != nil {
			w.logf("INFO logs: watching session folder %s", sessionDir)
		}

		// On a brand-new session folder appearing AFTER startup, always read from byte 0
		// so we never miss the initial lines of a fresh game launch.
		// On initial startup, only backfill from byte 0 if --backfill is enabled AND the
		// session is recent (avoids replaying stale raids from yesterday).
		readFromStart := !isFirstAttach || (w.backfill && now.Sub(modTime) <= w.backfillMaxAge)
		if isFirstAttach && w.backfill && now.Sub(modTime) > w.backfillMaxAge && w.logf != nil {
			w.logf("INFO logs: skipping --backfill on stale session %s (age %s > %s)", filepath.Base(sessionDir), now.Sub(modTime).Round(time.Second), w.backfillMaxAge)
		}

		files, err := findSessionLogFiles(sessionDir)
		if err == nil {
			for _, f := range files {
				if tailer, err := newRadioFileTailer(f, readFromStart); err == nil {
					w.tailers[f] = tailer
				}
			}
		}
	} else {
		// Pick up files created after the session directory appeared (e.g. notifications log created later).
		files, err := findSessionLogFiles(sessionDir)
		if err == nil {
			for _, f := range files {
				if _, ok := w.tailers[f]; !ok {
					if tailer, err := newRadioFileTailer(f, true); err == nil {
						w.tailers[f] = tailer
						if w.logf != nil {
							w.logf("INFO logs: attached new log file %s", filepath.Base(f))
						}
					}
				}
			}
		}
	}

	var events []radioEventMsg
	paths := make([]string, 0, len(w.tailers))
	for p := range w.tailers {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, p := range paths {
		lines, err := w.tailers[p].ReadLines()
		if err != nil {
			continue
		}
		for _, line := range lines {
			evts := w.parser.ParseLine(p, line, now)
			if len(evts) > 0 {
				events = append(events, evts...)
			}
		}
	}
	return events
}

// --- Passive Screenshot Directory Watcher with Debounce & Optional Pruning ---

type eftScreenshotWatcher struct {
	dir        string
	prune      bool
	pollEvery  time.Duration
	currentMap func() string
	logf       func(string, ...any)

	initialized bool
	seen        map[string]time.Time
	lastEmitAt  time.Time
	lastEmitKey string
}

func newEFTScreenshotWatcher(dir string, prune bool, pollEvery time.Duration, currentMap func() string, logf func(string, ...any)) *eftScreenshotWatcher {
	if pollEvery <= 0 {
		pollEvery = 250 * time.Millisecond
	}
	return &eftScreenshotWatcher{
		dir:        dir,
		prune:      prune,
		pollEvery:  pollEvery,
		currentMap: currentMap,
		logf:       logf,
		seen:       make(map[string]time.Time),
	}
}

// Poll inspects the Screenshots directory for newly created BSG coordinate screenshots.
// First Poll seeds existing files so old screenshots are never replayed.
func (w *eftScreenshotWatcher) Poll(now time.Time) []radioEventMsg {
	if w.dir == "" {
		return nil
	}
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return nil
	}

	if !w.initialized {
		for _, e := range entries {
			if !e.IsDir() {
				w.seen[e.Name()] = now
			}
		}
		w.initialized = true
		if w.logf != nil {
			w.logf("INFO shots: watching %s (%d existing files ignored)", w.dir, len(w.seen))
		}
		return nil
	}

	type shotEntry struct {
		name    string
		path    string
		modTime time.Time
	}
	var fresh []shotEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if _, already := w.seen[name]; already {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".png") {
			w.seen[name] = now
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fresh = append(fresh, shotEntry{
			name:    name,
			path:    filepath.Join(w.dir, name),
			modTime: info.ModTime(),
		})
	}
	if len(fresh) == 0 {
		return nil
	}

	sort.Slice(fresh, func(i, j int) bool {
		if !fresh[i].modTime.Equal(fresh[j].modTime) {
			return fresh[i].modTime.Before(fresh[j].modTime)
		}
		return fresh[i].name < fresh[j].name
	})

	var events []radioEventMsg
	for _, s := range fresh {
		w.seen[s.name] = now
		pos, ok := parseEFTScreenshotName(s.name)
		if !ok {
			if w.logf != nil {
				w.logf("DEBUG shots: ignored non-coordinate screenshot %s", s.name)
			}
			continue
		}

		// Debounce duplicate fs notifications / rapid double-taps producing identical coordinates.
		key := fmt.Sprintf("%.2f,%.2f,%.2f,%.1f", pos.X, pos.Y, pos.Z, pos.Yaw)
		if key == w.lastEmitKey && now.Sub(w.lastEmitAt) < 1500*time.Millisecond {
			continue
		}
		w.lastEmitKey = key
		w.lastEmitAt = now

		mapSlug := ""
		if w.currentMap != nil {
			mapSlug = w.currentMap()
		}
		ev := radioEventMsg{
			Type: "position",
			Map:  mapSlug,
			X:    pos.X,
			Y:    pos.Y,
			Z:    pos.Z,
			Yaw:  pos.Yaw,
			TS:   now.Unix(),
		}
		if mapSlug != "" {
			if mx, my, adjYaw, floor, ok := projectWorldToMapPercent(mapSlug, pos.X, pos.Y, pos.Z, pos.Yaw); ok {
				ev.MapX = mx
				ev.MapY = my
				ev.HasMapXY = true
				ev.Yaw = adjYaw
				ev.Floor = floor
			}
		}
		events = append(events, ev)

		if w.prune {
			// Give EFT a tiny moment to finish flushing the PNG before removing it.
			if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				if w.logf != nil {
					w.logf("WARN shots: failed to prune %s: %v", s.name, err)
				}
			} else if w.logf != nil {
				w.logf("INFO shots: pruned nav screenshot %s", s.name)
			}
		}
	}

	// Bound seen set memory over long sessions.
	if len(w.seen) > 4096 {
		for k, t := range w.seen {
			if now.Sub(t) > 6*time.Hour {
				delete(w.seen, k)
			}
		}
	}
	return events
}

// --- Top-Level Companion Orchestrator (Clean Integration Point for main.go / assistant.go) ---

// runRadioCompanion starts the full passive EFT Windows companion:
//   - EFT Logs/ watcher (map_loading, raid_start, raid_end, quest_started/completed/failed)
//   - EFT Screenshots/ PrtScn GPS watcher (position with 3D coords + yaw + 2D projection)
//   - Windows global hotkeys Ctrl+Alt+1..5 (zero overlay, RegisterHotKey on locked OS thread)
//   - Periodic heartbeat so squad UI shows radioOnline status
//   - Dual HTTP radio token / SSH control.sock transport
func runRadioCompanion(ctx context.Context, cfg radioConfig) error {
	cfg.normalize()
	if err := cfg.validate(); err != nil {
		return err
	}

	logger := newRadioLogger(cfg.LogFile, 2<<20)
	logf := logger.Printf

	transport, err := buildRadioTransport(cfg, logf)
	if err != nil {
		return err
	}
	return runRadioCompanionWithTransport(ctx, cfg, transport, logger)
}

func runRadioCompanionWithTransport(ctx context.Context, cfg radioConfig, transport radioTransport, logger *radioLogger) error {
	cfg.normalize()
	logf := logger.Printf

	logsDir := discoverEFTLogsDir(cfg.LogsDir)
	shotsDir := discoverEFTScreenshotsDir(cfg.ScreenshotsDir)
	logf("INFO radio: starting companion (portal=%t ssh=%t logs=%q shots=%q backfill=%t prune=%t hotkeys=%t)",
		cfg.PortalURL != "", cfg.SSHHost != "", logsDir, shotsDir, cfg.Backfill, cfg.PruneNavShots, cfg.EnableHotkeys)

	parser := newEFTLogParser(logf)
	logWatcher := newEFTLogWatcher(logsDir, cfg.Backfill, cfg.BackfillMaxAge, cfg.LogPollEvery, parser, logf)
	shotWatcher := newEFTScreenshotWatcher(shotsDir, cfg.PruneNavShots, cfg.ShotPollEvery, parser.CurrentMap, logf)

	events := make(chan radioEventMsg, 64)
	enqueue := func(ev radioEventMsg) {
		select {
		case events <- ev:
		default:
			logf("WARN radio: event queue full, dropping event=%s", ev.Type)
		}
	}

	var wg sync.WaitGroup

	// 1. Event sender goroutine (preserves ordering, retries cleanly via transport).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-events:
				if err := transport.Send(ctx, ev); err != nil && ctx.Err() == nil {
					logf("ERROR radio: send event=%s failed: %v", ev.Type, err)
				}
			}
		}
	}()

	// 2. EFT client log watcher loop.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.LogPollEvery)
		defer ticker.Stop()
		// Immediate initial scan.
		for _, ev := range logWatcher.Poll(time.Now()) {
			logf("INFO logs: detected %s map=%s quest=%s outcome=%s", ev.Type, ev.Map, ev.QuestID, ev.Outcome)
			enqueue(ev)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				for _, ev := range logWatcher.Poll(now) {
					logf("INFO logs: detected %s map=%s quest=%s outcome=%s", ev.Type, ev.Map, ev.QuestID, ev.Outcome)
					enqueue(ev)
				}
			}
		}
	}()

	// 3. PrtScn screenshot GPS watcher loop.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.ShotPollEvery)
		defer ticker.Stop()
		// Initial baseline seed.
		_ = shotWatcher.Poll(time.Now())
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				for _, ev := range shotWatcher.Poll(now) {
					logf("INFO shots: position map=%s (%.1f, %.1f, %.1f) yaw=%.1f mapXY=(%.1f,%.1f) floor=%q",
						ev.Map, ev.X, ev.Y, ev.Z, ev.Yaw, ev.MapX, ev.MapY, ev.Floor)
					enqueue(ev)
				}
			}
		}
	}()

	// 4. Periodic heartbeat so Web/Telegram knows companion is alive.
	wg.Add(1)
	go func() {
		defer wg.Done()
		enqueue(radioEventMsg{Type: "heartbeat", TS: time.Now().Unix()})
		ticker := time.NewTicker(cfg.HeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				enqueue(radioEventMsg{Type: "heartbeat", Map: parser.CurrentMap(), TS: now.Unix()})
			}
		}
	}()

	// 5. Windows OS global hotkeys (no-op stub on non-Windows).
	if cfg.EnableHotkeys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = runRadioHotkeys(ctx, defaultRadioHotkeys(), cfg.Beep, logf, func(hk radioHotkey) {
				logf("INFO hotkeys: triggered %s -> %s (%s)", hk.Combo, hk.Action, hk.Label)
				enqueue(radioEventMsg{
					Type:   "hotkey",
					Map:    parser.CurrentMap(),
					Hotkey: hk.Action,
					Label:  hk.Label,
					TS:     time.Now().Unix(),
				})
			})
		}()
	}

	<-ctx.Done()
	wg.Wait()
	logf("INFO radio: companion stopped cleanly")
	return nil
}

// radioCommandFromBridge allows Phase B integration in main.go/assistant.go to start
// the EFT watcher alongside the existing SSH AI bridge when PortalURL/Token or SSHHost is set.
func startRadioInBackground(ctx context.Context, cfg radioConfig) {
	cfg.normalize()
	if err := cfg.validate(); err != nil {
		return
	}
	go func() {
		if err := runRadioCompanion(ctx, cfg); err != nil && ctx.Err() == nil {
			logger := newRadioLogger(cfg.LogFile, 2<<20)
			logger.Printf("ERROR radio: background watcher exited: %v", err)
		}
	}()
}

// formatRadioEventLine formats an event for control.sock `event <json>\n` protocol.
func formatRadioEventLine(ev radioEventMsg) ([]byte, error) {
	if ev.TS == 0 {
		ev.TS = time.Now().Unix()
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	return append(append([]byte("event "), b...), '\n'), nil
}

// parseRadioEventLine decodes a `event <json>` control.sock line cleanly (utility for tests/relay).
func parseRadioEventLine(line string) (radioEventMsg, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "event ") {
		return radioEventMsg{}, errors.New("missing event prefix")
	}
	var ev radioEventMsg
	dec := json.NewDecoder(strings.NewReader(strings.TrimPrefix(line, "event ")))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil {
		return radioEventMsg{}, err
	}
	return ev, nil
}

// bufioScannerHelper avoids 64KB scanner line cap on long EFT JSON notification lines.
func readAllLines(r io.Reader) ([]string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	var out []string
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out, sc.Err()
}
