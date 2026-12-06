// Package claudecli implements an llm.Provider that runs the local Claude Code
// CLI (`claude -p`, subscription OAuth login) as a model backend.
//
// Phase 1 scope: tool-less, single-shot calls only. The CLI is started with all
// built-in tools disabled; requests that carry tools are rejected. ARTEX tools
// over MCP (phase 2) are intentionally not wired here.
package claudecli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/llm"
)

// rawUsage is the Anthropic-style usage object in `assistant` / `result` lines.
type rawUsage struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
}

// normalized converts to ARTEX/Norma semantics, where InputTokens INCLUDES the
// cache read/write subsets (llmrec subtracts them again when pricing).
func (u rawUsage) normalized() llm.Usage {
	return llm.Usage{
		InputTokens:      u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheCreationTokens,
	}
}

// inputSide is the usage carried by SEMessageStart (no output tokens yet).
func (u rawUsage) inputSide() llm.Usage {
	n := u.normalized()
	n.OutputTokens = 0
	return n
}

// RateLimitInfo mirrors the CLI's `rate_limit_event.rate_limit_info`.
type RateLimitInfo struct {
	Status        string  `json:"status"` // "allowed", "allowed_warning", "rejected" (rejected inferred, unverified)
	ResetsAt      int64   `json:"resetsAt"`
	RateLimitType string  `json:"rateLimitType"` // "five_hour", "seven_day", ...
	Utilization   float64 `json:"-"`
}

