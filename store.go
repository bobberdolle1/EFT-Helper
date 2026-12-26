package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var (
	errAccess  = errors.New("Нет доступа к отряду")
	errCode    = errors.New("Код не подходит или уже истёк. Запроси новый в Telegram.")
	errStorage = errors.New("Не удалось сохранить. Повтори действие позже.")
)

func token(size int) string {
	buf := make([]byte, size)
	rand.Read(buf)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
}
func digest(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

const schema = `
CREATE TABLE IF NOT EXISTS member(id TEXT PRIMARY KEY, telegram INTEGER UNIQUE);
CREATE TABLE IF NOT EXISTS squad(slot INTEGER PRIMARY KEY CHECK(slot=1), current BLOB NOT NULL, previous BLOB, actor TEXT);
CREATE TABLE IF NOT EXISTS codes(hash BLOB PRIMARY KEY, target TEXT REFERENCES member(id), expires INTEGER NOT NULL, multi INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS sessions(hash BLOB PRIMARY KEY, owner TEXT NOT NULL REFERENCES member(id), expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS undo_history(id INTEGER PRIMARY KEY AUTOINCREMENT, actor TEXT NOT NULL, raid INTEGER NOT NULL, snapshot BLOB NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS idx_undo_actor ON undo_history(actor, id DESC);
CREATE TABLE IF NOT EXISTS radio_tokens(hash BLOB PRIMARY KEY, owner TEXT NOT NULL UNIQUE REFERENCES member(id) ON DELETE CASCADE, created INTEGER NOT NULL, last_seen INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS tracker_tokens(owner TEXT PRIMARY KEY REFERENCES member(id) ON DELETE CASCADE, token TEXT NOT NULL, updated INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS season_archive(season_id INTEGER PRIMARY KEY, archived_at INTEGER NOT NULL, snapshot BLOB NOT NULL);
`

const (
	codeLifetime      = 10 * time.Minute
	multiCodeLifetime = 7 * 24 * time.Hour
	sessionLifetime   = 30 * 24 * time.Hour
	maxCodesRows      = 256
	maxUndoPerActor   = 3
	radioOnlineWindow = 90 * time.Second
)

// One squad per installation. A single immutable snapshot is published only after
// commit; Telegram bindings, web sessions, radio tokens, and tracker tokens never
// enter the shared JSON.
type server struct {
	mu           sync.RWMutex
	db           *sql.DB
	dir          string
	botToken     string
	botUsername  string
	portalURL    string
	cat          Catalog
	idx          *index
	admins       map[int64]bool
	owners       map[string]bool
	state        State
	raw          []byte
	changed      chan struct{}
	ai           assistant
	undoActors   map[string]bool
	multiInvites int
	radioSeen    map[string]time.Time
	trackerSet   map[string]bool
	lastBackup   time.Time
	lastBackRev  int64
	// Track per-player revision so double-submit of non-idempotent settle/settle_all
	// by the SAME player from two devices is caught, while another teammate's edit
	// NEVER blocks your settle!
	playerRev map[string]int64
	bsgCache  struct {
		mu      sync.Mutex
		status  string
		message string
		checked time.Time
	}
}

func sqliteDSN(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()
	return u.String()
}

func openServer(dir string, admins map[int64]bool) (*server, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(dir, "shtab.db")))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &server{
		db:          db,
		dir:         dir,
		botToken:    os.Getenv("BOT_TOKEN"),
		botUsername: strings.TrimPrefix(strings.TrimSpace(env("BOT_USERNAME", "efthelper_bot")), "@"),
		portalURL:   env("PORTAL_URL", "http://localhost:8765"),
		admins:      admins,
		owners:      map[string]bool{},
		changed:     make(chan struct{}),
		cat:         Catalog{Maps: locations(), Guides: guides()},
		undoActors:  map[string]bool{},
		radioSeen:   map[string]time.Time{},
		trackerSet:  map[string]bool{},
		playerRev:   map[string]int64{},
	}
	if err := s.init(); err != nil {
		db.Close()
		return nil, err
	}
	s.idx = loadIndex(dir)
	s.loadTasks()
	return s, nil
}

func (s *server) init() error {
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Idempotent schema migration for pre-v2.1 databases lacking codes.multi.
	if err := s.ensureColumn("codes", "multi", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	err := s.db.QueryRow("SELECT current FROM squad WHERE slot=1").Scan(&s.raw)
	if err == sql.ErrNoRows {
		s.state.SeasonID = 1
		s.state.Raid.Number = 1
		s.state.setMap(s.cat.location("ground-zero"))
		s.raw, _ = json.Marshal(s.state)
		if _, err = s.db.Exec("INSERT INTO squad(slot,current) VALUES(1,?)", s.raw); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if err = json.Unmarshal(s.raw, &s.state); err != nil {
		return err
	}
	if s.state.SeasonID <= 0 {
		s.state.SeasonID = 1
	}
	// Never crash startup if a saved map was removed from the catalog; fall back cleanly.
	if s.cat.location(s.state.Raid.Map) == nil {
		fallback := s.cat.location("ground-zero")
		if fallback == nil && len(s.cat.Maps) > 0 {
			fallback = &s.cat.Maps[0]
		}
		if fallback == nil {
			return errors.New("catalog has no locations")
		}
		log.Printf("store: saved map %q missing from catalog, falling back to %q", s.state.Raid.Map, fallback.ID)
		s.state.setMap(fallback)
		if buf, merr := json.Marshal(s.state); merr == nil {
			s.raw = buf
			_, _ = s.db.Exec("UPDATE squad SET current=? WHERE slot=1", s.raw)
		}
	}
	// Normalize keys & modifier flags for existing players.
	for i := range s.state.Players {
		syncPlayerKeys(&s.state.Players[i])
		if len(s.state.Players[i].Modifiers) > 0 {
			if cleanIDs, flags, problem := computeModifierFlags(s.state.Players[i].Modifiers); problem == "" {
				s.state.Players[i].Modifiers = cleanIDs
				s.state.Players[i].ModifierFlags = flags
			}
		}
	}
	for uid := range s.admins {
		var id string
		err = s.db.QueryRow("SELECT id FROM member WHERE telegram=?", uid).Scan(&id)
		if err == nil {
			s.owners[id] = true
		} else if err != sql.ErrNoRows {
			return err
		}
	}
	s.refreshAuxCachesLocked()
	return nil
}

func (s *server) ensureColumn(table, column, def string) error {
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def))
	return err
}

