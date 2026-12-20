package server

import (
	"net/http"
	"os"
	"os/exec"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/claudecli"
)

// claudeRunner returns the server's single claude CLI runner. It is created
// once and reused: agent.Config is compared with ==, so a fresh pointer on
// every config load would make the active profile look changed each time.
func (s *Server) claudeRunner() *claudecli.ExecRunner {
	s.claudeRunOnce.Do(func() {
		priv := s.execPriv
		s.claudeRun = &claudecli.ExecRunner{
			Path: os.Getenv("ARTEX_CLAUDE_BIN"), // "" = `claude` from PATH
			Configure: func(cmd *exec.Cmd) error {
				cmd.Env = claudeCLIEnv()
				applyExecCredential(cmd, priv) // uid drop + executor HOME when enabled
				return nil
			},
		}
	})
	return s.claudeRun
}

// injectClaudeRunner gives claude-cli profiles their runner; other formats are untouched.
// It also hands kimi-oauth profiles their sign-in store (see kimi_oauth.go).
func (s *Server) injectClaudeRunner(cfg *agent.Config) {
	if cfg.Format == agent.FormatClaudeCLI {
		cfg.ClaudeRunner = s.claudeRunner()
	}
	if cfg.Format == agent.FormatKimiOAuth {
		cfg.KimiTokens = s.kimiTokens()
	}
}

// claudeCLIModels serves the `/model`-style picker: the catalog plus the
// effort levels the CLI documents.
func (s *Server) claudeCLIModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"models":  claudecli.Models(),
		"efforts": claudecli.EffortLevels,
	})
}

// claudeCLIStatus reports the CLI login (UI-safe subset only).
func (s *Server) claudeCLIStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, claudecli.Status(r.Context(), s.claudeRunner()))
}

// loginManager returns the shared sign-in driver, wiring its runner on first use.
func (s *Server) loginManager() *claudecli.LoginManager {
	run := s.claudeRunner()
	s.claudeLoginOnce.Do(func() { s.claudeLogin.Runner = run })
	return &s.claudeLogin
}

func (s *Server) claudeCLILoginInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.loginManager().Info())
}

func (s *Server) claudeCLILoginStart(w http.ResponseWriter, r *http.Request) {
	info, err := s.loginManager().Start()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) claudeCLILoginCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := decode(w, r, &body); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.loginManager().SubmitCode(body.Code); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, s.loginManager().Info())
}

func (s *Server) claudeCLILoginCancel(w http.ResponseWriter, r *http.Request) {
	s.loginManager().Cancel()
	writeJSON(w, 200, s.loginManager().Info())
}

func (s *Server) claudeCLILogout(w http.ResponseWriter, r *http.Request) {
	if err := s.loginManager().Logout(r.Context()); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
