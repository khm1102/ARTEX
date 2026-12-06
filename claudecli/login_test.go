package claudecli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// fakeCLI mimics the observed `claude auth login` stdio behaviour: banner, URL
// line, a prompt without newline, then reads the code from stdin.
func fakeCLI(t *testing.T) *ExecRunner {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	script := filepath.Join(t.TempDir(), "claude")
	body := "#!/bin/sh\n" +
		"echo 'Opening browser to sign in…'\n" +
		"echo \"If the browser didn't open, visit:\"\n" +
		"echo 'https://claude.ai/oauth/authorize?opaque-token'\n" +
		"printf 'Paste code here if prompted > '\n" +
		"read code\n" +
		"[ \"$code\" = good ] && exit 0\n" +
		"echo 'bad code' >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return &ExecRunner{Path: script, Configure: func(cmd *exec.Cmd) error { cmd.Env = os.Environ(); return nil }}
}

func waitState(t *testing.T, m *LoginManager, want LoginState) LoginInfo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if i := m.Info(); i.State == want {
			return i
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state never became %q (now %+v)", want, m.Info())
	return LoginInfo{}
}

func TestLoginFlowSuccess(t *testing.T) {
	m := &LoginManager{Runner: fakeCLI(t)}
	if _, err := m.Start(); err != nil {
		t.Fatal(err)
	}
	info := waitState(t, m, LoginAwaitingCode)
	if info.URL != "https://claude.ai/oauth/authorize?opaque-token" {
		t.Fatalf("url = %q", info.URL)
	}
	if err := m.SubmitCode("bad\nx"); err == nil {
		t.Fatal("a code with a newline must be rejected")
	}
	if err := m.SubmitCode("good"); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, LoginDone)
}

func TestLoginFlowBadCode(t *testing.T) {
	m := &LoginManager{Runner: fakeCLI(t)}
	if _, err := m.Start(); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, LoginAwaitingCode)
	if err := m.SubmitCode("nope"); err != nil {
		t.Fatal(err)
	}
	if got := waitState(t, m, LoginFailed); got.Error == "" {
		t.Fatal("expected an error message")
	}
}

func TestLoginCancelAndNoCode(t *testing.T) {
	m := &LoginManager{Runner: fakeCLI(t)}
	if err := m.SubmitCode("x"); err == nil {
		t.Fatal("submitting without a sign-in must fail")
	}
	if _, err := m.Start(); err != nil {
		t.Fatal(err)
	}
	waitState(t, m, LoginAwaitingCode)
	m.Cancel()
	if got := m.Info().State; got != LoginIdle {
		t.Fatalf("after cancel state = %q", got)
	}
	time.Sleep(100 * time.Millisecond) // the killed process must not flip it to failed/done
	if got := m.Info().State; got != LoginIdle {
		t.Fatalf("state changed after cancel: %q", got)
	}
}
