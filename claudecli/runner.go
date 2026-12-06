package claudecli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ExecRunner runs the real `claude` binary. The server injects Configure to
// apply the unprivileged uid drop and the allow-listed environment
// (server.applyExecCredential / agentProcessEnv); this package cannot import
// server.
type ExecRunner struct {
	// Path is the claude binary ("" = "claude" from PATH).
	Path string
	// Configure is called with the fully built command before Start, after Dir
	// is set. It should set cmd.Env and cmd.SysProcAttr.Credential. It may
	// return an error to refuse the launch (e.g. exec privilege required but
	// unavailable).
	Configure func(cmd *exec.Cmd) error
}

const maxStderr = 8 * 1024

// command builds the claude command with the throwaway cwd and the injected
// identity/environment. cleanup removes the cwd.
func (r *ExecRunner) command(ctx context.Context, args []string) (cmd *exec.Cmd, cleanup func(), err error) {
	path := r.Path
	if path == "" {
		path = "claude"
	}
	// Empty throwaway cwd: nothing for the CLI to discover (no repo, no CLAUDE.md).
	dir, err := os.MkdirTemp("", "artex-claude-*")
	if err != nil {
		return nil, nil, err
	}
	// MkdirTemp makes it 0700 owned by the server; a child dropped to another uid
	// could not chdir into it ("fork/exec ...: permission denied"). It is empty,
	// so world-readable is fine.
	if err := os.Chmod(dir, 0o755); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	cmd = exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	if r.Configure != nil {
		if err := r.Configure(cmd); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	return cmd, cleanup, nil
}

// Run implements Runner.
func (r *ExecRunner) Run(ctx context.Context, args []string, stdin string, onLine func([]byte) bool) (string, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd, cleanup, err := r.command(runCtx, args)
	if err != nil {
		return "", err
	}
	defer cleanup()
	cmd.Stdin = strings.NewReader(stdin) // closed at EOF => no 3s "no stdin" wait
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	rd := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, rerr := rd.ReadBytes('\n') // no line-length cap (assistant lines can be large)
		if len(line) > 0 {
			if !onLine(bytes.TrimRight(line, "\r\n")) {
				cancel() // kill: result seen or consumer stopped
				break
			}
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				cancel()
			}
			break
		}
	}
	// Drain so the child is never blocked on a full pipe before it is killed.
	_, _ = io.Copy(io.Discard, stdout)
	werr := cmd.Wait()
	if werr != nil && runCtx.Err() != nil && ctx.Err() == nil {
		werr = nil // we cancelled it ourselves after the result line
	}
	return stderr.String(), werr
}

// limitedBuffer keeps the first maxStderr bytes and drops the rest.
type limitedBuffer struct{ b bytes.Buffer }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxStderr - l.b.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.b.Write(p[:room])
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return l.b.String() }
