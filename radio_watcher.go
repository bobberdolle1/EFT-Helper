package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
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

// radioConfig controls log tailing, screenshot filename parsing and OS global hotkeys.
// Screenshot deletion is opt-in. No game memory reads, hooks or simulated input.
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

// Ctrl+Alt+1..5 are tactical pings. Voice stays off the event queue.
func defaultRadioHotkeys() []radioHotkey {
	return []radioHotkey{
		{ID: 1, VK: 0x31, Combo: "Ctrl+Alt+1", Action: "car_gone", Label: "Машина уехала"},
		{ID: 2, VK: 0x32, Combo: "Ctrl+Alt+2", Action: "un_hostile", Label: "ООН враждебна"},
		{ID: 3, VK: 0x33, Combo: "Ctrl+Alt+3", Action: "dead", Label: "Я погиб"},
		{ID: 4, VK: 0x34, Combo: "Ctrl+Alt+4", Action: "rally_pin", Label: "Точка сбора"},
		{ID: 5, VK: 0x35, Combo: "Ctrl+Alt+5", Action: "plan_b", Label: "План Б / пересчёт"},
		{ID: 6, VK: 0x36, Combo: "Ctrl+Alt+6", Action: string(quickVoice), Label: "Быстрая справка"},
		{ID: 7, VK: 0x37, Combo: "Ctrl+Alt+7", Action: string(chatVoice), Label: "Разговор с ИИ"},
	}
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
	if fs.NArg() != 0 {
		return radioConfig{}, errors.New("unexpected positional argument to radio")
	}
	cfg.normalize()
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
	if hasSSH && (strings.HasPrefix(c.SSHHost, "-") || strings.ContainsAny(c.SSHHost, " \t\r\n")) {
		return errors.New("invalid SSH destination")
	}
	if c.PortalURL != "" || c.Token != "" {
		u, err := url.Parse(c.PortalURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(c.PortalURL, "?#\\ \r\n\t") {
			return errors.New("use a portal base URL without login credentials or query parameters")
		}
		ip := net.ParseIP(u.Hostname())
		if u.Scheme == "http" && !strings.EqualFold(u.Hostname(), "localhost") && !ip.IsLoopback() && !ip.IsPrivate() {
			return errors.New("HTTPS required outside a private network")
		}
		if c.Token == "" || strings.IndexFunc(c.Token, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return errors.New("invalid or missing radio token")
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
		endpoint: strings.TrimRight(portalURL, "/") + "/api/radio/event",
		token:    token,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		maxRetries: 4,
		baseDelay:  350 * time.Millisecond,
		maxDelay:   6 * time.Second,
		logf:       logf,
	}
}

// Do not replay an explicitly rejected HTTP event as a different player over SSH.
// Neither HTTP bodies nor SSH output belong in the local diagnostic log.
var errRadioRejected = errors.New("radio event rejected")

func checkRadioResponse(data []byte) error {
	var resp radioEventResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return errors.New("invalid radio response; check portal URL or relay")
	}
	if !resp.OK {
		return errRadioRejected
	}
	return nil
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
		req.Header.Set("User-Agent", "eft-radio/"+appVersion)

		resp, err := c.client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if readErr != nil {
					return readErr
				}
				if err := checkRadioResponse(body); err != nil {
					return err
				}
				if c.logf != nil && ev.Type != "heartbeat" {
					c.logf("INFO http: sent event=%s status=%d", ev.Type, resp.StatusCode)
				}
				return nil
			}
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
				return fmt.Errorf("%w (HTTP %d)", errRadioRejected, resp.StatusCode)
			}
			lastErr = fmt.Errorf("radio endpoint HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		if attempt == attempts || ev.Hotkey == "rally_pin" {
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

// sshRadioTransport relays one event per SSH call to the primary admin's control.sock.
type sshRadioTransport struct {
	host       string
	remoteCmd  string
	execRunner func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
	logf       func(string, ...any)
}

func newSSHRadioTransport(host string, logf func(string, ...any)) *sshRadioTransport {
	return &sshRadioTransport{
		host:      host,
		remoteCmd: env("EFT_REMOTE_BIN", ".local/bin/eft-shtab") + " relay-event",
		execRunner: func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin = bytes.NewReader(stdin)
			return cmd.Output()
		},
		logf: logf,
	}
}

