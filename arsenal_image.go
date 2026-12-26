package main

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Resolve only an existing factory weapon preset. Clients never supply a URL;
// loading a card must not reveal a player address or cookies to third parties.
func (a *armShelf) hasWeapon(id string) bool {
	if a == nil {
		return false
	}
	preset := a.items[id]
	if preset == nil || !preset.Properties.Default {
		return false
	}
	weapon := a.items[preset.Properties.BaseItem]
	return weapon != nil && weapon.Properties.DefaultPreset == id && weapon.Properties.PropertiesType == "ItemPropertiesWeapon"
}

// Bound simultaneous CDN downloads and collapse requests from the same squad.
var armImageLocks [6]sync.Mutex

func (s *server) armImage(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("preset")
	key, err := hex.DecodeString(id)
	snap := s.idx.current.Load()
	if err != nil || len(key) != 12 || snap == nil || (!snap.gear.hasWeapon(id) && !s.idx.regular.Load().hasWeapon(id)) {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(s.dir, "armory", id+".webp")
	lock := &armImageLocks[key[len(key)-1]%byte(len(armImageLocks))]
	lock.Lock()
	st, err := os.Stat(path)
	var data []byte
	if err != nil || time.Since(st.ModTime()) > 7*24*time.Hour {
		if data = s.presetPhoto(r.Context(), id); data != nil {
			// An image is disposable. Only publish a complete file.
			if os.MkdirAll(filepath.Dir(path), 0700) == nil && os.WriteFile(path+".tmp", data, 0600) == nil {
				if os.Rename(path+".tmp", path) != nil {
					os.Remove(path + ".tmp")
				}
			}
		}
	}
	lock.Unlock()
	if data == nil && err != nil {
		http.Error(w, "Нет изображения", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("Content-Type", "image/webp")
	if data != nil {
		w.Write(data)
		return
	}
	http.ServeFile(w, r, path)
}

func (s *server) presetPhoto(ctx context.Context, id string) []byte {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://assets.tarkov.dev/"+id+"-512.webp", nil)
	if err != nil {
		return nil
	}
	client := http.Client{Transport: s.idx.client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	const limit = 512 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) < 12 || len(data) > limit || http.DetectContentType(data) != "image/webp" {
		return nil
	}
	return data
}
