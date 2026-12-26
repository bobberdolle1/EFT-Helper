package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// A configured public origin must never be shadowed by a stale Quick Tunnel.
func portalLink(fallback, dir string) string {
	if strings.HasPrefix(fallback, "https://") {
		return strings.TrimRight(fallback, "/")
	}
	data, err := os.ReadFile(filepath.Join(dir, "public-url"))
	if err != nil {
		return fallback
	}
	link := strings.TrimSpace(string(data))
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" ||
		u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return fallback
	}
	return strings.TrimRight(link, "/")
}

// discoverBotUsername queries Telegram getMe once at startup if BOT_USERNAME is
// not explicitly configured, so frontend & invite links never rely on a hardcoded handle.
func discoverBotUsername(ctx context.Context, s *server, token, baseURL string) {
	if token == "" || os.Getenv("BOT_USERNAME") != "" {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	endpoint := strings.TrimRight(baseURL, "/") + "/bot" + token + "/getMe"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var reply struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply) == nil && reply.OK && reply.Result.Username != "" {
		s.SetBotUsername(reply.Result.Username)
		log.Printf("Telegram: bot username detected as @%s", reply.Result.Username)
	}
}

func (s *server) background(ctx context.Context) {
	for {
		if err := s.maintain(); err != nil {
			log.Printf("backup: %v", err)
		}
		before := s.idx.current.Load()
		job, cancel := context.WithTimeout(ctx, 6*time.Minute)
		err := s.idx.Refresh(job)
		s.idx.refreshRegularArmory(job)
		cancel()
		next := 15 * time.Minute
		if err != nil {
			log.Printf("catalog: %v", err)
			next = 30 * time.Minute
		} else {
			log.Printf("catalog: %s", s.idx.Notice())
		}
		if s.idx.current.Load() != before {
			if err := s.reloadTasks(); err != nil {
				log.Printf("catalog: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func run(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := env("EFT_DIR", filepath.Join(home, ".local", "share", "eft-shtab"))
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(appVersion)
			return nil
		case "relay":
			return relay(dir, "bridge")
		case "relay-event", "relay-events", "voice", "talk", "mcp", "first-login":
			return relay(dir, os.Args[1])
		case "bridge":
			if len(os.Args) != 3 || strings.HasPrefix(os.Args[2], "-") {
				return errors.New("bridge requires an SSH host")
			}
			return bridge(ctx, os.Args[2])
		case "radio":
			if radioSubcommandHook != nil {
				return radioSubcommandHook(ctx, os.Args[2:])
			}
			return errors.New("radio companion not compiled in this build")
		default:
			return errors.New("usage: eft-shtab [version | bridge user@host | radio [flags] | mcp | relay | relay-event | relay-events | voice | talk | first-login]")
		}
	}
	admins := map[int64]bool{}
	var adminOrder []int64
	for _, v := range strings.Split(os.Getenv("ADMIN_IDS"), ",") {
		uid, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || uid <= 0 {
			return errors.New("set ADMIN_IDS to Telegram numeric user IDs")
		}
		if !admins[uid] {
			admins[uid] = true
			adminOrder = append(adminOrder, uid)
		}
	}
	s, err := openServer(dir, admins)
	if err != nil {
		return err
	}
	defer s.db.Close()
	for i, uid := range adminOrder {
		name := "Командир"
		if i > 0 {
			name = fmt.Sprintf("Командир %d", i+1)
		}
		if _, ok := s.Telegram(uid, name); !ok {
			return errors.New("could not initialise administrator")
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	if err = s.control(ctx, &wg); err != nil {
		return fmt.Errorf("private channel: %w", err)
	}
	if token := os.Getenv("BOT_TOKEN"); token != "" {
		baseURL := env("TELEGRAM_BASE_URL", "https://api.telegram.org")
		portal := env("PORTAL_URL", "http://localhost:8765")
		wg.Add(1)
		go func() {
			defer wg.Done()
			discoverBotUsername(ctx, s, token, baseURL)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			runTelegram(ctx, s, token, baseURL, portal, dir)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.background(ctx)
	}()

	webServer := &http.Server{
		Addr:              env("EFT_LISTEN", "127.0.0.1:8765"),
		Handler:           s.handler(),
		ReadHeaderTimeout: 6 * time.Second,
		ReadTimeout:       12 * time.Second,
		WriteTimeout:      75 * time.Second,
		IdleTimeout:       80 * time.Second,
		MaxHeaderBytes:    32768,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := webServer.Shutdown(shutCtx); err != nil {
			webServer.Close()
		}
	}()

	log.Printf("EFT Helper listening on %s", webServer.Addr)
	err = webServer.ListenAndServe()
	cancel()
	<-shutdownDone
	// Wait for background/telegram/control goroutines before defer s.db.Close() runs.
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Print("shutdown: timed out waiting for background workers")
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

const appVersion = "2.8.0"
const userAgent = "Shtab/" + appVersion

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