func (s *sshRadioTransport) Send(ctx context.Context, ev radioEventMsg) error {
	line, err := formatRadioEventLine(ev)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := []string{
		"-T",
		"-oBatchMode=yes",
		"-oConnectTimeout=6",
		"-oServerAliveInterval=20",
		"--",
		s.host,
		s.remoteCmd,
	}
	out, err := s.execRunner(reqCtx, "ssh", args, line)
	if err != nil {
		return fmt.Errorf("ssh radio relay failed: %w", err)
	}
	if err := checkRadioResponse(out); err != nil {
		return err
	}
	if s.logf != nil && ev.Type != "heartbeat" {
		s.logf("INFO ssh: relayed event=%s", ev.Type)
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
		if err == nil || d.fallback == nil || errors.Is(err, errRadioRejected) || ev.Hotkey == "rally_pin" || ctx.Err() != nil {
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
			filepath.Join(installDir, "build", "Logs"),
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
			filepath.Join(drive+`\`, "Games", "EFT", "Logs"),
		)
	}
	// The game only creates Logs on startup. Prefer a current installation
	// over an abandoned Logs directory, without opening the game binary.
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(filepath.Dir(c), "EscapeFromTarkov.exe")); err == nil {
			return c
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return candidates[0]
}

// discoverEFTScreenshotsDir locates `%USERPROFILE%\Documents\Escape from Tarkov\Screenshots`
// (or explicit EFT_SCREENSHOTS_DIR override).
func discoverEFTScreenshotsDir(override string) string {
	if dir := strings.TrimSpace(override); dir != "" {
		return dir
	}
	if docs := eftDocumentsDir(); docs != "" {
		return filepath.Join(docs, "Escape from Tarkov", "Screenshots")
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
	// End of the Line: map detection only; no calibrated projection.
	"6abfb97d7cf98258c40ebf11": "end-of-the-line",
	"end_of_line":              "end-of-the-line",
	"endofline":                "end-of-the-line",
	"конец пути":               "end-of-the-line",
	"endoftheline":             "end-of-the-line",
	"end-of-the-line":          "end-of-the-line",
	"end_of_the_line":          "end-of-the-line",
	"end of the line":          "end-of-the-line",
	"eotl":                     "end-of-the-line",
	"конечная":                 "end-of-the-line",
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
	// Only strip a known scene suffix. "unknown_woods" must not load Woods.
	if stem, ok := strings.CutSuffix(lower, "_preset"); ok {
		return eftMapNameAliases[stem]
	}
	return ""
}

// --- Passive EFT Client Log Parser ---

var (
	// Timestamp at start of BSG client log lines: "2026-12-26 14:21:05.123 +03:00|..."
	reEFTLogTimestamp = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:\s*[+-]\d{2}:\d{2})?)\|`)

	// Application log: scene preset / map loading lines (TarkovMonitor + Tarkov-Nexus patterns).
	// Examples:
	//   application|scene preset path:maps/shopping_mall.bundle
	//   application|scene preset path:maps/city_preset.bundle
	//   application|TRACE-NetworkGameCreate profileStatus: ... Location: Sandbox_high, shortId: ABC123
	//   application|[Transit] Locations: bigmap -> factory4_day
	reMapPresetPath = regexp.MustCompile(`(?i)scene preset path:\s*maps/([a-z0-9_-]+?)(?:_preset)?\.bundle`)
	reMapLocationKV = regexp.MustCompile(`(?i)\bLocation\s*[:=]\s*["']?([\pL0-9 _+-]+?)["']?(?:[,;|}\]]|\s+\w+[:=]|\s*$)`)
	reMapTransit    = regexp.MustCompile(`(?i)\[Transit\].*\bLocations:\s*([^\r\n]+)`)
	reMapGroupJSON  = regexp.MustCompile(`(?i)"location"\s*:\s*"([^"]+)"`)

	// MatchingCompleted and preparation can also precede a cancelled match.
	reRaidStart = regexp.MustCompile(`(?i)\b(?:GameStarted|GameWorld\.OnGameStarted)\b`)

	// Raid end / extraction / KIA / MIA / Run-through / post-raid menu return.
	// Examples:
	//   Got notification | UserMatchOver
	//   LocalRaidEnded exitStatus: Survived
	//   application|Init: pstrGameVersion: ... (when returning to menu from an active raid)
	//   application|Network game matching aborted / cancelled
	reRaidEndLine     = regexp.MustCompile(`(?i)(?:\bGameEnded\b|\bRaidEnded\b|\bLocalRaidEnded\b|exitStatus["']?\s*[:=]|SessionEnded|StopGame\b)`)
	rePostRaidInit    = regexp.MustCompile(`(?i)application\|(?:Init:\s*pstrGameVersion:|(?:Select(?:ed)?Profile|PrepareSelectedProfileLocally)\s+ProfileId:)`)
	reMatchAborted    = regexp.MustCompile(`(?i)Network game matching (?:aborted|cancelled)`)
	reExitStatusVal   = regexp.MustCompile(`(?i)\bexitStatus["']?\s*[:=]\s*["']?([A-Za-z_]+)\b`)
	reNotifChatHeader = regexp.MustCompile(`(?i)Got notification\s*\|\s*ChatMessageReceived`)
	reNotifMatchOver  = regexp.MustCompile(`(?i)Got notification\s*\|\s*UserMatchOver`)

	// Notification / quest events (from *notifications*.log or JSON notification lines).
	// BSG notification message types:
	//   10 = QuestStart, 11 = QuestFail, 12 = QuestSuccess (in ChatMessage / NotificationManager)
	//   Also explicit string types like "QuestStart", "QuestSuccess", "QuestFail",
	//   "TaskStarted", "TaskCompleted", "TaskFailed", or templateId in JSON payload.
	reQuestTextEvent = regexp.MustCompile(`(?i)(?:^|\|)\s*(QuestStart|QuestSuccess|QuestFail|TaskStarted|TaskCompleted|TaskFailed)\b[\s:=]+(?:questId\s*[:=]\s*)?([a-f0-9]{24})\b`)
)

// eftLogParser maintains lightweight per-session deduplication state and multiline
// JSON notification buffers (for BSG's multiline `Got notification | ChatMessageReceived` blocks).
type eftLogParser struct {
	mu              sync.Mutex
	currentMap      string
	raidActive      bool
	mapSince        time.Time
	awaitingOutcome string
	seenQuestEvents map[string]radioQuestUpdate
	pendingJSON     map[string]*pendingNotifBlock
	logf            func(string, ...any)
}

type radioQuestUpdate struct {
	kind string
	at   time.Time
}

type pendingNotifBlock struct {
	kind     string // "chat" or "match_over"
	ts       time.Time
	received time.Time
	buf      strings.Builder
	depth    int
	started  bool
}

func newEFTLogParser(logf func(string, ...any)) *eftLogParser {
	return &eftLogParser{
		seenQuestEvents: make(map[string]radioQuestUpdate),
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
	line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	if line == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ts := parseEFTLineTimestamp(line, now)
	fileKey := filepath.Base(sourceFile)
	var events []radioEventMsg
	if completed, kind, blockTS, handled := p.feedMultilineNotification(fileKey, line); handled {
		if completed == "" {
			return nil
		}
		if kind == "match_over" {
			return p.endRaid(completed, blockTS)
		}
		return p.questEvents(completed, blockTS, now)
	} else if kind == "match_over" {
		events = p.endRaid("", blockTS)
	}

	// Consume the entire notification, even for non-quest chat. Never interpret
	// a player's message text or a lobby's location as a local game event.
	if reNotifChatHeader.MatchString(line) || reNotifMatchOver.MatchString(line) {
		kind := "chat"
		if reNotifMatchOver.MatchString(line) {
			kind = "match_over"
		}
		if !strings.Contains(line, "{") || braceDelta(line) > 0 {
			p.startMultilineNotification(fileKey, kind, ts, now, line)
			return events
		}
		if kind == "match_over" {
			return append(events, p.endRaid(line, ts)...)
		}
		return append(events, p.questEvents(line, ts, now)...)
	}
	if strings.Contains(strings.ToLower(fileKey), "notification") {
		return append(events, p.questEvents(line, ts, now)...)
	}
	if q := p.questEvents(line, ts, now); len(q) > 0 {
		return append(events, q...)
	}
	if reMatchAborted.MatchString(line) {
		p.clearMap()
		return events
	}
	if reRaidEndLine.MatchString(line) || rePostRaidInit.MatchString(line) {
		return append(events, p.endRaid(line, ts)...)
	}
	if slug, found := parseMapLoadingLine(line); found {
		if slug != p.currentMap {
			p.clearMap()
			p.currentMap = slug
			p.mapSince = ts
			if slug != "" {
				events = append(events, radioEventMsg{Type: "map_loading", Map: slug, TS: ts.Unix()})
			}
		}
		if slug == "" && p.logf != nil {
			p.logf("WARN logs: карта не распознана, автоматические метки отключены")
		}
	}
	if reRaidStart.MatchString(line) && !p.raidActive {
		if p.currentMap == "" {
			if p.logf != nil {
				p.logf("WARN logs: старт без известной карты пропущен; проверьте Logs или -Backfill")
			}
			return events
		}
		p.raidActive = true
		p.mapSince = ts
		events = append(events, radioEventMsg{Type: "raid_start", Map: p.currentMap, TS: ts.Unix()})
	}
	return events
}

func (p *eftLogParser) clearMap() {
	p.currentMap = ""
	p.raidActive = false
	p.mapSince = time.Time{}
	p.awaitingOutcome = ""
}

func (p *eftLogParser) resetSession() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearMap()
	clear(p.pendingJSON)
	clear(p.seenQuestEvents)
}

func (p *eftLogParser) endRaid(line string, ts time.Time) []radioEventMsg {
	// Application and notification logs are separate streams. A delayed
	// UserMatchOver for a previous raid must not clear a newly loaded map.
	if ts.Before(p.mapSince) {
		return nil
	}
	slug := p.currentMap
	outcome := parseRaidOutcome(line)
	if slug == "" {
		// The menu can appear in application.log before the result arrives
		// in notifications.log. Only accept an explicit outcome until next load.
		if p.awaitingOutcome == "" || outcome == "" {
			return nil
		}
		slug = p.awaitingOutcome
	}
	if m := reMapGroupJSON.FindStringSubmatch(line); m != nil {
		if other := normalizeEFTMap(m[1]); other != slug {
			return nil
		}
	}
	emit := p.raidActive || outcome != ""
	p.clearMap()
	if !emit {
		return nil
	}
	if outcome == "" {
		p.awaitingOutcome = slug
		p.mapSince = ts
	}
	return []radioEventMsg{{Type: "raid_end", Map: slug, Outcome: outcome, TS: ts.Unix()}}
}

func (p *eftLogParser) questEvents(line string, ts, now time.Time) []radioEventMsg {
	ev, ok := parseQuestLogLine(line, ts)
	if !ok || !p.allowQuestEvent(ev.QuestID, ev.Type, now) {
		return nil
	}
	return []radioEventMsg{ev}
}

func (p *eftLogParser) startMultilineNotification(fileKey, kind string, ts, now time.Time, headerLine string) {
	blk := &pendingNotifBlock{kind: kind, ts: ts, received: now}
	if idx := strings.IndexByte(headerLine, '{'); idx >= 0 {
		frag := headerLine[idx:]
		blk.buf.WriteString(frag)
		blk.started = true
		blk.depth = braceDelta(frag)
	}
	p.pendingJSON[fileKey] = blk
}

// A header-only UserMatchOver can be the last line until the next raid.
// Give EFT a moment to finish the JSON instead of waiting for another log entry.
func (p *eftLogParser) flushMatchOver(now time.Time) []radioEventMsg {
	p.mu.Lock()
	defer p.mu.Unlock()
	for file, block := range p.pendingJSON {
		if block.kind == "match_over" && !block.started && now.Sub(block.received) >= time.Second {
			delete(p.pendingJSON, file)
			return p.endRaid("", block.ts)
		}
	}
	return nil
}

// feedMultilineNotification appends continuation lines to an open multiline notification block.
// Returns handled=true if the line was consumed as part of the JSON block; if a new timestamped
// log entry starts before '{' was seen (e.g. header-only `UserMatchOver`), it flushes and returns handled=false.
func (p *eftLogParser) feedMultilineNotification(fileKey, line string) (payload, kind string, ts time.Time, handled bool) {
	blk, ok := p.pendingJSON[fileKey]
	if !ok {
		return "", "", time.Time{}, false
	}

	// If a brand-new timestamped log entry begins before a JSON object completed, abandon/flush the block.
	if reEFTLogTimestamp.MatchString(line) {
		k := blk.kind
		t := blk.ts
		wasStarted := blk.started
		delete(p.pendingJSON, fileKey)
		if k == "match_over" && !wasStarted {
			return "", "match_over", t, false
		}
		return "", "", time.Time{}, false
	}

	if !blk.started {
		idx := strings.IndexByte(line, '{')
		if idx < 0 {
			delete(p.pendingJSON, fileKey)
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
		return "", "", time.Time{}, true
	}

	if blk.started && blk.depth <= 0 {
		out := blk.buf.String()
		k := blk.kind
		t := blk.ts
		delete(p.pendingJSON, fileKey)
		return out, k, t, true
	}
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

func (p *eftLogParser) allowQuestEvent(key, kind string, now time.Time) bool {
	if prev, ok := p.seenQuestEvents[key]; ok && prev.kind == kind && now.Sub(prev.at) < 2*time.Minute {
		return false
	}
	// Bound map size defensively.
	if len(p.seenQuestEvents) > 256 {
		for k, t := range p.seenQuestEvents {
			if now.Sub(t.at) > 10*time.Minute {
				delete(p.seenQuestEvents, k)
			}
		}
	}
	p.seenQuestEvents[key] = radioQuestUpdate{kind: kind, at: now}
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
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t
		}
	}
	return fallback
}

func parseMapLoadingLine(line string) (string, bool) {
	if m := reMapPresetPath.FindStringSubmatch(line); m != nil {
		return normalizeEFTMap(m[1]), true
	}
	if m := reMapTransit.FindStringSubmatch(line); m != nil {
		dest := m[1]
		if i := strings.LastIndex(dest, "->"); i >= 0 {
			dest = dest[i+2:]
		}
		return normalizeEFTMap(dest), true
	}
	if m := reMapLocationKV.FindStringSubmatch(line); m != nil {
		return normalizeEFTMap(m[1]), true
	}
	return "", false
}

func parseRaidOutcome(line string) string {
	if m := reExitStatusVal.FindStringSubmatch(line); m != nil {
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
	return ""
}

func parseQuestLogLine(line string, ts time.Time) (radioEventMsg, bool) {
	if strings.Contains(line, "{") {
		if strings.Contains(strings.ToLower(line), "templateid") {
			return parseQuestJSONNotification(line, ts)
		}
		return radioEventMsg{}, false
	}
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
	`(?i)^\d{4}-\d{2}-\d{2}\[\d{2}-\d{2}\]_?` +
		`(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d{1,2})?)_?` +
		`(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?),\s*(-?\d+(?:\.\d+)?)` +
		`(?:_[0-9.]+)?(?:\s*\(\d+\))?\.png$`,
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
	var vals [7]float64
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
	if pos.QX == 0 && pos.QY == 0 && pos.QZ == 0 && pos.QW == 0 {
		return radioScreenshotPos{}, false
	}
	pos.Yaw = quaternionToYawDegrees(pos.QX, pos.QY, pos.QZ, pos.QW)
	return pos, true
}

// Rotate Unity's forward axis (+Z) by the screenshot quaternion, then measure
// the horizontal bearing clockwise from +Z. atan2 cancels the norm squared.
func quaternionToYawDegrees(rx, ry, rz, rw float64) float64 {
	x := 2 * (rw*ry + rx*rz)
	z := rw*rw + rz*rz - rx*rx - ry*ry
	return normalizeYaw(math.Round(math.Atan2(x, z)*1800/math.Pi) / 10)
}

func projectWorldToMapPercent(mapSlug string, x, y, z, worldYaw float64) (mapX, mapY, mapYaw float64, floor string, ok bool) {
	spec := defaultMapBounds(mapSlug)
	if spec == nil {
		return 0, 0, 0, "", false
	}
	mx, my, ok := worldToMapPercent(x, z, *spec)
	if !ok {
		return 0, 0, 0, "", false
	}
	return math.Round(mx*100) / 100, math.Round(my*100) / 100, normalizeYaw(worldYaw - spec.Rotation), radioFloor(mapSlug, x, y, z), true
}

// Approximate layer hints from tarkov-dev/src/data/maps.json. Height alone
// cannot identify a building's floor across sloped terrain.
func radioFloor(slug string, x, y, z float64) string {
	inside := func(x0, x1, z0, z1 float64) bool {
		return x >= x0 && x <= x1 && z >= z0 && z <= z1
	}
	switch slug {
	case "factory":
		switch {
		case y < -1:
			return "Туннели"
		case y < 3:
			return "1 этаж"
		case y < 6:
			return "2 этаж"
		default:
			return "3 этаж"
		}
	case "interchange":
		if inside(-222, 120, -327, 218) {
			switch {
			case y < 25:
				return "Гараж"
			case y < 34:
				return "1 этаж"
			default:
				return "2 этаж"
			}
		}
	case "ground-zero":
		switch {
		case y < 21 && (inside(43, 117, -100, 190) || inside(117, 143, 49, 80)):
			return "Гараж"
		case y >= 32.3:
			return "3 этаж"
		case y >= 28 || (y >= 26 && inside(91, 98, 216, 228)):
			return "2 этаж"
		case y >= 21:
			return "1 этаж"
		}
	case "labs":
		switch {
		case y < -0.9:
			return "Тех. уровень"
		case y < 3:
			return "1 этаж"
		case inside(-271, -101, -422, -270):
			return "2 этаж"
		}
	case "customs":
		if inside(165, 243, 125, 190) { // dorms
			switch {
			case y >= 6.5:
				return "3 этаж"
			case y >= 2.7 && y < 5.7:
				return "2 этаж"
			}
		}
	case "reserve":
		if y < -7 {
			return "Бункер"
		}
	case "shoreline":
		if y < -5 && (inside(-237, -137, -104, -68) || inside(-268, -234, -163, -134)) {
			return "Подвал"
		}
	case "streets-of-tarkov":
		switch {
		case y < -6 || (y < 0 && inside(-13, 28, -16, 33)) || (y < 2 && inside(151, 275, 344, 418)):
			return "Подземка"
		case y >= 25:
			return "5+ этаж"
		case y >= 20:
			return "4 этаж"
		case y >= 15:
			return "3 этаж"
		case y >= 10 || (y >= 5 && inside(-190, -162, 222, 237.5)):
			return "2 этаж"
		}
	}
	return ""
}

// --- Passive File Tailer & Session Directory Watcher ---

// radioFileTailer tails a single log file read-only without locking it against EFT writes.
// Handles file truncation/rotation and partial trailing lines cleanly.
type radioFileTailer struct {
	path      string
	offset    int64
	partial   string
	previous  os.FileInfo
	notBefore time.Time
	skipEntry bool
}

func newRadioFileTailer(path string, fromStart bool) (*radioFileTailer, error) {
	t := &radioFileTailer{path: path}
	if !fromStart {
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		t.offset = info.Size()
		t.previous = info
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
	if info.Size() < t.offset || (t.previous != nil && !os.SameFile(t.previous, info)) {
		t.offset = 0
		t.partial = ""
		t.skipEntry = false
	}
	t.previous = info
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
			t.partial = strings.Clone(data)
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

// os.ReadDir sorts by name. EFT names log_YYYY.MM.DD_HH-MM-SS_... sessions
// chronologically; touching an old directory must not switch raids.
func newestEFTLogSession(logsDir string) (string, error) {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return "", err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "log_") {
			return filepath.Join(logsDir, e.Name()), nil
		}
	}
	return "", nil
}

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
	autoDiscover   bool
	nextDiscovery  time.Time
	waiting        bool
}

func newEFTLogWatcher(logsDir string, backfill bool, backfillMaxAge, pollEvery time.Duration, parser *eftLogParser, logf func(string, ...any)) *eftLogWatcher {
	if pollEvery <= 0 {
		pollEvery = 350 * time.Millisecond
	}
	if backfillMaxAge <= 0 {
		backfillMaxAge = 45 * time.Minute
	}
	return &eftLogWatcher{
		logsDir:        discoverEFTLogsDir(logsDir),
		autoDiscover:   logsDir == "",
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
	first := !w.initialized
	w.initialized = true // an absent Logs directory is also an empty startup baseline
	sessionDir, err := newestEFTLogSession(w.logsDir)
	if err != nil || sessionDir == "" {
		if !w.waiting && w.logf != nil {
			w.logf("INFO logs: жду первую сессию EFT в %q; другой путь задаётся через -LogsDir", w.logsDir)
		}
		w.waiting = true
		if w.currentSession != "" && (err == nil || errors.Is(err, os.ErrNotExist)) {
			w.parser.resetSession()
			w.currentSession = ""
			clear(w.tailers)
		}
		if w.autoDiscover && now.After(w.nextDiscovery) {
			w.nextDiscovery = now.Add(10 * time.Second)
			if !first {
				w.logsDir = discoverEFTLogsDir("")
			}
		}
		return nil
	}
	w.waiting = false
	if sessionDir != w.currentSession {
		w.currentSession = sessionDir
		clear(w.tailers)
		w.parser.resetSession()
		if w.logf != nil {
			w.logf("INFO logs: watching session folder %s", sessionDir)
		}
	}

	files, err := findSessionLogFiles(sessionDir)
	if err != nil {
		return nil
	}
	var events []radioEventMsg
	for _, path := range files {
		t := w.tailers[path]
		if t == nil {
			// Only existing files on the very first scan start at EOF.
			t, err = newRadioFileTailer(path, !first || w.backfill)
			if err != nil {
				continue
			}
			if first && w.backfill {
				t.notBefore = now.Add(-w.backfillMaxAge)
			}
			w.tailers[path] = t
		}
		lines, err := t.ReadLines()
		if err != nil {
			continue
		}
		for _, line := range lines {
			// Directory mtime is not a last-write time for the raid. Filter
			// complete records, including their JSON continuations, by log time.
			if !t.notBefore.IsZero() {
				line = strings.TrimPrefix(line, "\ufeff")
				if ts := parseEFTLineTimestamp(line, time.Time{}); !ts.IsZero() {
					t.skipEntry = ts.Before(t.notBefore)
				}
				if t.skipEntry {
					continue
				}
			}
			events = append(events, w.parser.ParseLine(path, line, now)...)
		}
	}
	return append(events, w.parser.flushMatchOver(now)...)
}

// --- Passive Screenshot Directory Watcher with Debounce & Optional Pruning ---

type eftScreenshotWatcher struct {
	dir        string
	prune      bool
	pollEvery  time.Duration
	currentMap func() string
	logf       func(string, ...any)

	initialized bool
	baseline    time.Time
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
		if !w.initialized && errors.Is(err, os.ErrNotExist) {
			// EFT often creates Screenshots together with the very first shot.
			w.initialized = true
			w.baseline = now
			if w.logf != nil {
				w.logf("INFO shots: жду создания папки %q", w.dir)
			}
		}
		return nil
	}

	if !w.initialized {
		w.baseline = now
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
			w.seen[name] = now
			continue
		}
		if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(name), ".png") {
			w.seen[name] = now
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(w.baseline) {
			w.seen[name] = now
			continue
		}
		fresh = append(fresh, shotEntry{
			name:    name,
			path:    filepath.Join(w.dir, name),
			modTime: info.ModTime(),
		})
	}
	// Forget only names that disappeared. Expiring old entries by age could
	// replay (and, with pruning enabled, delete) an entire screenshot archive.
	for name, seen := range w.seen {
		if seen != now {
			delete(w.seen, name)
		}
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
			continue
		}
		slug := ""
		if w.currentMap != nil {
			slug = w.currentMap()
		}
		mx, my, yaw, floor, ok := projectWorldToMapPercent(slug, pos.X, pos.Y, pos.Z, pos.Yaw)
		if !ok {
			if w.logf != nil {
				switch {
				case slug == "":
					w.logf("WARN shots: карта не определена по Logs; позиция не отправлена")
				case defaultMapBounds(slug) == nil:
					w.logf("WARN shots: %s — нет калибровки карты; позиция не отправлена", slug)
				default:
					w.logf("WARN shots: координаты вне границ %s; позиция не отправлена", slug)
				}
			}
			continue
		}
		key := fmt.Sprintf("%s:%.2f,%.2f,%.2f,%.1f", slug, pos.X, pos.Y, pos.Z, yaw)
		if key == w.lastEmitKey && now.Sub(w.lastEmitAt) < 1500*time.Millisecond {
			continue
		}
		w.lastEmitKey = key
		w.lastEmitAt = now
		events = append(events, radioEventMsg{
			Type: "position", Map: slug, X: pos.X, Y: pos.Y, Z: pos.Z,
			MapX: mx, MapY: my, HasMapXY: true, Yaw: yaw, Floor: floor, TS: now.Unix(),
		})
		if w.prune {
			if err := os.Remove(s.path); err == nil || errors.Is(err, os.ErrNotExist) {
				delete(w.seen, s.name)
			} else if w.logf != nil {
				w.logf("WARN shots: не удалось удалить обработанный скриншот")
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

	// The launcher passes the bearer only through the inherited environment.
	// Do not forward it to OpenSSH or any helpers it invokes.
	_ = os.Unsetenv("EFT_RADIO_TOKEN")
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

	parser := newEFTLogParser(logf)
	logWatcher := newEFTLogWatcher(cfg.LogsDir, cfg.Backfill, cfg.BackfillMaxAge, cfg.LogPollEvery, parser, logf)
	shotsDir := discoverEFTScreenshotsDir(cfg.ScreenshotsDir)
	logf("INFO radio: starting companion (portal=%t ssh=%t logs=%q shots=%q backfill=%t prune=%t hotkeys=%t)",
		cfg.PortalURL != "", cfg.SSHHost != "", logWatcher.logsDir, shotsDir, cfg.Backfill, cfg.PruneNavShots, cfg.EnableHotkeys)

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

	// Poll both sources on one goroutine. If the first screenshot and scene
	// load arrive together, deliver the map before projecting the screenshot.
	readLogs := func() {
		for _, ev := range logWatcher.Poll(time.Now()) {
			logf("INFO logs: detected %s map=%s outcome=%s", ev.Type, ev.Map, ev.Outcome)
			enqueue(ev)
		}
	}
	shotWatcher := newEFTScreenshotWatcher(shotsDir, cfg.PruneNavShots, cfg.ShotPollEvery, func() string {
		readLogs()
		return parser.CurrentMap()
	}, logf)
	shotWatcher.Poll(time.Now())
	readLogs()
	wg.Add(1)
	go func() {
		defer wg.Done()
		logTick := time.NewTicker(logWatcher.pollEvery)
		defer logTick.Stop()
		shotTick := time.NewTicker(shotWatcher.pollEvery)
		defer shotTick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-logTick.C:
				readLogs()
			case now := <-shotTick.C:
				for _, ev := range shotWatcher.Poll(now) {
					logf("INFO shots: position map=%s", ev.Map)
					enqueue(ev)
				}
			}
		}
	}()

	// Periodic heartbeat so Web/Telegram knows companion is alive.
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Label is already accepted by older portals and SSH relays.
		auto := startRadioUpdates(ctx, logf)
		heartbeat := func(now time.Time) {
			label := "v" + appVersion
			if auto != nil && auto() {
				label += ":auto"
			}
			enqueue(radioEventMsg{Type: "heartbeat", Label: label, Map: parser.CurrentMap(), TS: now.Unix()})
		}
		heartbeat(time.Now())
		ticker := time.NewTicker(cfg.HeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				heartbeat(now)
			}
		}
	}()

	// Windows OS global hotkeys (no-op stub on non-Windows).
	if cfg.EnableHotkeys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = runRadioHotkeys(ctx, defaultRadioHotkeys(), cfg, logf, func(hk radioHotkey) {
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

// startRadioInBackground runs the watcher alongside the SSH AI bridge.
func startRadioInBackground(ctx context.Context, cfg radioConfig) {
	cfg.normalize()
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
