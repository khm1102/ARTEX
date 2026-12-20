package claudecli

import (
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// CatalogFileName is the optional operator catalog inside the data dir.
const CatalogFileName = "claude-models.json"

// catalogEntry is one element of the catalog file, a JSON array:
//
//	[{"id":"claude-mythos-5-2","label":"Mythos 5.2","description":"…"},
//	 {"id":"claude-haiku-5-5","hidden":true}]
//
// An entry with a known id overrides the fields it sets; an unknown id is
// added; "hidden" removes the id. Unset fields keep their built-in value (new
// entries default to every effort level and the id as label).
type catalogEntry struct {
	ID            string   `json:"id"`
	Alias         string   `json:"alias"`
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	Efforts       []string `json:"efforts"`
	DefaultEffort *string  `json:"default_effort"`
	Recommended   *bool    `json:"recommended"`
	Hidden        bool     `json:"hidden"`
}

var catalog struct {
	mu      sync.Mutex
	path    string
	mtime   time.Time
	size    int64
	entries []catalogEntry
}

// SetCatalogFile points Models() at the operator catalog. The file is
// optional and re-read whenever it changes, so edits need no restart.
func SetCatalogFile(path string) {
	catalog.mu.Lock()
	catalog.path, catalog.mtime, catalog.size, catalog.entries = path, time.Time{}, -1, nil
	catalog.mu.Unlock()
}

func catalogEntries() []catalogEntry {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	if catalog.path == "" {
		return nil
	}
	fi, err := os.Stat(catalog.path)
	if err != nil {
		catalog.entries, catalog.mtime, catalog.size = nil, time.Time{}, -1
		return nil
	}
	if fi.ModTime().Equal(catalog.mtime) && fi.Size() == catalog.size {
		return catalog.entries
	}
	catalog.mtime, catalog.size, catalog.entries = fi.ModTime(), fi.Size(), nil
	raw, err := os.ReadFile(catalog.path)
	if err != nil {
		return nil
	}
	var es []catalogEntry
	if err := json.Unmarshal(raw, &es); err != nil {
		log.Printf("[claude-cli] ignoring %s: %v", catalog.path, err)
		return nil
	}
	catalog.entries = es
	return es
}

// Models returns a fresh copy of the catalog: the built-in list with the
// operator's catalog file applied.
func Models() []ModelOption {
	out := builtinModels()
	for _, e := range catalogEntries() {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		idx := -1
		for i := range out {
			if out[i].ID == id {
				idx = i
				break
			}
		}
		if e.Hidden {
			if idx >= 0 {
				out = append(out[:idx], out[idx+1:]...)
			}
			continue
		}
		if idx < 0 {
			out = append(out, ModelOption{ID: id, Label: id, Efforts: append([]string(nil), EffortLevels...)})
			idx = len(out) - 1
		}
		m := &out[idx]
		if e.Alias != "" {
			m.Alias = e.Alias
		}
		if e.Label != "" {
			m.Label = e.Label
		}
		if e.Description != "" {
			m.Description = e.Description
		}
		if efforts := validEfforts(e.Efforts); len(efforts) > 0 {
			m.Efforts = efforts
		}
		if e.DefaultEffort != nil && ValidEffort(*e.DefaultEffort) {
			m.DefaultEffort = *e.DefaultEffort
		}
		if e.Recommended != nil && *e.Recommended {
			for i := range out {
				out[i].Recommended = false
			}
			m.Recommended = true
		}
	}
	// Hiding the recommended model must not leave the picker without one.
	has := false
	for _, m := range out {
		has = has || m.Recommended
	}
	if !has && len(out) > 0 {
		out[0].Recommended = true
	}
	return out
}

func validEfforts(in []string) []string {
	var out []string
	for _, e := range in {
		if e != "" && ValidEffort(e) {
			out = append(out, e)
		}
	}
	return out
}
