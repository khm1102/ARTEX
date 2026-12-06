package claudecli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// Shapes below were captured from `claude -p --output-format stream-json
// --verbose` v2.1.337 (ids and paths stripped).
const (
	okInit   = `{"type":"system","subtype":"init","tools":[],"mcp_servers":[],"model":"claude-sonnet-5-5"}`
	okAssist = `{"type":"assistant","message":{"model":"claude-sonnet-5-5","role":"assistant","content":[{"type":"text","text":"pong"}],"stop_reason":null,"usage":{"input_tokens":2,"cache_creation_input_tokens":2379,"cache_read_input_tokens":649,"output_tokens":4}}}`
	okRate   = `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1796548800,"rateLimitType":"five_hour"}}`
	okResult = `{"type":"result","subtype":"success","is_error":false,"result":"pong","stop_reason":"end_turn","total_cost_usd":0.0096249,"usage":{"input_tokens":2,"cache_creation_input_tokens":2379,"cache_read_input_tokens":649,"output_tokens":4}}`

	badModelAssist = `{"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"There's an issue with the selected model (bogus-model). It may not exist or you may not have access to it."}],"usage":{"input_tokens":0,"output_tokens":0}}}`
	badModelResult = `{"type":"result","subtype":"success","is_error":true,"result":"There's an issue with the selected model (bogus-model). It may not exist or you may not have access to it.","stop_reason":"stop_sequence","terminal_reason":"api_error","total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0}}`
)

type fakeRunner struct {
	lines  []string
	stderr string
	err    error
	args   []string
	stdin  string
	calls  int32
}

func (f *fakeRunner) Run(ctx context.Context, args []string, stdin string, onLine func([]byte) bool) (string, error) {
	atomic.AddInt32(&f.calls, 1)
	f.args, f.stdin = args, stdin
	for _, l := range f.lines {
		if !onLine([]byte(l)) {
			break
		}
	}
	return f.stderr, f.err
}

func userReq(text string) llm.CompletionRequest {
	return llm.CompletionRequest{
		System:   []string{"be terse"},
		Messages: []llm.Message{llm.UserText(text)},
	}
}

func collect(t *testing.T, p *Provider, req llm.CompletionRequest) ([]llm.StreamEvent, error) {
	t.Helper()
	var evs []llm.StreamEvent
	for ev, err := range p.Stream(context.Background(), req) {
		if err != nil {
			return evs, err
		}
		evs = append(evs, ev)
	}
	return evs, nil
}

func TestStreamSuccess(t *testing.T) {
	r := &fakeRunner{lines: []string{okInit, okAssist, okRate, okResult}}
	p := New(Options{Runner: r, Model: "claude-sonnet-5-5", Effort: "low"})
	evs, err := collect(t, p, userReq("ping"))
	if err != nil {
		t.Fatal(err)
	}
	want := []llm.StreamEventType{llm.SEMessageStart, llm.SETextDelta, llm.SEMessageDelta, llm.SEMessageStop}
	if len(evs) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(evs), len(want), evs)
	}
	for i, w := range want {
		if evs[i].Type != w {
			t.Fatalf("event %d = %v, want %v", i, evs[i].Type, w)
		}
	}
	if evs[1].Text != "pong" {
		t.Fatalf("text = %q", evs[1].Text)
	}
	// InputTokens must include the cache subsets (2 + 649 + 2379).
	u := evs[2].Usage
	if u.InputTokens != 3030 || u.CacheReadTokens != 649 || u.CacheWriteTokens != 2379 || u.OutputTokens != 4 {
		t.Fatalf("usage = %+v", u)
	}
	if evs[0].Usage.OutputTokens != 0 || evs[0].Usage.InputTokens != 3030 {
		t.Fatalf("start usage = %+v", evs[0].Usage)
	}
	if evs[2].StopReason != "end_turn" {
		t.Fatalf("stop = %q", evs[2].StopReason)
	}
}