type rawLine struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`

	Message *struct {
		Model   string `json:"model"`
		Content []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		Usage rawUsage `json:"usage"`
	} `json:"message"`

	// result line
	IsError        bool     `json:"is_error"`
	Result         string   `json:"result"`
	StopReason     string   `json:"stop_reason"`
	TerminalReason string   `json:"terminal_reason"`
	Usage          rawUsage `json:"usage"`
	TotalCostUSD   float64  `json:"total_cost_usd"`

	RateLimitInfo *RateLimitInfo `json:"rate_limit_info"`
}

// Meta is what the CLI reported besides the model text. Exposed for status UI
// and diagnostics; the llm.Provider contract does not carry it.
type Meta struct {
	Model        string
	CostUSD      float64
	RateLimit    *RateLimitInfo
	TerminalNote string
}

// translator turns CLI NDJSON lines into llm.StreamEvents.
type translator struct {
	// tools maps the wire name the CLI reports (mcp__artex__<x>) to the ARTEX
	// tool name. Empty for tool-less calls.
	tools   map[string]string
	started bool
	text    strings.Builder
	meta    Meta
	calls   int
	done    bool
	err     error
}

// realName maps a wire tool name back to the ARTEX tool name.
func (t *translator) realName(wire string) string {
	if n, ok := t.tools[wire]; ok {
		return n
	}
	return strings.TrimPrefix(wire, wirePrefix)
}

// feed consumes one NDJSON line and returns the events to emit. After it
// returns a non-nil error from t.err the stream must stop.
func (t *translator) feed(line []byte) []llm.StreamEvent {
	line = trimLine(line)
	if len(line) == 0 {
		return nil
	}
	var l rawLine
	if err := json.Unmarshal(line, &l); err != nil {
		// Non-JSON noise (e.g. a warning printed to stdout): ignore.
		return nil
	}
	switch l.Type {
	case "assistant":
		if l.Message == nil {
			return nil
		}
		if l.Message.Model == "<synthetic>" {
			// Text the CLI wrote itself (e.g. "issue with the selected model").
			// It is the error body; the following is_error result carries it.
			// Emitting it as output would count as committed output and block
			// same-provider retry / failover.
			return nil
		}
		if l.Message.Model != "" {
			t.meta.Model = l.Message.Model
		}
		var evs []llm.StreamEvent
		for _, b := range l.Message.Content {
			switch b.Type {
			case "text":
				if b.Text == "" {
					continue
				}
				evs = append(evs, t.start(l.Message.Usage)...)
				t.text.WriteString(b.Text)
				evs = append(evs, llm.StreamEvent{Type: llm.SETextDelta, Text: b.Text})
			case "thinking":
				if b.Thinking == "" {
					continue
				}
				evs = append(evs, t.start(l.Message.Usage)...)
				evs = append(evs, llm.StreamEvent{Type: llm.SEThinkingDelta, Text: b.Thinking})
			case "tool_use":
				// The CLI reports the call BEFORE running it. Hand it to ARTEX's
				// own tool loop and stop the process (the runner kills it once
				// done is set), so the call is never executed by the CLI.
				evs = append(evs, t.start(l.Message.Usage)...)
				input := string(b.Input)
				if input == "" || input == "null" {
					input = "{}"
				}
				evs = append(evs,
					llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: b.ID, ToolName: t.realName(b.Name)},
					llm.StreamEvent{Type: llm.SEToolInputJSON, Text: input},
				)
				t.calls++
			}
		}
		if t.calls > 0 {
			t.done = true
			evs = append(evs,
				llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "tool_use", Usage: l.Message.Usage.normalized()},
				llm.StreamEvent{Type: llm.SEMessageStop},
			)
		}
		return evs
	case "rate_limit_event":
		if l.RateLimitInfo != nil {
			t.meta.RateLimit = l.RateLimitInfo
		}
	case "result":
		t.done = true
		t.meta.CostUSD = l.TotalCostUSD
		t.meta.TerminalNote = l.TerminalReason
		if l.IsError || l.TerminalReason == "api_error" {
			t.err = classify(l.Result, l.TerminalReason, t.meta.RateLimit)
			return nil
		}
		evs := t.start(l.Usage)
		evs = append(evs,
			llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: mapStop(l.StopReason), Usage: l.Usage.normalized()},
			llm.StreamEvent{Type: llm.SEMessageStop},
		)
		return evs
	}
	return nil
}

func (t *translator) start(u rawUsage) []llm.StreamEvent {
	if t.started {
		return nil
	}
	t.started = true
	return []llm.StreamEvent{{Type: llm.SEMessageStart, Usage: u.inputSide()}}
}

// mapStop maps the CLI's stop_reason onto the Anthropic-style strings the
// harness expects. A tool-less run cannot end in tool_use.
func mapStop(s string) string {
	switch s {
	case "", "stop_sequence", "end_turn":
		return "end_turn"
	case "max_tokens", "refusal":
		return s
	default:
		return s
	}
}

func trimLine(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

// Error classification --------------------------------------------------------
//
// ARTEX routes failures by parsing "status NNN" out of error TEXT (there is no
// typed error): llmpool.shouldFailover/isHardFailure, server isQuotaExhaustedError,
// isRetryableStreamError. The strings below are shaped for those parsers.
//
// UNVERIFIED: the CLI's exact wording for an exhausted subscription window was
// not observed (only the model-not-found error was). The quota branch keys on
// rate_limit_event status "rejected" and on a few phrases; refine against real
// output when a window is actually exhausted.

func classify(result, terminal string, rl *RateLimitInfo) error {
	low := strings.ToLower(result)
	snip := oneLine(result, 240)

	switch {
	case containsAny(low, "not logged in", "please run /login", "run /login", "invalid authentication", "oauth token has expired", "authentication_error", "invalid api key"):
		return fmt.Errorf("status 401: claude cli is not logged in or the login expired: %s", snip)

	case rl != nil && rl.Status == "rejected",
		containsAny(low, "usage limit reached", "reached your usage limit", "limit will reset", "you've hit your limit", "weekly limit", "5-hour limit"):
		window := "subscription"
		if rl != nil && rl.RateLimitType != "" {
			window = rl.RateLimitType
		}
		// Deliberately avoids transient-limit vocabulary (rate limit, rpm, ...):
		// agent.IsQuotaExhaustedMessage returns false when it sees those.
		return fmt.Errorf("status 402: quota exceeded, %s usage window exhausted (resets_at=%d)", window, resetsAt(rl))

	case containsAny(low, "unrecognized_model", "issue with the selected model", "may not exist or you may not have access"):
		return fmt.Errorf("status 404: model not available to this subscription: %s", snip)

	case containsAny(low, "prompt is too long", "context length", "maximum context"):
		return fmt.Errorf("status 413: prompt too long: %s", snip)

	case containsAny(low, "overloaded", "529"):
		return fmt.Errorf("status 529: claude service overloaded: %s", snip)

	case containsAny(low, "429", "too many requests"):
		return fmt.Errorf("status 429: too many requests: %s", snip)
	}
	if terminal == "" {
		terminal = "error"
	}
	// No status => treated as a transport error (fails over / retries).
	return fmt.Errorf("claude cli %s: %s", terminal, snip)
}

func resetsAt(rl *RateLimitInfo) int64 {
	if rl == nil {
		return 0
	}
	return rl.ResetsAt
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}
