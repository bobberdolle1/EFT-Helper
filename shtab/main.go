package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
func portalLink(fallback, dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "public-url"))
	if err != nil {
		return fallback
	}
	link := strings.TrimSpace(string(data))
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Host, ".trycloudflare.com") || u.User != nil {
		return fallback
	}
	return link
}
func (s *server) background(ctx context.Context) {
	for {
		if err := s.maintain(); err != nil {
			log.Printf("backup: %v", err)
		}
		job, cancel := context.WithTimeout(ctx, 6*time.Minute)
		err := s.idx.Refresh(job)
		cancel()
		next := 4 * time.Hour
		if err != nil {
			log.Printf("catalog: %v", err)
			next = 30 * time.Minute
		} else {
			log.Printf("catalog: %s", s.idx.Notice())
		}
		s.loadTasks()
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
		case "relay":
			return relay(dir, "bridge")
		case "mcp", "first-login":
			return relay(dir, os.Args[1])
		case "bridge":
			if len(os.Args) != 3 || strings.HasPrefix(os.Args[2], "-") {
				return errors.New("bridge requires an SSH host")
			}
			return bridge(ctx, os.Args[2])
		default:
			return errors.New("usage: eft-shtab [bridge user@host | mcp | relay | first-login]")
		}
	}
	admins := map[int64]bool{}
	for _, v := range strings.Split(os.Getenv("ADMIN_IDS"), ",") {
		uid, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || uid <= 0 {
			return errors.New("set ADMIN_IDS to Telegram numeric user IDs")
		}
		admins[uid] = true
	}
	s, err := openServer(dir, admins)
	if err != nil {
		return err
	}
	defer s.db.Close()
	for uid := range admins {
		if _, ok := s.Telegram(uid, "Командир"); !ok {
			return errors.New("could not initialise administrator")
		}
	}
	if err = s.control(ctx); err != nil {
		return fmt.Errorf("private channel: %w", err)
	}
	if token := os.Getenv("BOT_TOKEN"); token != "" {
		go runTelegram(ctx, s, token, env("TELEGRAM_BASE_URL", "https://api.telegram.org"), env("PORTAL_URL", "http://localhost:8765"), dir)
	}
	go s.background(ctx)
	webServer := &http.Server{Addr: env("EFT_LISTEN", "127.0.0.1:8765"), Handler: s.handler(), ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 80 * time.Second, MaxHeaderBytes: 32768}
	go func() { <-ctx.Done(); webServer.Close() }()
	log.Printf("EFT Helper listening on %s", webServer.Addr)
	err = webServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
