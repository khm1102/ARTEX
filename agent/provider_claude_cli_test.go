package agent

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/claudecli"
)

type stubClaudeRunner struct{}

func (stubClaudeRunner) Run(context.Context, []string, string, func([]byte) bool) (string, error) {
	return "", nil
}

var _ claudecli.Runner = stubClaudeRunner{}

func TestConfigFromClaudeCLI(t *testing.T) {
	c := ConfigFrom("claude-cli", "", "https://example.invalid", "sk-leak", "http://proxy:3128")
	if c.Format != FormatClaudeCLI || c.Provider() != "claude-cli" {
		t.Fatalf("format = %q provider = %q", c.Format, c.Provider())
	}
	if c.BaseURL != "" || c.APIKey != "" || c.Proxy != "" {
		t.Fatalf("endpoint/key/proxy must be dropped: %+v", c)
	}
	if c.Model == "" {
		t.Fatal("expected a default model")
	}
	if c.NeedsAPIKey() {
		t.Fatal("claude-cli must not require an API key")
	}
}

func TestClaudeCLINewProvider(t *testing.T) {
	c := ConfigFrom("claude-cli", "claude-haiku-5-5", "", "", "")
	if _, err := c.NewProvider(); err == nil {
		t.Fatal("expected an error without a runner")
	}
	c.ClaudeRunner = stubClaudeRunner{}
	if _, err := c.NewProvider(); err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	c.ReasoningEffort = "ultra"
	if _, err := c.NewProvider(); err == nil {
		t.Fatal("expected an error for an unsupported effort")
	}
	// Config must stay comparable (applyLLM compares configs with ==).
	a, b := c, c
	if a != b {
		t.Fatal("Config should compare equal to a copy of itself")
	}
}
