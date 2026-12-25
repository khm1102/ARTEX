package server

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmpool"
)

// A subscription-login profile (claude-cli, kimi-oauth) has no API key. As the
// active profile it must still load, alone and at the head of the failover chain;
// it must not join another profile's chain as a fallback.
func TestSubscriptionProfileActiveWithPool(t *testing.T) {
	m, s := runtimeGuardServer(t)
	if err := m.SetLLMPoolEnabled(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.SetLLMPoolEnabled(false) })
	save := func(p db.LLMProfile) int64 {
		id, err := m.pg.SaveProfile(&p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = m.pg.Exec("DELETE FROM llm_profiles WHERE id=$1", id) })
		return id
	}
	keyed := save(db.LLMProfile{Name: "sub-keyed", Model: "m", Format: "openai", BaseURL: "https://model.example/v1", APIKey: "fixture"})
	for _, format := range []string{"claude-cli", "kimi-oauth"} {
		id := save(db.LLMProfile{Name: "sub-" + format, Model: "m", Format: format})
		if err := m.pg.SetActiveProfile(id); err != nil {
			t.Fatal(err)
		}
		if got := s.reapplyActiveProfile(); got != "applied" {
			t.Fatalf("%s: reload = %q, want applied", format, got)
		}
		pool, ok := s.llmProv.(*llmpool.Pool)
		if !ok || len(pool.Members()) != 2 || pool.Members()[0].ID != id || pool.Members()[1].ID != keyed {
			t.Fatalf("%s: expected the active profile with the keyed fallback", format)
		}
	}
	if err := m.pg.SetActiveProfile(keyed); err != nil {
		t.Fatal(err)
	}
	chain, err := m.pg.PoolProfiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range chain {
		if p.Format == "claude-cli" || p.Format == "kimi-oauth" {
			t.Errorf("%s joined the chain as a fallback", p.Format)
		}
	}
}
