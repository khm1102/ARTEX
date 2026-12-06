package claudecli

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/llm"
)

// Runner starts the CLI. Implementations must kill the process when ctx is
// cancelled, feed stdin, and call onLine for every stdout line (without the
// trailing newline). Returning false from onLine asks the runner to stop and
// kill the process. The returned string is (bounded) stderr for diagnostics.
//
// It is an interface held by pointer so agent.Config stays comparable.
type Runner interface {
	Run(ctx context.Context, args []string, stdin string, onLine func(line []byte) bool) (stderr string, err error)
}

// Options configures a Provider.
type Options struct {
	Runner Runner
	// Model is the full model ID (or CLI alias) passed to --model.
	Model string
	// Effort is "", or one of EffortLevels (passed to --effort).
	Effort string
	// Limiter bounds concurrent CLI processes. nil = the package default.
	Limiter *Limiter
}

// Provider is the llm.Provider backed by `claude -p`.
type Provider struct {
	opt Options
}

// New returns a Provider. Runner must be non-nil.
func New(opt Options) *Provider {
	if opt.Limiter == nil {
		opt.Limiter = DefaultLimiter
	}
	return &Provider{opt: opt}
}

// maxSystemArgBytes keeps --system-prompt well under ARG_MAX (macOS 1 MiB,
// Linux 128 KiB per single argument).
const maxSystemArgBytes = 100 * 1024

// buildArgs returns the verified flag set for a stateless call with every
// built-in tool disabled. extra carries the MCP wiring when ARTEX tools exist.
func (p *Provider) buildArgs(system string, extra []string) []string {
	args := []string{
		"-p",
		"--output-format", "stream-json", "--verbose",
		"--tools", "",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--permission-prompts", "none",
		"--no-session-persistence",
		"--disable-slash-commands",
	}
	if p.opt.Model != "" {
		args = append(args, "--model", p.opt.Model)
	}
	if p.opt.Effort != "" {
		args = append(args, "--effort", p.opt.Effort)
	}
	if system != "" {
		args = append(args, "--system-prompt", system)
	}
	return append(args, extra...)
}

// Stream runs one CLI call. The CLI emits whole assistant messages (not token
// deltas), so text arrives as one SETextDelta per content block.
func (p *Provider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if p.opt.Runner == nil {
			yield(llm.StreamEvent{}, fmt.Errorf("claude cli: no runner configured"))
			return
		}
		system := strings.Join(nonEmpty(req.System), "\n\n")
		if len(system) > maxSystemArgBytes {
			yield(llm.StreamEvent{}, fmt.Errorf("status 413: system prompt too long for the claude cli engine (%d bytes)", len(system)))
			return
		}
		prompt := RenderPrompt(req.Messages, len(req.Tools) > 0)
		if strings.TrimSpace(prompt) == "" {
			yield(llm.StreamEvent{}, fmt.Errorf("status 400: empty prompt"))
			return
		}

		release, err := p.opt.Limiter.Acquire(ctx)
		if err != nil {
			yield(llm.StreamEvent{}, err)
			return
		}
		defer release()

		var tr translator
		var extra []string
		if len(req.Tools) > 0 {
			ts, err := prepareTools(req.Tools)
			if err != nil {
				yield(llm.StreamEvent{}, fmt.Errorf("claude cli: preparing tools: %w", err))
				return
			}
			defer ts.cleanup()
			extra, tr.tools = ts.args, ts.wire
		}
		stopped := false
		stderr, runErr := p.opt.Runner.Run(ctx, p.buildArgs(system, extra), prompt, func(line []byte) bool {
			for _, ev := range tr.feed(line) {
				if !yield(ev, nil) {
					stopped = true
					return false
				}
			}
			return !tr.done
		})
		if stopped {
			return
		}
		if tr.err != nil {
			yield(llm.StreamEvent{}, tr.err)
			return
		}
		if runErr != nil {
			if ctx.Err() != nil {
				yield(llm.StreamEvent{}, ctx.Err())
				return
			}
			yield(llm.StreamEvent{}, fmt.Errorf("claude cli failed: %v: %s", runErr, oneLine(stderr, 300)))
			return
		}
		if !tr.done {
			yield(llm.StreamEvent{}, fmt.Errorf("claude cli exited without a result: %s", oneLine(stderr, 300)))
		}
	}
}

// Complete drains Stream.
func (p *Provider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// Limiter ---------------------------------------------------------------------

// Limiter is a resizable counting semaphore with context-aware Acquire. There
// is no global in-flight LLM limit elsewhere in ARTEX, and every in-flight call
// here is an OS process.
type Limiter struct {
	mu      sync.Mutex
	max     int
	cur     int
	waiters []chan struct{}
}

// DefaultMaxProcs is the default concurrent CLI process cap.
const DefaultMaxProcs = 8

// DefaultLimiter is shared by all Providers that do not bring their own.
var DefaultLimiter = NewLimiter(DefaultMaxProcs)

func NewLimiter(max int) *Limiter {
	if max < 1 {
		max = 1
	}
	return &Limiter{max: max}
}

// SetMax resizes the cap (e.g. from a setting) and wakes waiters if it grew.
func (l *Limiter) SetMax(max int) {
	if max < 1 {
		max = 1
	}
	l.mu.Lock()
	l.max = max
	l.wakeLocked()
	l.mu.Unlock()
}

// Acquire blocks until a slot is free or ctx ends. The returned func releases
// the slot and is safe to call once.
func (l *Limiter) Acquire(ctx context.Context) (func(), error) {
	for {
		l.mu.Lock()
		if l.cur < l.max {
			l.cur++
			l.mu.Unlock()
			var once sync.Once
			return func() { once.Do(l.release) }, nil
		}
		ch := make(chan struct{})
		l.waiters = append(l.waiters, ch)
		l.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			l.mu.Lock()
			for i, w := range l.waiters {
				if w == ch {
					l.waiters = append(l.waiters[:i], l.waiters[i+1:]...)
					break
				}
			}
			l.mu.Unlock()
			return nil, ctx.Err()
		}
	}
}

func (l *Limiter) release() {
	l.mu.Lock()
	l.cur--
	l.wakeLocked()
	l.mu.Unlock()
}

// wakeLocked wakes enough waiters to fill free slots; they re-check in Acquire.
func (l *Limiter) wakeLocked() {
	free := l.max - l.cur
	for free > 0 && len(l.waiters) > 0 {
		close(l.waiters[0])
		l.waiters = l.waiters[1:]
		free--
	}
}