func TestCompleteAndArgs(t *testing.T) {
	r := &fakeRunner{lines: []string{okInit, okAssist, okResult}}
	p := New(Options{Runner: r, Model: "claude-haiku-5-5", Effort: "max"})
	msg, stop, usage, err := p.Complete(context.Background(), userReq("ping"))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Text() != "pong" || stop != "end_turn" || usage.OutputTokens != 4 {
		t.Fatalf("msg=%q stop=%q usage=%+v", msg.Text(), stop, usage)
	}
	if r.stdin != "ping" {
		t.Fatalf("stdin = %q", r.stdin)
	}
	joined := strings.Join(r.args, "\x00")
	for _, must := range []string{"-p", "--tools\x00", "--strict-mcp-config", "--no-session-persistence", "--disable-slash-commands",
		"--model\x00claude-haiku-5-5", "--effort\x00max", "--system-prompt\x00be terse", "--setting-sources\x00"} {
		if !strings.Contains(joined, must) {
			t.Errorf("args missing %q: %q", must, r.args)
		}
	}
	// --tools must be followed by an EMPTY argument (all built-in tools off).
	for i, a := range r.args {
		if a == "--tools" && (i+1 >= len(r.args) || r.args[i+1] != "") {
			t.Fatalf("--tools not followed by empty arg: %q", r.args)
		}
	}
}

const toolUseAssist = `{"type":"assistant","message":{"model":"claude-sonnet-5-5","role":"assistant","content":[{"type":"text","text":"Checking."},{"type":"tool_use","id":"toolu_01","name":"mcp__artex__Bash","input":{"command":"ls"}}],"usage":{"input_tokens":3,"cache_creation_input_tokens":100,"cache_read_input_tokens":50,"output_tokens":9}}}`

func TestToolCallHandedToHost(t *testing.T) {
	// No result line follows: the runner stops reading at the tool_use (the real
	// ExecRunner kills the process), so the CLI never executes the call.
	r := &fakeRunner{lines: []string{okInit, toolUseAssist, okResult}}
	p := New(Options{Runner: r, Model: "claude-sonnet-5-5"})
	req := userReq("do it")
	req.Tools = []llm.ToolSchema{{Name: "Bash", Description: "run", InputSchema: map[string]any{"type": "object"}}}
	evs, err := collect(t, p, req)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []llm.StreamEventType
	for _, e := range evs {
		kinds = append(kinds, e.Type)
	}
	want := []llm.StreamEventType{llm.SEMessageStart, llm.SETextDelta, llm.SEToolUseStart, llm.SEToolInputJSON, llm.SEMessageDelta, llm.SEMessageStop}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("event %d = %v, want %v (%v)", i, kinds[i], want[i], kinds)
		}
	}
	if evs[2].ToolName != "Bash" || evs[2].ToolID != "toolu_01" {
		t.Fatalf("tool start = %+v", evs[2])
	}
	if evs[3].Text != `{"command":"ls"}` {
		t.Fatalf("input = %q", evs[3].Text)
	}
	if evs[4].StopReason != "tool_use" || evs[4].Usage.InputTokens != 153 || evs[4].Usage.OutputTokens != 9 {
		t.Fatalf("delta = %+v", evs[4])
	}
	joined := strings.Join(r.args, "\x00")
	if !strings.Contains(joined, "--mcp-config") || !strings.Contains(joined, "--allowedTools\x00mcp__artex__Bash") {
		t.Fatalf("tool wiring missing: %q", r.args)
	}
}

