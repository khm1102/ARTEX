package claudecli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

// LoginState is the phase of an in-UI `claude auth login`.
type LoginState string

const (
	LoginIdle         LoginState = "idle"
	LoginStarting     LoginState = "starting"      // process started, URL not seen yet
	LoginAwaitingCode LoginState = "awaiting_code" // URL shown; waiting for the pasted code
	LoginDone         LoginState = "done"
	LoginFailed       LoginState = "failed"
)

// LoginInfo is what the UI sees. URL is the sign-in link the CLI printed.
type LoginInfo struct {
	State LoginState `json:"state"`
	URL   string     `json:"url,omitempty"`
	Error string     `json:"error,omitempty"`
}

// loginTimeout bounds one sign-in attempt.
const loginTimeout = 5 * time.Minute

// maxCodeLen bounds the pasted code; real codes are far shorter.
const maxCodeLen = 512

var loginURLRe = regexp.MustCompile(`https://(?:[a-z0-9-]+\.)?(?:claude\.ai|anthropic\.com)/\S+`)

// LoginManager drives the OFFICIAL `claude auth login` as a child process: it
// relays the sign-in URL the CLI prints and the code the user pastes back into
// its stdin. It does not implement any part of the OAuth flow, and never reads
// the credential store.
//
// Observed (v2.1.337, piped stdio, no TTY): the CLI prints "Opening browser to
// sign in…", the URL on its own line, then "Paste code here if prompted > "
// (no newline) and waits on stdin. NOT verified: that a pasted code completes
// the login (needs a human to approve in a browser).
type LoginManager struct {
	Runner *ExecRunner

	mu     sync.Mutex
	info   LoginInfo
	stdin  io.WriteCloser
	cancel context.CancelFunc
}

// Info returns the current state.
func (m *LoginManager) Info() LoginInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.info.State == "" {
		return LoginInfo{State: LoginIdle}
	}
	return m.info
}

func (m *LoginManager) set(f func(*LoginInfo)) {
	m.mu.Lock()
	f(&m.info)
	m.mu.Unlock()
}

// Start begins a sign-in. Only one runs at a time; starting again while one is
// active returns its current state.
func (m *LoginManager) Start() (LoginInfo, error) {
	m.mu.Lock()
	if s := m.info.State; s == LoginStarting || s == LoginAwaitingCode {
		info := m.info
		m.mu.Unlock()
		return info, nil
	}
	m.mu.Unlock()
	if m.Runner == nil {
		return LoginInfo{}, errors.New("no CLI runner configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	cmd, cleanup, err := m.Runner.command(ctx, []string{"auth", "login", "--claudeai"})
	if err != nil {
		cancel()
		return LoginInfo{}, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		cleanup()
		return LoginInfo{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanup()
		return LoginInfo{}, err
	}
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	// Never open a browser on the server; the user opens the URL themselves.
	cmd.Env = append(cmd.Env, "BROWSER=true")
	if err := cmd.Start(); err != nil {
		cancel()
		cleanup()
		return LoginInfo{}, err
	}

	m.mu.Lock()
	m.info = LoginInfo{State: LoginStarting}
	m.stdin = stdin
	m.cancel = cancel
	m.mu.Unlock()

	go func() {
		defer cleanup()
		defer cancel()
		rd := bufio.NewReader(stdout)
		for {
			line, err := rd.ReadString('\n')
			if u := loginURLRe.FindString(line); u != "" {
				m.set(func(i *LoginInfo) {
					if i.State == LoginStarting {
						i.State, i.URL = LoginAwaitingCode, u
					}
				})
			}
			if err != nil {
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
		werr := cmd.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stdin = nil
		switch {
		case m.info.State == LoginIdle: // cancelled
		case werr == nil:
			m.info = LoginInfo{State: LoginDone}
		case ctx.Err() == context.DeadlineExceeded:
			m.info = LoginInfo{State: LoginFailed, Error: "sign-in timed out"}
		default:
			m.info = LoginInfo{State: LoginFailed, Error: oneLine(stderr.String(), 240)}
			if m.info.Error == "" {
				m.info.Error = "sign-in failed"
			}
		}
	}()
	return m.Info(), nil
}

// SubmitCode writes the pasted code to the CLI's stdin.
func (m *LoginManager) SubmitCode(code string) error {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > maxCodeLen || strings.ContainsAny(code, "\r\n\x00") {
		return errors.New("invalid code")
	}
	m.mu.Lock()
	w := m.stdin
	state := m.info.State
	m.mu.Unlock()
	if w == nil || state != LoginAwaitingCode {
		return errors.New("no sign-in is waiting for a code")
	}
	_, err := io.WriteString(w, code+"\n")
	return err
}

// Cancel aborts a running sign-in.
func (m *LoginManager) Cancel() {
	m.mu.Lock()
	cancel := m.cancel
	m.info = LoginInfo{State: LoginIdle}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Logout runs `claude auth logout` and clears any sign-in state.
func (m *LoginManager) Logout(ctx context.Context) error {
	m.Cancel()
	if m.Runner == nil {
		return errors.New("no CLI runner configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	stderr, err := m.Runner.Run(ctx, []string{"auth", "logout"}, "", func([]byte) bool { return true })
	if err != nil {
		return errors.New(oneLine(err.Error()+": "+stderr, 200))
	}
	return nil
}
