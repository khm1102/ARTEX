package claudecli

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCatalog(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), CatalogFileName)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	SetCatalogFile(p)
	t.Cleanup(func() { SetCatalogFile("") })
}

func find(ms []ModelOption, id string) *ModelOption {
	for i := range ms {
		if ms[i].ID == id {
			return &ms[i]
		}
	}
	return nil
}

func TestCatalogFileAddsOverridesAndHides(t *testing.T) {
	writeCatalog(t, `[
	  {"id":"claude-future-9","label":"Future 9","efforts":["low","bogus","max"]},
	  {"id":"claude-opus-5-5","description":"custom","default_effort":"high"},
	  {"id":"claude-haiku-5-5","hidden":true}
	]`)
	ms := Models()
	if m := find(ms, "claude-future-9"); m == nil || m.Label != "Future 9" || len(m.Efforts) != 2 {
		t.Fatalf("added entry wrong: %+v", m)
	}
	if m := find(ms, "claude-opus-5-5"); m == nil || m.Description != "custom" || m.DefaultEffort != "high" || m.Label != "Opus 5.5" {
		t.Fatalf("override wrong: %+v", m)
	}
	if find(ms, "claude-haiku-5-5") != nil {
		t.Fatal("hidden model still listed")
	}
	if !ValidModel("claude-future-9") {
		t.Fatal("ValidModel should see catalog entries")
	}
}

func TestCatalogFileRecommendedStaysUnique(t *testing.T) {
	writeCatalog(t, `[{"id":"claude-opus-5-5","recommended":true}]`)
	rec := 0
	for _, m := range Models() {
		if m.Recommended {
			rec++
			if m.ID != "claude-opus-5-5" {
				t.Fatalf("recommended = %s", m.ID)
			}
		}
	}
	if rec != 1 {
		t.Fatalf("recommended count = %d", rec)
	}
	writeCatalog(t, `[{"id":"claude-sonnet-5-5","hidden":true}]`)
	rec = 0
	for _, m := range Models() {
		if m.Recommended {
			rec++
		}
	}
	if rec != 1 {
		t.Fatalf("hiding the recommended model left %d recommended", rec)
	}
}

func TestCatalogFileBadOrMissingFallsBack(t *testing.T) {
	writeCatalog(t, `not json`)
	if len(Models()) != len(builtinModels()) {
		t.Fatal("a broken file must leave the built-in catalog")
	}
	SetCatalogFile(filepath.Join(t.TempDir(), "absent.json"))
	t.Cleanup(func() { SetCatalogFile("") })
	if len(Models()) != len(builtinModels()) {
		t.Fatal("a missing file must leave the built-in catalog")
	}
}

func TestCatalogFileReloadsOnChange(t *testing.T) {
	p := filepath.Join(t.TempDir(), CatalogFileName)
	SetCatalogFile(p)
	t.Cleanup(func() { SetCatalogFile("") })
	if find(Models(), "claude-x") != nil {
		t.Fatal("unexpected entry")
	}
	if err := os.WriteFile(p, []byte(`[{"id":"claude-x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if find(Models(), "claude-x") == nil {
		t.Fatal("edit not picked up without restart")
	}
}