func TestPrepareToolsFiles(t *testing.T) {
	ts, err := prepareTools([]llm.ToolSchema{
		{Name: "Bash"}, {Name: "mcp__x__y"}, {Name: "a.b"}, {Name: "a_b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.cleanup()
	if ts.wire["mcp__artex__Bash"] != "Bash" || ts.wire["mcp__artex__a_b"] != "a.b" {
		t.Fatalf("wire = %v", ts.wire)
	}
	if ts.wire["mcp__artex__a_b_2"] != "a_b" {
		t.Fatalf("a colliding sanitized name must get a unique wire name: %v", ts.wire)
	}
	if len(ts.args) != 4 || ts.args[0] != "--mcp-config" {
		t.Fatalf("args = %v", ts.args)
	}
	if _, err := os.Stat(ts.args[1]); err != nil {
		t.Fatalf("mcp config not written: %v", err)
	}
	ts.cleanup()
	if _, err := os.Stat(ts.args[1]); !os.IsNotExist(err) {
		t.Fatal("cleanup must remove the directory")
	}
}

func TestStubServesToolList(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	ts, err := prepareTools([]llm.ToolSchema{{Name: "Bash", Description: "run", InputSchema: map[string]any{"type": "object"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.cleanup()
	cfgDir := filepath.Dir(ts.args[1])
	cmd := exec.Command("python3", "-I", filepath.Join(cfgDir, "stub.py"), filepath.Join(cfgDir, "tools.json"))
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"Bash"}}` + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{`"name": "artex"`, `"name": "Bash"`, `"isError": true`} {
		if !strings.Contains(strings.ReplaceAll(s, `":"`, `": "`), want) {
			t.Errorf("stub output missing %s: %s", want, s)
		}
	}
}

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		name, result, terminal string
		rl                     *RateLimitInfo
		want                   string
	}{
		{"model", "There's an issue with the selected model (x). It may not exist or you may not have access to it.", "api_error", nil, "status 404"},
		{"login", "Not logged in · Please run /login", "api_error", nil, "status 401"},
		{"quota", "anything", "api_error", &RateLimitInfo{Status: "rejected", RateLimitType: "five_hour", ResetsAt: 5}, "status 402"},
		{"toolong", "Prompt is too long", "api_error", nil, "status 413"},
		{"overloaded", "API Error: Overloaded", "api_error", nil, "status 529"},
		{"other", "weird", "api_error", nil, "claude cli api_error"},
	}
	for _, c := range cases {
		err := classify(c.result, c.terminal, c.rl)
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v does not contain %q", c.name, err, c.want)
		}
	}
	// The quota error must avoid transient-limit vocabulary, or
	// agent.IsQuotaExhaustedMessage would refuse to treat it as exhaustion.
	q := classify("x", "api_error", &RateLimitInfo{Status: "rejected", RateLimitType: "five_hour"}).Error()
	for _, bad := range []string{"rate limit", "rpm", "tpm", "too many requests", "requests per minute"} {
		if strings.Contains(strings.ToLower(q), bad) {
			t.Errorf("quota error contains %q: %s", bad, q)
		}
	}
}

func TestErrorResultSurfaces(t *testing.T) {
	r := &fakeRunner{lines: []string{okInit, badModelAssist, badModelResult}, err: assertErr("exit status 1")}
	p := New(Options{Runner: r, Model: "bogus-model"})
	_, err := collect(t, p, userReq("x"))
	if err == nil || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("err = %v", err)
	}
}

type assertErr string

func (e assertErr) Error() string { return string(e) }

func TestNoResultLine(t *testing.T) {
	r := &fakeRunner{lines: []string{okInit}, stderr: "boom", err: assertErr("exit status 2")}
	_, err := collect(t, New(Options{Runner: r}), userReq("x"))
	if err == nil || !strings.Contains(err.Error(), "claude cli failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestRenderPrompt(t *testing.T) {
	if got := RenderPrompt([]llm.Message{llm.UserText("hello")}, false); got != "hello" {
		t.Fatalf("single = %q", got)
	}
	multi := RenderPrompt([]llm.Message{
		llm.UserText("a"),
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, Name: "Bash", Input: json.RawMessage(`{"c":"ls"}`)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("id1", "out", false)}},
	}, true)
	for _, want := range []string{"<user>\na\n</user>", "[tool call Bash: {\"c\":\"ls\"}]", "[tool result: out]"} {
		if !strings.Contains(multi, want) {
			t.Errorf("missing %q in %q", want, multi)
		}
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(2)
	var cur, peak int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := l.Acquire(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			n := atomic.AddInt32(&cur, 1)
			for {
				p := atomic.LoadInt32(&peak)
				if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			atomic.AddInt32(&cur, -1)
			rel()
		}()
	}
	wg.Wait()
	if peak > 2 {
		t.Fatalf("peak concurrency %d > 2", peak)
	}
}

func TestLimiterCancel(t *testing.T) {
	l := NewLimiter(1)
	rel, _ := l.Acquire(context.Background())
	defer rel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := l.Acquire(ctx); err == nil {
		t.Fatal("expected context error while the slot is held")
	}
}

func TestModelCatalog(t *testing.T) {
	ms := Models()
	if len(ms) == 0 {
		t.Fatal("empty catalog")
	}
	rec := 0
	for _, m := range ms {
		if m.ID == "" || m.Label == "" || len(m.Efforts) == 0 {
			t.Errorf("incomplete: %+v", m)
		}
		if m.Recommended {
			rec++
		}
	}
	if rec != 1 {
		t.Fatalf("want exactly one recommended model, got %d", rec)
	}
	if !ValidModel("claude-haiku-5-5") || !ValidModel("haiku") || ValidModel("nope") {
		t.Fatal("ValidModel mismatch")
	}
	if !ValidEffort("") || !ValidEffort("xhigh") || ValidEffort("ultra") {
		t.Fatal("ValidEffort mismatch")
	}
}
