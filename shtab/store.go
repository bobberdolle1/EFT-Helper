package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
PRAGMA foreign_keys=ON;
CREATE TABLE IF NOT EXISTS member(id TEXT PRIMARY KEY, telegram INTEGER UNIQUE);
CREATE TABLE IF NOT EXISTS squad(slot INTEGER PRIMARY KEY CHECK(slot=1), current BLOB NOT NULL, previous BLOB, actor TEXT);
CREATE TABLE IF NOT EXISTS codes(hash BLOB PRIMARY KEY, target TEXT REFERENCES member(id), expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(hash BLOB PRIMARY KEY, owner TEXT NOT NULL REFERENCES member(id), expires INTEGER NOT NULL);`

// One squad per installation. A single immutable snapshot is published only after
// commit; Telegram bindings and web sessions never enter the shared JSON.
type server struct {
	mu      sync.RWMutex
	db      *sql.DB
	dir     string
	cat     Catalog
	idx     *index
	admins  map[int64]bool
	owners  map[string]bool
	state   State
	raw     []byte
	changed chan struct{}
	ai      assistant
}

func openServer(dir string, admins map[int64]bool) (*server, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "shtab.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &server{db: db, dir: dir, admins: admins, owners: map[string]bool{}, changed: make(chan struct{}), cat: Catalog{Maps: locations(), Guides: guides()}}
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
	err := s.db.QueryRow("SELECT current FROM squad WHERE slot=1").Scan(&s.raw)
	if err == sql.ErrNoRows {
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
	if s.cat.location(s.state.Raid.Map) == nil {
		return errors.New("saved map missing from catalog")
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
	return nil
}
func (s *server) Catalog() Catalog         { s.mu.RLock(); defer s.mu.RUnlock(); return s.cat }
func (s *server) Updates() <-chan struct{} { s.mu.RLock(); defer s.mu.RUnlock(); return s.changed }
func (s *server) notifyLocked()            { close(s.changed); s.changed = make(chan struct{}) }
func (s *server) notify()                  { s.mu.Lock(); defer s.mu.Unlock(); s.notifyLocked() }
func (s *server) viewLocked(id string) State {
	v := s.state
	v.Me = id
	v.Admin = s.owners[id]
	v.AI = s.ai.online.Load()
	v.Season = s.idx.Notice()
	v.brief(s.cat)
	return v
}
func (s *server) View(id string) State         { s.mu.RLock(); defer s.mu.RUnlock(); return s.viewLocked(id) }
func (s *server) publish(v State, data []byte) { s.state = v; s.raw = data; s.notifyLocked() }
func storage(err error) error                  { log.Printf("storage: %v", err); return errStorage }
func (s *server) Do(id string, a Action) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Raid != s.state.Raid.Number {
		return State{}, errStale
	}
	if a.Revision != nil && *a.Revision != s.state.Revision {
		return State{}, errors.New("Отряд изменил карточку. Сверь изменения и повтори.")
	}
	var v State
	prev := s.raw
	if a.Kind == "undo" {
		var buf []byte
		err := s.db.QueryRow("SELECT previous FROM squad WHERE slot=1 AND actor=?", id).Scan(&buf)
		if err == sql.ErrNoRows || err == nil && len(buf) == 0 {
			return State{}, errors.New("Можно отменить только своё последнее действие, пока отряд ничего не изменил")
		}
		if err != nil {
			return State{}, storage(err)
		}
		if err = json.Unmarshal(buf, &v); err != nil {
			return State{}, storage(err)
		}
		prev = nil
	} else {
		if err := json.Unmarshal(s.raw, &v); err != nil {
			return State{}, storage(err)
		}
		if err := v.apply(s.cat, id, s.owners[id], a); err != nil {
			return State{}, err
		}
	}
	v.Revision = s.state.Revision + 1
	buf, err := json.Marshal(v)
	if err != nil {
		return State{}, storage(err)
	}
	if _, err = s.db.Exec("UPDATE squad SET previous=?,actor=?,current=? WHERE slot=1", prev, id, buf); err != nil {
		return State{}, storage(err)
	}
	s.publish(v, buf)
	return s.viewLocked(id), nil
}

const codeLifetime = 10 * time.Minute
const sessionLifetime = 30 * 24 * time.Hour

func (s *server) mint(id string, invite bool) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if player(s.state, id) == nil || invite && !s.owners[id] {
		return "", errAccess
	}
	var target any = id
	if invite {
		target = nil
	}
	code := token(10)
	if _, err := s.db.Exec("INSERT INTO codes(hash,target,expires) VALUES(?,?,?)", digest(code), target, time.Now().Add(codeLifetime).Unix()); err != nil {
		return "", storage(err)
	}
	return code, nil
}
func (s *server) Invite(id string) (string, error) { return s.mint(id, true) }
func (s *server) Pair(id string) (string, error)   { return s.mint(id, false) }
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

// Creation/linking, consuming the one-use code and issuing a cookie are atomic.
func (s *server) enrol(uid int64, name, code, session string) (string, error) {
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
		key := digest(strings.ToUpper(strings.TrimSpace(code)))
		err = tx.QueryRow("DELETE FROM codes WHERE hash=? AND expires>? RETURNING target", key, time.Now().Unix()).Scan(&target)
		if err == sql.ErrNoRows {
			return "", errCode
		}
		if err != nil {
			return "", storage(err)
		}
	} else if uid <= 0 || !s.admins[uid] {
		return "", errCode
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
func (s *server) maintain() error {
	if _, err := s.db.Exec("DELETE FROM sessions WHERE expires<=unixepoch();DELETE FROM codes WHERE expires<=unixepoch()"); err != nil {
		return err
	}
	// Never copy a live WAL. Keep a week of consistent point-in-time snapshots.
	dir := filepath.Join(s.dir, "backup")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name := filepath.Join(dir, time.Now().Format("2006-01-02")+".db")
	if _, err := os.Stat(name); err == nil {
		return nil
	}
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
	if err = os.Rename(tmp, name); err != nil {
		return err
	}
	old, err := filepath.Glob(filepath.Join(dir, "????-??-??.db"))
	if err != nil {
		return err
	}
	for len(old) > 7 {
		if err = os.Remove(old[0]); err != nil {
			return err
		}
		old = old[1:]
	}
	return nil
}