func (s *server) refreshAuxCachesLocked() {
	s.undoActors = map[string]bool{}
	if rows, err := s.db.Query("SELECT DISTINCT actor FROM undo_history WHERE raid=?", s.state.Raid.Number); err == nil {
		for rows.Next() {
			var actor string
			if rows.Scan(&actor) == nil {
				s.undoActors[actor] = true
			}
		}
		rows.Close()
	}
	s.multiInvites = 0
	_ = s.db.QueryRow("SELECT COUNT(*) FROM codes WHERE target IS NULL AND multi=1 AND expires>?", time.Now().Unix()).Scan(&s.multiInvites)
	s.trackerSet = map[string]bool{}
	if rows, err := s.db.Query("SELECT owner FROM tracker_tokens"); err == nil {
		for rows.Next() {
			var owner string
			if rows.Scan(&owner) == nil {
				s.trackerSet[owner] = true
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query("SELECT owner, last_seen FROM radio_tokens WHERE last_seen>0"); err == nil {
		for rows.Next() {
			var owner string
			var ts int64
			if rows.Scan(&owner, &ts) == nil {
				s.radioSeen[owner] = time.Unix(ts, 0)
			}
		}
		rows.Close()
	}
}

func (s *server) Catalog() Catalog {
	s.mu.RLock()
	cat := s.cat
	s.mu.RUnlock()
	guides := slices.Clone(cat.Guides)
	for i := range guides {
		g := &guides[i]
		if g.Kind == "quest" && len(g.Needs) == 0 && len(g.Keys) == 0 {
			if needs, keys := lookupTaskDetails(g.ID); len(needs) > 0 || len(keys) > 0 {
				g.Needs = needs
				g.Keys = keys
			}
		}
	}
	mapsCopy := slices.Clone(cat.Maps)
	for i := range mapsCopy {
		if mapsCopy[i].Bounds == nil {
			mapsCopy[i].Bounds = defaultMapBounds(mapsCopy[i].ID)
		}
	}
	cat.Guides = guides
	cat.Maps = mapsCopy
	return cat
}
func (s *server) Updates() <-chan struct{} { s.mu.RLock(); defer s.mu.RUnlock(); return s.changed }
func (s *server) notifyLocked()            { close(s.changed); s.changed = make(chan struct{}) }
func (s *server) notify()                  { s.mu.Lock(); defer s.mu.Unlock(); s.notifyLocked() }
func (s *server) BotUsername() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.botUsername
}
func (s *server) SetBotUsername(name string) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if name == "" {
		return
	}
	s.mu.Lock()
	s.botUsername = name
	s.mu.Unlock()
}

func (s *server) viewLocked(id string) State {
	v := s.state
	v.Me = id
	v.Admin = s.owners[id]
	v.CanUndo = s.undoActors[id]
	if v.Admin {
		v.HasMultiInvite = s.multiInvites > 0
	}
	v.AI = s.ai.online.Load()
	v.Season = s.idx.Notice()
	// Clone players slice before enriching ephemeral per-player badges (radioOnline, trackerLinked).
	now := time.Now()
	players := slices.Clone(v.Players)
	for i := range players {
		p := &players[i]
		if seen, ok := s.radioSeen[p.ID]; ok && now.Sub(seen) <= radioOnlineWindow {
			p.RadioOnline = true
		}
		if s.trackerSet[p.ID] {
			p.TrackerLinked = true
		}
	}
	v.Players = players
	if len(v.Positions) > 0 {
		v.Positions = maps.Clone(v.Positions)
	}
	if len(v.ExitOverrides) > 0 {
		ov := make(map[string][]ExitOverride, len(v.ExitOverrides))
		for k, list := range v.ExitOverrides {
			ov[k] = slices.Clone(list)
		}
		v.ExitOverrides = ov
	}
	v.brief(s.cat)
	return v
}
func (s *server) View(id string) State         { s.mu.RLock(); defer s.mu.RUnlock(); return s.viewLocked(id) }
func (s *server) publish(v State, data []byte) { s.state = v; s.raw = data; s.notifyLocked() }
func storage(err error) error                  { log.Printf("storage: %v", err); return errStorage }

func (s *server) Do(id string, a Action) (State, error) {
	return s.DoBatch(id, []Action{a})
}

// DoBatch executes 1..32 actions atomically in a single SQLite transaction and
// broadcasts a single state change. Undo snapshots are stored per-player so
// concurrent teammate clicks never invalidate your undo!
func (s *server) DoBatch(id string, actions []Action) (State, error) {
	if len(actions) == 0 {
		return State{}, errors.New("Пустой список действий")
	}
	if len(actions) > 32 {
		return State{}, errors.New("Максимум 32 действия за один пакет")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(actions) == 1 && actions[0].Kind == "undo" {
		return s.doUndoLocked(id, actions[0])
	}
	for _, a := range actions {
		if a.Kind == "undo" {
			return State{}, errors.New("Отмену нужно вызывать отдельным действием")
		}
		if a.Raid != s.state.Raid.Number {
			return State{}, errStale
		}
		if strictRevision(a.Kind) && a.Revision != nil {
			if a.Kind == "next" || a.Kind == "map" {
				if *a.Revision != s.state.Revision {
					return State{}, errors.New("Отряд изменил карточку. Сверь изменения и повтори.")
				}
			} else if lastMyRev := s.playerRev[id]; lastMyRev > *a.Revision {
				// Same player already mutated state after the revision this button was rendered on
				// (e.g. double-clicked settle from PC + phone), while teammate edits do NOT block!
				return State{}, errors.New("Ты уже обновил свой список на другом устройстве. Проверь остаток и повтори.")
			}
		}
	}

	var v State
	if err := json.Unmarshal(s.raw, &v); err != nil {
		return State{}, storage(err)
	}
	admin := s.owners[id]
	prevRaid := s.state.Raid.Number
	for _, a := range actions {
		if err := v.apply(s.cat, id, admin, a); err != nil {
			return State{}, err
		}
	}
	v.Revision = s.state.Revision + 1
	buf, err := json.Marshal(v)
	if err != nil {
		return State{}, storage(err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return State{}, storage(err)
	}
	defer tx.Rollback()

	if _, err = tx.Exec("UPDATE squad SET previous=?,actor=?,current=? WHERE slot=1", s.raw, id, buf); err != nil {
		return State{}, storage(err)
	}
	if v.Raid.Number != prevRaid {
		if _, err = tx.Exec("DELETE FROM undo_history"); err != nil {
			return State{}, storage(err)
		}
	} else {
		if _, err = tx.Exec("INSERT INTO undo_history(actor,raid,snapshot,created) VALUES(?,?,?,?)", id, v.Raid.Number, s.raw, time.Now().Unix()); err != nil {
			return State{}, storage(err)
		}
		if _, err = tx.Exec(`DELETE FROM undo_history WHERE actor=? AND id NOT IN (SELECT id FROM undo_history WHERE actor=? ORDER BY id DESC LIMIT ?)`, id, id, maxUndoPerActor); err != nil {
			return State{}, storage(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return State{}, storage(err)
	}

	if v.Raid.Number != prevRaid {
		s.undoActors = map[string]bool{}
	} else {
		s.undoActors[id] = true
	}
	s.playerRev[id] = v.Revision
	s.publish(v, buf)
	return s.viewLocked(id), nil
}

// doUndoLocked restores only the caller's own player record when teammates made
// subsequent edits, or restores the full pre-action snapshot if the caller was
// the latest actor (so global map/pin/exit actions undo cleanly too).
func (s *server) doUndoLocked(id string, a Action) (State, error) {
	if a.Raid != s.state.Raid.Number {
		return State{}, errStale
	}
	tx, err := s.db.Begin()
	if err != nil {
		return State{}, storage(err)
	}
	defer tx.Rollback()

	var rowID int64
	var snap []byte
	err = tx.QueryRow("SELECT id, snapshot FROM undo_history WHERE actor=? AND raid=? ORDER BY id DESC LIMIT 1", id, s.state.Raid.Number).Scan(&rowID, &snap)
	if err == sql.ErrNoRows {
		return State{}, errors.New("Нет действий для отмены в этом рейде")
	}
	if err != nil {
		return State{}, storage(err)
	}
	var lastActor sql.NullString
	_ = tx.QueryRow("SELECT actor FROM squad WHERE slot=1").Scan(&lastActor)

	var prev State
	if err = json.Unmarshal(snap, &prev); err != nil {
		return State{}, storage(err)
	}
	var next State
	if lastActor.Valid && lastActor.String == id {
		// Caller was the last actor — full snapshot rollback preserves pin/exit/map undo.
		next = prev
	} else {
		// Teammates edited since then — roll back ONLY caller's own Player record!
		if err = json.Unmarshal(s.raw, &next); err != nil {
			return State{}, storage(err)
		}
		oldMe := player(prev, id)
		curMe := player(next, id)
		if oldMe == nil || curMe == nil {
			return State{}, errors.New("Не удалось восстановить твоё состояние")
		}
		*curMe = *oldMe
	}
	next.Revision = s.state.Revision + 1
	buf, err := json.Marshal(next)
	if err != nil {
		return State{}, storage(err)
	}
	if _, err = tx.Exec("DELETE FROM undo_history WHERE id=?", rowID); err != nil {
		return State{}, storage(err)
	}
	if _, err = tx.Exec("UPDATE squad SET previous=NULL,actor=NULL,current=? WHERE slot=1", buf); err != nil {
		return State{}, storage(err)
	}
	var remaining int
	_ = tx.QueryRow("SELECT COUNT(*) FROM undo_history WHERE actor=? AND raid=?", id, s.state.Raid.Number).Scan(&remaining)
	if err = tx.Commit(); err != nil {
		return State{}, storage(err)
	}
	if remaining > 0 {
		s.undoActors[id] = true
	} else {
		delete(s.undoActors, id)
	}
	s.publish(next, buf)
	return s.viewLocked(id), nil
}

func (s *server) mintCode(id string, invite, multi bool) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if player(s.state, id) == nil || (invite && !s.owners[id]) {
		return "", time.Time{}, errAccess
	}
	if multi && !invite {
		return "", time.Time{}, errors.New("Многоразовый код доступен только для приглашения отряда")
	}
	// Clean expired codes and enforce cap to prevent table bloat.
	now := time.Now()
	_, _ = s.db.Exec("DELETE FROM codes WHERE expires<=?", now.Unix())
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM codes").Scan(&count); err == nil && count >= maxCodesRows {
		return "", time.Time{}, errors.New("Слишком много активных кодов. Подожди немного или отзови старые.")
	}
	var target any = id
	life := codeLifetime
	multiInt := 0
	if invite {
		target = nil
		if multi {
			life = multiCodeLifetime
			multiInt = 1
		}
	}
	code := token(10)
	exp := now.Add(life)
	if _, err := s.db.Exec("INSERT INTO codes(hash,target,expires,multi) VALUES(?,?,?,?)", digest(code), target, exp.Unix(), multiInt); err != nil {
		return "", time.Time{}, storage(err)
	}
	if multi {
		s.multiInvites++
		s.notifyLocked()
	}
	return code, exp, nil
}

func (s *server) Invite(id string) (string, error) {
	code, _, err := s.mintCode(id, true, false)
	return code, err
}
func (s *server) InviteMulti(id string) (string, time.Time, error) {
	return s.mintCode(id, true, true)
}
func (s *server) RevokeInvites(id string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.owners[id] {
		return 0, errAccess
	}
	res, err := s.db.Exec("DELETE FROM codes WHERE target IS NULL")
	if err != nil {
		return 0, storage(err)
	}
	n, _ := res.RowsAffected()
	s.multiInvites = 0
	s.notifyLocked()
	return n, nil
}
func (s *server) Pair(id string) (string, error) {
	code, _, err := s.mintCode(id, false, false)
	return code, err
}

func (s *server) Telegram(uid int64, name string) (string, bool) {
	if uid <= 0 {
		return "", false
	}
	var id string
	err := s.db.QueryRow("SELECT id FROM member WHERE telegram=?", uid).Scan(&id)
	if err == nil {
		return id, true
	}
	if err != sql.ErrNoRows || !s.admins[uid] {
		return "", false
	}
	id, err = s.enrol(uid, name, "", "")
	return id, err == nil
}

func (s *server) Redeem(uid int64, name, code string) (string, error) {
	if uid <= 0 || code == "" {
		return "", errCode
	}
	return s.enrol(uid, name, code, "")
}

// CreateSessionForTelegram creates a web session cookie for an already-enrolled
// Telegram squad member (or auto-enrols an admin), used by Telegram Mini App initData auth.
func (s *server) CreateSessionForTelegram(uid int64, name, session string) (string, error) {
	id, ok := s.Telegram(uid, name)
	if !ok {
		return "", errAccess
	}
	if _, err := s.db.Exec("INSERT INTO sessions(hash,owner,expires) VALUES(?,?,?)", digest(session), id, time.Now().Add(sessionLifetime).Unix()); err != nil {
		return "", storage(err)
	}
	return id, nil
}

// Creation/linking, consuming the one-use code (or verifying multi-use invite)
// and issuing a cookie are atomic. Bogus login codes are rejected BEFORE taking
// the global write lock or opening a write transaction.
func (s *server) enrol(uid int64, name, code, session string) (string, error) {
	nowUnix := time.Now().Unix()
	var key []byte
	if code != "" {
		key = digest(strings.ToUpper(strings.TrimSpace(code)))
		// Fast read-only preflight outside s.mu.Lock() so garbage /api/login
		// traffic cannot starve authenticated traffic or spin SQLite write txs.
		var exists int
		if err := s.db.QueryRow("SELECT 1 FROM codes WHERE hash=? AND expires>?", key, nowUnix).Scan(&exists); err != nil {
			if err == sql.ErrNoRows {
				return "", errCode
			}
			return "", storage(err)
		}
	} else if uid <= 0 || !s.admins[uid] {
		return "", errCode
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return "", storage(err)
	}
	defer tx.Rollback()
	var target sql.NullString
	if uid > 0 {
		var existing string
		err = tx.QueryRow("SELECT id FROM member WHERE telegram=?", uid).Scan(&existing)
		if err == nil {
			if code == "" {
				return existing, nil
			}
			return "", errors.New("Этот Telegram уже в отряде. Используй /web")
		}
		if err != sql.ErrNoRows {
			return "", storage(err)
		}
	}
	if code != "" {
		var multi int
		err = tx.QueryRow("SELECT target, multi FROM codes WHERE hash=? AND expires>?", key, nowUnix).Scan(&target, &multi)
		if err == sql.ErrNoRows {
			return "", errCode
		}
		if err != nil {
			return "", storage(err)
		}
		if multi == 0 {
			res, err := tx.Exec("DELETE FROM codes WHERE hash=?", key)
			if err != nil {
				return "", storage(err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return "", errCode
			}
		}
	}
	id := target.String
	var v State
	var buf []byte
	if !target.Valid {
		if len(s.state.Players) >= 32 {
			return "", errors.New("В отряде уже 32 участника")
		}
		name = clean(name)
		if name == "" {
			name = fmt.Sprintf("ЧВК %02d", len(s.state.Players)+1)
		}
		if len([]rune(name)) > 32 {
			name = string([]rune(name)[:32])
		}
		id = token(8)
		var tg any
		if uid != 0 {
			tg = uid
		}
		if _, err = tx.Exec("INSERT INTO member(id,telegram) VALUES(?,?)", id, tg); err != nil {
			return "", storage(err)
		}
		v = s.state
		v.Revision++
		v.Players = append(slices.Clip(v.Players), Player{ID: id, Name: name, Status: "alive"})
		buf, err = json.Marshal(v)
		if err != nil {
			return "", storage(err)
		}
		if _, err = tx.Exec("UPDATE squad SET current=?,previous=NULL,actor=NULL WHERE slot=1", buf); err != nil {
			return "", storage(err)
		}
	} else if uid != 0 {
		res, err := tx.Exec("UPDATE member SET telegram=? WHERE id=? AND telegram IS NULL", uid, id)
		if err != nil {
			return "", storage(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return "", errors.New("К этому профилю уже привязан Telegram")
		}
	}
	if session != "" {
		if _, err = tx.Exec("INSERT INTO sessions(hash,owner,expires) VALUES(?,?,?)", digest(session), id, time.Now().Add(sessionLifetime).Unix()); err != nil {
			return "", storage(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return "", storage(err)
	}
	if s.admins[uid] {
		s.owners[id] = true
	}
	if buf != nil {
		s.publish(v, buf)
	} else if s.admins[uid] {
		s.notifyLocked()
	}
	return id, nil
}

func (s *server) who(session string) string {
	if session == "" {
		return ""
	}
	var id string
	if err := s.db.QueryRow("SELECT owner FROM sessions WHERE hash=? AND expires>?", digest(session), time.Now().Unix()).Scan(&id); err != nil {
		return ""
	}
	return id
}

// --- Admin Lifecycle: Wipe, Kick, Revoke Sessions ---

// WipeSeason archives the current season snapshot, bumps SeasonID, resets all
// tasks/needs/keys/modifiers/exitOverrides/raid counter, and PRESERVES squad
// members, Telegram links, sessions, and radio tokens.
func (s *server) WipeSeason(adminID string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.owners[adminID] {
		return State{}, errAccess
	}
	// Take a safety snapshot before wiping (best-effort; log on failure).
	if err := s.snapshotFile(fmt.Sprintf("pre-wipe-s%d-%s.db", s.state.SeasonID, time.Now().Format("20060102-150405"))); err != nil {
		log.Printf("wipe snapshot warning: %v", err)
	}
	var v State
	if err := json.Unmarshal(s.raw, &v); err != nil {
		return State{}, storage(err)
	}
	oldSeason := v.SeasonID
	if oldSeason <= 0 {
		oldSeason = 1
	}
	v.SeasonID = oldSeason + 1
	v.Revision = s.state.Revision + 1
	v.ExitOverrides = nil
	v.Positions = nil
	for i := range v.Players {
		p := &v.Players[i]
		p.Joined = false
		p.Ready = false
		p.Status = "alive"
		p.Hostile = false
		p.Exits = nil
		p.Tasks = nil
		p.Done = nil
		p.Goal = ""
		p.Keys = ""
		p.KeyList = nil
		p.Needs = nil
		p.Modifiers = nil
		p.ModifierFlags = ModifierFlags{}
	}
	v.Raid.Number = 1
	loc := s.cat.location("ground-zero")
	if loc == nil && len(s.cat.Maps) > 0 {
		loc = &s.cat.Maps[0]
	}
	if loc != nil {
		v.setMap(loc)
	}
	buf, err := json.Marshal(v)
	if err != nil {
		return State{}, storage(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return State{}, storage(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT OR REPLACE INTO season_archive(season_id,archived_at,snapshot) VALUES(?,?,?)", oldSeason, time.Now().Unix(), s.raw); err != nil {
		return State{}, storage(err)
	}
	if _, err = tx.Exec("DELETE FROM undo_history"); err != nil {
		return State{}, storage(err)
	}
	if _, err = tx.Exec("UPDATE squad SET previous=NULL,actor=NULL,current=? WHERE slot=1", buf); err != nil {
		return State{}, storage(err)
	}
	if err = tx.Commit(); err != nil {
		return State{}, storage(err)
	}
	s.undoActors = map[string]bool{}
	s.publish(v, buf)
	return s.viewLocked(adminID), nil
}

func (s *server) KickPlayer(adminID, targetID string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.owners[adminID] {
		return State{}, errAccess
	}
	if targetID == "" || targetID == adminID || s.owners[targetID] {
		return State{}, errors.New("Нельзя исключить командира отряда")
	}
	var v State
	if err := json.Unmarshal(s.raw, &v); err != nil {
		return State{}, storage(err)
	}
	idx := slices.IndexFunc(v.Players, func(p Player) bool { return p.ID == targetID })
	if idx < 0 {
		return State{}, errors.New("Игрок не найден")
	}
	v.Players = slices.Delete(v.Players, idx, idx+1)
	if v.Positions != nil {
		delete(v.Positions, targetID)
	}
	v.Revision = s.state.Revision + 1
	buf, err := json.Marshal(v)
	if err != nil {
		return State{}, storage(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return State{}, storage(err)
	}
	defer tx.Rollback()
	_, _ = tx.Exec("DELETE FROM sessions WHERE owner=?", targetID)
	_, _ = tx.Exec("DELETE FROM codes WHERE target=?", targetID)
	_, _ = tx.Exec("DELETE FROM radio_tokens WHERE owner=?", targetID)
	_, _ = tx.Exec("DELETE FROM tracker_tokens WHERE owner=?", targetID)
	_, _ = tx.Exec("DELETE FROM undo_history WHERE actor=?", targetID)
	if _, err = tx.Exec("DELETE FROM member WHERE id=?", targetID); err != nil {
		return State{}, storage(err)
	}
	if _, err = tx.Exec("UPDATE squad SET previous=NULL,actor=NULL,current=? WHERE slot=1", buf); err != nil {
		return State{}, storage(err)
	}
	if err = tx.Commit(); err != nil {
		return State{}, storage(err)
	}
	delete(s.undoActors, targetID)
	delete(s.radioSeen, targetID)
	delete(s.trackerSet, targetID)
	s.publish(v, buf)
	return s.viewLocked(adminID), nil
}

func (s *server) RevokeSessions(adminID, targetID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.owners[adminID] {
		return 0, errAccess
	}
	var res sql.Result
	var err error
	if targetID != "" {
		res, err = s.db.Exec("DELETE FROM sessions WHERE owner=?", targetID)
	} else {
		// Revoke everyone's sessions except the requesting admin's? No, explicit revoke-all
		// revokes all non-admin sessions or all sessions if requested. Let's revoke all
		// sessions for targetID, or all sessions globally when targetID == "".
		res, err = s.db.Exec("DELETE FROM sessions")
	}
	if err != nil {
		return 0, storage(err)
	}
	n, _ := res.RowsAffected()
	s.notifyLocked()
	return n, nil
}

// --- Per-Player Radio Tokens & Live Event Ingestion ---

func (s *server) MintRadioToken(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if player(s.state, id) == nil {
		return "", errAccess
	}
	raw := token(24)
	tx, err := s.db.Begin()
	if err != nil {
		return "", storage(err)
	}
	defer tx.Rollback()
	_, _ = tx.Exec("DELETE FROM radio_tokens WHERE owner=?", id)
	if _, err = tx.Exec("INSERT INTO radio_tokens(hash,owner,created,last_seen) VALUES(?,?,?,0)", digest(raw), id, time.Now().Unix()); err != nil {
		return "", storage(err)
	}
	if err = tx.Commit(); err != nil {
		return "", storage(err)
	}
	return raw, nil
}

func (s *server) RevokeRadioToken(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if player(s.state, id) == nil {
		return errAccess
	}
	if _, err := s.db.Exec("DELETE FROM radio_tokens WHERE owner=?", id); err != nil {
		return storage(err)
	}
	delete(s.radioSeen, id)
	s.notifyLocked()
	return nil
}

func (s *server) whoRadio(rawToken string) string {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return ""
	}
	var owner string
	if err := s.db.QueryRow("SELECT owner FROM radio_tokens WHERE hash=?", digest(rawToken)).Scan(&owner); err != nil {
		return ""
	}
	return owner
}

func (s *server) IngestRadioEvent(id string, ev RadioEvent) (RadioEventResp, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if player(s.state, id) == nil {
		return RadioEventResp{}, errAccess
	}
	now := time.Now()
	ts := ev.TS
	if ts <= 0 {
		ts = now.Unix()
	}
	s.radioSeen[id] = now
	_, _ = s.db.Exec("UPDATE radio_tokens SET last_seen=? WHERE owner=?", now.Unix(), id)

	var v State
	if err := json.Unmarshal(s.raw, &v); err != nil {
		return RadioEventResp{}, storage(err)
	}
	p := player(v, id)
	if p == nil {
		return RadioEventResp{}, errAccess
	}
	applied := false
	msg := "ok"
	evType := strings.ToLower(strings.TrimSpace(ev.Type))

	switch evType {
	case "heartbeat":
		// Just refreshes online indicator & notifies if transitioning online.
		s.notifyLocked()
		return RadioEventResp{OK: true, Applied: false, Message: "heartbeat", Revision: s.state.Revision}, nil

	case "map_loading":
		mapID := resolveMapAlias(s.cat, ev.Map)
		if mapID == "" {
			return RadioEventResp{OK: true, Applied: false, Message: "unknown map: " + ev.Map, Revision: s.state.Revision}, nil
		}
		loc := s.cat.location(mapID)
		if !v.Raid.Active && loc != nil && v.Raid.Map != loc.ID {
			v.setMap(loc)
			applied = true
			msg = "map switched to " + loc.Name
		}
		if !p.Joined {
			p.Joined = true
			applied = true
		}

	case "raid_start":
		if ev.Map != "" {
			if mapID := resolveMapAlias(s.cat, ev.Map); mapID != "" && !v.Raid.Active {
				if loc := s.cat.location(mapID); loc != nil && v.Raid.Map != loc.ID {
					v.setMap(loc)
				}
			}
		}
		if !p.Joined {
			p.Joined = true
			applied = true
		}
		p.Status = "alive"
		if !v.Raid.Active {
			v.Raid.Active = true
			v.Raid.Group = v.participants() > 1
			applied = true
			msg = "raid started"
		} else if v.participants() > 1 && !v.Raid.Group {
			v.Raid.Group = true
			applied = true
			msg = "late join registered"
		}

	case "raid_end":
		if v.Raid.Active && p.Joined {
			switch strings.ToLower(strings.TrimSpace(ev.Outcome)) {
			case "survived", "out":
				p.Status = "out"
				applied = true
			case "dead", "kia", "mia":
				p.Status = "dead"
				applied = true
			case "run", "runthrough", "run_through":
				p.Status = "run"
				applied = true
			}
			if applied {
				msg = "raid outcome: " + p.Status
			}
		}

	case "quest_started", "quest_completed", "quest_failed":
		qid := s.resolveQuestIDLocked(ev.QuestID)
		if qid == "" {
			return RadioEventResp{OK: true, Applied: false, Message: "quest not in catalog", Revision: s.state.Revision}, nil
		}
		switch evType {
		case "quest_started":
			if !slices.Contains(p.Tasks, qid) {
				p.Tasks = toggle(p.Tasks, qid, true)
				p.Done = toggle(p.Done, qid, false)
				applied = true
				msg = "quest added: " + qid
			}
		case "quest_completed":
			if !slices.Contains(p.Done, qid) || slices.Contains(p.Tasks, qid) {
				p.Done = toggle(p.Done, qid, true)
				p.Tasks = toggle(p.Tasks, qid, false)
				applied = true
				msg = "quest completed: " + qid
			}
		case "quest_failed":
			if slices.Contains(p.Tasks, qid) {
				p.Tasks = toggle(p.Tasks, qid, false)
				applied = true
				msg = "quest failed: " + qid
			}
		}

	case "position":
		if !validFloat(ev.X) || !validFloat(ev.Y) || !validFloat(ev.Z) || !validFloat(ev.Yaw) {
			return RadioEventResp{}, errors.New("Некорректные координаты")
		}
		mapID := resolveMapAlias(s.cat, ev.Map)
		if mapID == "" {
			mapID = v.Raid.Map
		}
		mapX, mapY, hasXY := ev.MapX, ev.MapY, ev.HasMapXY
		if hasXY && (!validCoord(mapX) || !validCoord(mapY)) {
			hasXY = false
			mapX, mapY = 0, 0
		}
		if !hasXY {
			bounds := defaultMapBounds(mapID)
			if loc := s.cat.location(mapID); loc != nil && loc.Bounds != nil {
				bounds = loc.Bounds
			}
			if bounds != nil {
				if mx, my, ok := worldToMapPercent(ev.X, ev.Z, *bounds); ok {
					mapX, mapY, hasXY = mx, my, true
				}
			}
		}
		if v.Positions == nil {
			v.Positions = map[string]PlayerPos{}
		}
		v.Positions[id] = PlayerPos{
			PlayerID:  id,
			Map:       mapID,
			X:         ev.X,
			Y:         ev.Y,
			Z:         ev.Z,
			MapX:      mapX,
			MapY:      mapY,
			HasMapXY:  hasXY,
			Yaw:       normalizeYaw(ev.Yaw),
			Floor:     clean(ev.Floor),
			UpdatedAt: ts,
		}
		applied = true
		msg = "position updated"

	case "hotkey":
		hk := strings.ToLower(strings.TrimSpace(ev.Hotkey))
		switch hk {
		case "car_gone":
			for i := range v.Raid.Exits {
				if v.Raid.Exits[i].Kind == "car" && !v.Raid.Exits[i].Closed {
					v.Raid.Exits[i].Closed = true
					for j := range v.Players {
						v.Players[j].Exits = toggle(v.Players[j].Exits, v.Raid.Exits[i].Name, false)
					}
					applied = true
				}
			}
			msg = "car extract closed"
		case "un_hostile":
			if !p.Joined && v.Raid.Active {
				p.Joined = true
			}
			p.Hostile = true
			applied = true
			msg = "UNTAR marked hostile"
		case "dead":
			if v.Raid.Active {
				if !p.Joined {
					p.Joined = true
				}
				p.Status = "dead"
				applied = true
				msg = "marked KIA"
			}
		case "rally_pin":
			mx, my := 50.0, 50.0
			floor := clean(ev.Floor)
			if pos, ok := v.Positions[id]; ok && pos.HasMapXY && pos.Map == v.Raid.Map {
				mx, my = pos.MapX, pos.MapY
				if floor == "" {
					floor = pos.Floor
				}
			} else if ev.HasMapXY && validCoord(ev.MapX) && validCoord(ev.MapY) {
				mx, my = ev.MapX, ev.MapY
			}
			label := clean(ev.Label)
			if label == "" {
				label = "Сбор (" + p.Name + ")"
			}
			if len(v.Raid.Pins) < 60 {
				v.Raid.Pins = append(v.Raid.Pins, Pin{
					ID:        token(8),
					Owner:     id,
					Label:     label,
					Kind:      "rally",
					Floor:     floor,
					CreatedAt: ts,
					X:         mx,
					Y:         my,
				})
				applied = true
				msg = "rally pin dropped"
			}
		case "plan_b":
			// Force state revision bump so clients/Telegram refresh Plan B alert.
			applied = true
			msg = "plan B recalculated"
		default:
			return RadioEventResp{}, errors.New("Неизвестная горячая клавиша: " + hk)
		}

	default:
		return RadioEventResp{}, errors.New("Неизвестный тип события: " + ev.Type)
	}

	if !applied {
		return RadioEventResp{OK: true, Applied: false, Message: msg, Revision: s.state.Revision}, nil
	}
	v.Revision = s.state.Revision + 1
	buf, err := json.Marshal(v)
	if err != nil {
		return RadioEventResp{}, storage(err)
	}
	if _, err = s.db.Exec("UPDATE squad SET current=? WHERE slot=1", buf); err != nil {
		return RadioEventResp{}, storage(err)
	}
	s.publish(v, buf)
	return RadioEventResp{OK: true, Applied: true, Message: msg, Revision: v.Revision}, nil
}

func (s *server) resolveQuestIDLocked(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, candidate := range []string{raw, "eft:" + raw} {
		if g := s.cat.guide(candidate); g != nil && g.Kind == "quest" {
			return g.ID
		}
	}
	// Also check if raw matches an exact catalog QuestID whose title matched a built-in guide.
	if snap := s.idx.current.Load(); snap != nil {
		for i := range snap.rows {
			if snap.rows[i].QuestID == raw {
				titleNorm := norm(snap.rows[i].Title)
				for _, g := range s.cat.Guides {
					if g.Kind == "quest" && norm(g.Title) == titleNorm {
						return g.ID
					}
				}
			}
		}
	}
	return ""
}

func normalizeYaw(yaw float64) float64 {
	for yaw < 0 {
		yaw += 360
	}
	for yaw >= 360 {
		yaw -= 360
	}
	return yaw
}

// Default tarkov.dev SVG imageBounds & coordinateRotation matching embedded web/maps/*.webp.
var builtinMapBounds = map[string]MapBounds{
	"ground-zero":       {Bounds: [2][2]float64{{249, -124}, {-99, 364}}, Rotation: 180},
	"customs":           {Bounds: [2][2]float64{{698, -307}, {-372, 237}}, Rotation: 180},
	"woods":             {Bounds: [2][2]float64{{646, -914}, {-761, 442}}, Rotation: 180},
	"shoreline":         {Bounds: [2][2]float64{{504, -415}, {-1056, 618}}, Rotation: 180},
	"interchange":       {Bounds: [2][2]float64{{598, -442}, {-433, 426}}, Rotation: 180},
	"reserve":           {Bounds: [2][2]float64{{289, -274}, {-303, 272}}, Rotation: 180},
	"lighthouse":        {Bounds: [2][2]float64{{515, -998}, {-545, 725}}, Rotation: 180},
	"streets-of-tarkov": {Bounds: [2][2]float64{{323, -295}, {-280, 532}}, Rotation: 180},
	"factory":           {Bounds: [2][2]float64{{77, -64.5}, {-65.5, 67.4}}, Rotation: 90},
	"labs":              {Bounds: [2][2]float64{{-80, -477}, {-287, -193}}, Rotation: 270},
	"terminal":          {Bounds: [2][2]float64{{463, -580}, {-433, 475}}, Rotation: 180},
	"end-of-the-line":   {Bounds: [2][2]float64{{400, -400}, {-400, 400}}, Rotation: 180},
}

func defaultMapBounds(mapID string) *MapBounds {
	if b, ok := builtinMapBounds[mapID]; ok {
		cp := b
		return &cp
	}
	return nil
}

// worldToMapPercent implements the exact tarkov.dev Leaflet rotation projection:
//
//	rx = x*cos(rot) - z*sin(rot)
//	rz = x*sin(rot) + z*cos(rot)
//	mapX = (rx - minRX) / (maxRX - minRX) * 100
//	mapY = (1 - (rz - minRZ) / (maxRZ - minRZ)) * 100
func worldToMapPercent(x, z float64, b MapBounds) (float64, float64, bool) {
	rad := b.Rotation * math.Pi / 180.0
	cos, sin := math.Cos(rad), math.Sin(rad)
	rot := func(px, pz float64) (float64, float64) {
		return px*cos - pz*sin, px*sin + pz*cos
	}
	rx0, rz0 := rot(b.Bounds[0][0], b.Bounds[0][1])
	rx1, rz1 := rot(b.Bounds[1][0], b.Bounds[1][1])
	minRX, maxRX := min(rx0, rx1), max(rx0, rx1)
	minRZ, maxRZ := min(rz0, rz1), max(rz0, rz1)
	dx, dz := maxRX-minRX, maxRZ-minRZ
	if dx == 0 || dz == 0 {
		return 0, 0, false
	}
	rx, rz := rot(x, z)
	mx := (rx - minRX) / dx * 100.0
	my := (1.0 - (rz-minRZ)/dz) * 100.0
	if mx < 0 {
		mx = 0
	} else if mx > 100 {
		mx = 100
	}
	if my < 0 {
		my = 0
	} else if my > 100 {
		my = 100
	}
	return mx, my, true
}

func resolveMapAlias(c Catalog, raw string) string {
	q := norm(raw)
	if q == "" {
		return ""
	}
	aliases := map[string]string{
		"gz": "ground-zero", "groundzero": "ground-zero", "groundzero21": "ground-zero", "sandbox": "ground-zero", "sandboxhigh": "ground-zero", "sandboxstart": "ground-zero", "эпицентр": "ground-zero",
		"customs": "customs", "bigmap": "customs", "таможня": "customs",
		"woods": "woods", "лес": "woods",
		"factory": "factory", "factory4day": "factory", "factory4night": "factory", "nightfactory": "factory", "завод": "factory",
		"interchange": "interchange", "shoppingmall": "interchange", "развязка": "interchange",
		"shoreline": "shoreline", "берег": "shoreline",
		"lighthouse": "lighthouse", "маяк": "lighthouse",
		"reserve": "reserve", "rezervbase": "reserve", "резерв": "reserve",
		"streets": "streets-of-tarkov", "streetsoftarkov": "streets-of-tarkov", "tarkovstreets": "streets-of-tarkov", "city": "streets-of-tarkov", "улицы": "streets-of-tarkov", "улицытаркова": "streets-of-tarkov",
		"labs": "labs", "laboratory": "labs", "laboratorydark": "labs", "thelab": "labs", "thelabdark": "labs", "лаба": "labs", "лаборатория": "labs",
		"terminal": "terminal", "терминал": "terminal",
		"eotl": "end-of-the-line", "endoftheline": "end-of-the-line", "metro": "end-of-the-line", "depot": "end-of-the-line", "конечная": "end-of-the-line",
	}
	if target, ok := aliases[q]; ok {
		if c.location(target) != nil {
			return target
		}
	}
	for _, m := range c.Maps {
		if norm(m.ID) == q || norm(m.Name) == q {
			return m.ID
		}
	}
	return ""
}

// --- TarkovTracker API v2 Sync ---

func (s *server) SyncTarkovTracker(ctx context.Context, id, newToken string, doSync, disconnect bool) (linked bool, syncedTasks, syncedDone int, st State, err error) {
	if disconnect {
		s.mu.Lock()
		_, err = s.db.Exec("DELETE FROM tracker_tokens WHERE owner=?", id)
		delete(s.trackerSet, id)
		s.notifyLocked()
		st = s.viewLocked(id)
		s.mu.Unlock()
		return false, 0, 0, st, err
	}
	tok := strings.TrimSpace(newToken)
	if tok != "" {
		if len(tok) > 256 {
			return false, 0, 0, State{}, errors.New("Токен TarkovTracker слишком длинный")
		}
		if _, err := s.db.Exec("INSERT OR REPLACE INTO tracker_tokens(owner,token,updated) VALUES(?,?,?)", id, tok, time.Now().Unix()); err != nil {
			return false, 0, 0, State{}, storage(err)
		}
		s.mu.Lock()
		s.trackerSet[id] = true
		s.notifyLocked()
		s.mu.Unlock()
	} else {
		if err := s.db.QueryRow("SELECT token FROM tracker_tokens WHERE owner=?", id).Scan(&tok); err != nil {
			if err == sql.ErrNoRows {
				return false, 0, 0, s.View(id), errors.New("Сначала укажи API-токен TarkovTracker")
			}
			return false, 0, 0, State{}, storage(err)
		}
	}
	if !doSync {
		return true, 0, 0, s.View(id), nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, env("TARKOVTRACKER_API_URL", "https://tarkovtracker.org/api/v2/progress"), nil)
	if err != nil {
		return true, 0, 0, State{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("User-Agent", "Shtab/2.1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return true, 0, 0, State{}, errors.New("Не удалось подключиться к TarkovTracker")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return true, 0, 0, State{}, errors.New("Токен TarkovTracker отклонён (проверь права read_progress)")
	}
	if res.StatusCode != http.StatusOK {
		return true, 0, 0, State{}, fmt.Errorf("TarkovTracker вернул %s", res.Status)
	}
	var payload struct {
		Data struct {
			TasksProgress []struct {
				ID       string `json:"id"`
				Complete bool   `json:"complete"`
				Failed   bool   `json:"failed"`
			} `json:"tasksProgress"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&payload); err != nil {
		return true, 0, 0, State{}, errors.New("Некорректный ответ TarkovTracker")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	var v State
	if err := json.Unmarshal(s.raw, &v); err != nil {
		return true, 0, 0, State{}, storage(err)
	}
	p := player(v, id)
	if p == nil {
		return true, 0, 0, State{}, errAccess
	}
	for _, tp := range payload.Data.TasksProgress {
		qid := s.resolveQuestIDLocked(tp.ID)
		if qid == "" {
			continue
		}
		if tp.Complete {
			p.Done = toggle(p.Done, qid, true)
			p.Tasks = toggle(p.Tasks, qid, false)
			syncedDone++
		} else if !tp.Failed {
			p.Tasks = toggle(p.Tasks, qid, true)
			p.Done = toggle(p.Done, qid, false)
			syncedTasks++
		}
	}
	v.Revision = s.state.Revision + 1
	buf, err := json.Marshal(v)
	if err != nil {
		return true, syncedTasks, syncedDone, State{}, storage(err)
	}
	if _, err = s.db.Exec("UPDATE squad SET current=? WHERE slot=1", buf); err != nil {
		return true, syncedTasks, syncedDone, State{}, storage(err)
	}
	s.publish(v, buf)
	return true, syncedTasks, syncedDone, s.viewLocked(id), nil
}

// --- BSG Status & Cultist Circle Helpers ---

func (s *server) Status(ctx context.Context) StatusInfo {
	s.mu.RLock()
	radioActive := 0
	now := time.Now()
	for _, ts := range s.radioSeen {
		if now.Sub(ts) <= radioOnlineWindow {
			radioActive++
		}
	}
	seasonNotice := s.idx.Notice()
	aiOnline := s.ai.online.Load()
	s.mu.RUnlock()

	mode := "local"
	var catTime int64
	catRows := 0
	if snap := s.idx.current.Load(); snap != nil && snap.usable(now) {
		catTime = snap.Fetched.Unix()
		catRows = len(snap.rows)
		if snap.Season.ID != "" {
			mode = "pvp-season"
		} else {
			mode = "regular"
		}
	}

	bsgStatus, bsgMsg, bsgChecked := s.fetchBSGStatus(ctx)
	return StatusInfo{
		BSGStatus:   bsgStatus,
		BSGMessage:  bsgMsg,
		BSGChecked:  bsgChecked,
		CatalogMode: mode,
		CatalogTime: catTime,
		CatalogRows: catRows,
		Season:      seasonNotice,
		AIOnline:    aiOnline,
		RadioActive: radioActive,
	}
}

func (s *server) fetchBSGStatus(ctx context.Context) (string, string, int64) {
	if p, ok := any(s.idx).(StatusProvider); ok {
		return p.BSGStatus(ctx)
	}
	s.bsgCache.mu.Lock()
	if !s.bsgCache.checked.IsZero() && time.Since(s.bsgCache.checked) < 2*time.Minute {
		st, msg, ts := s.bsgCache.status, s.bsgCache.message, s.bsgCache.checked.Unix()
		s.bsgCache.mu.Unlock()
		return st, msg, ts
	}
	s.bsgCache.mu.Unlock()

	status, message := "unknown", "Статус серверов BSG недоступен"
	mapStatus := func(code int, msg string) (string, string) {
		var st, m string
		switch code {
		case 0:
			st, m = "online", "Серверы работают штатно"
		case 1:
			st, m = "updating", "Идёт установка обновления"
		case 2:
			st, m = "unstable", "Проблемы на серверах"
		case 3:
			st, m = "offline", "Технические работы"
		default:
			st = fmt.Sprintf("code-%d", code)
		}
		if clean(msg) != "" {
			m = clean(msg)
		}
		return st, m
	}

	// Primary: json.tarkov.dev/status (verified HTTP 200 during patch maintenance);
	// Fallback: status.escapefromtarkov.com/api/global/status.
	urls := []string{
		env("TARKOV_STATUS_URL", "https://json.tarkov.dev/status"),
		env("BSG_STATUS_URL", "https://status.escapefromtarkov.com/api/global/status"),
	}
	for _, u := range urls {
		reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "Shtab/2.1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, 128<<10))
		res.Body.Close()
		cancel()
		if readErr != nil || res.StatusCode != http.StatusOK {
			continue
		}
		var tarkovDev struct {
			Data struct {
				GeneralStatus *struct {
					Status  int    `json:"status"`
					Message string `json:"message"`
				} `json:"generalStatus"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &tarkovDev) == nil && tarkovDev.Data.GeneralStatus != nil {
			status, message = mapStatus(tarkovDev.Data.GeneralStatus.Status, tarkovDev.Data.GeneralStatus.Message)
			break
		}
		var direct struct {
			Status  *int   `json:"status"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &direct) == nil && direct.Status != nil {
			status, message = mapStatus(*direct.Status, direct.Message)
			break
		}
	}
	now := time.Now()
	s.bsgCache.mu.Lock()
	s.bsgCache.status = status
	s.bsgCache.message = message
	s.bsgCache.checked = now
	s.bsgCache.mu.Unlock()
	return status, message, now.Unix()
}

func (s *server) CultistInfo() CultistInfo {
	var cands []CultistCandidate
	if p, ok := any(s.idx).(CultistProvider); ok {
		cands = p.CultistCandidates()
	}
	if len(cands) == 0 {
		// Curated fallback candidates when catalog lacks baseValue metadata.
		cands = []CultistCandidate{
			{Title: "5 × MP5 (от Миротворца) или 5 × Slim Diary", BaseValue: 400000, Price: "Порог 400k базовой цены"},
			{Title: "2 × MP5SD + 1 × Slim Diary / SMT", BaseValue: 400000, Price: "Стабильный бюджетный сет"},
			{Title: "3 × SMT (Военный флэш-накопитель)", BaseValue: 380000, Price: "Удобно добить до 400k"},
			{Title: "G28 Patrol (бартер Миротворца за Labs Keycard)", BaseValue: 400000, Price: "1 предмет сразу даёт 400k+"},
		}
	}
	return CultistInfo{
		Threshold350k: 350001,
		Threshold400k: 400000,
		Notes: []string{
			"≥ 350 001 ₽ базовой ценности → шанс 14-часового таймера с ценным лутом.",
			"≥ 400 000 ₽ базовой ценности → 25% шанс 6-часового таймера, который возвращает недостающие FIR-предметы для активных квестов и убежища (75% — 14 ч).",
			"Считается именно базовая ценность (basePrice), а не цена барахолки. В UNTAR проверяйте доступность предметов у торговцев и в евро.",
		},
		Candidates: cands,
		Season:     s.idx.Notice(),
	}
}

// --- Maintenance & Backups ---

func (s *server) snapshotFile(filename string) error {
	dir := filepath.Join(s.dir, "backup")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	dest := filepath.Join(dir, filename)
	file, err := os.CreateTemp(dir, "snapshot-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	file.Close()
	defer os.Remove(tmp)
	if _, err = s.db.Exec("VACUUM INTO ?", tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

func (s *server) maintain() error {
	if _, err := s.db.Exec("DELETE FROM sessions WHERE expires<=unixepoch();DELETE FROM codes WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	s.mu.RLock()
	rev := s.state.Revision
	lastTime := s.lastBackup
	lastRev := s.lastBackRev
	s.mu.RUnlock()

	// Never copy a live WAL. Snapshot at least every 2 hours (when changed) or daily,
	// keeping the newest 24 point-in-time snapshots (plus daily YYYY-MM-DD.db for compat).
	dir := filepath.Join(s.dir, "backup")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	today := time.Now().Format("2006-01-02") + ".db"
	todayPath := filepath.Join(dir, today)
	_, todayErr := os.Stat(todayPath)
	needDaily := todayErr != nil
	needPeriodic := !lastTime.IsZero() && time.Since(lastTime) >= 2*time.Hour && rev != lastRev

	if !needDaily && !needPeriodic {
		if lastTime.IsZero() {
			s.mu.Lock()
			s.lastBackup = time.Now()
			s.lastBackRev = rev
			s.mu.Unlock()
		}
		return nil
	}
	target := today
	if !needDaily {
		target = time.Now().Format("2006-01-02_1504") + ".db"
	}
	if err := s.snapshotFile(target); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastBackup = time.Now()
	s.lastBackRev = rev
	s.mu.Unlock()

	old, err := filepath.Glob(filepath.Join(dir, "????-??-??*.db"))
	if err != nil {
		return err
	}
	slices.Sort(old)
	for len(old) > 24 {
		if err = os.Remove(old[0]); err != nil {
			return err
		}
		old = old[1:]
	}
	return nil
}
