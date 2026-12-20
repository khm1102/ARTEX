package server

import (
	"net/http"
	"path/filepath"

	"github.com/Autumn-27/artex/kimioauth"
)

// kimiTokens returns the server's single Kimi sign-in store, opened on first
// use under the data dir (0700, owner only; agent processes never read it).
// One stable pointer: agent.Config is compared with ==.
func (s *Server) kimiTokens() *kimioauth.Store {
	s.kimiOnce.Do(func() {
		st, err := kimioauth.Open(filepath.Join(s.dataDir, "kimi"), nil)
		if err != nil {
			// A store that cannot open signs nobody in; requests then fail with
			// "not signed in" instead of crashing the server.
			st = &kimioauth.Store{Dir: filepath.Join(s.dataDir, "kimi"), Client: &kimioauth.Client{}}
		}
		s.kimiStore = st
		s.kimiLogin.Store = st
	})
	return s.kimiStore
}

func (s *Server) kimiOAuthStatus(w http.ResponseWriter, r *http.Request) {
	st := s.kimiTokens()
	out := map[string]any{"signed_in": st.SignedIn()}
	if exp := st.Expiry(); !exp.IsZero() {
		out["expires_at"] = exp.Unix()
	}
	writeJSON(w, 200, out)
}

func (s *Server) kimiOAuthLoginStart(w http.ResponseWriter, r *http.Request) {
	s.kimiTokens()
	info, err := s.kimiLogin.Start(r.Context())
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) kimiOAuthLoginInfo(w http.ResponseWriter, r *http.Request) {
	s.kimiTokens()
	writeJSON(w, 200, s.kimiLogin.Info())
}

func (s *Server) kimiOAuthLoginCancel(w http.ResponseWriter, r *http.Request) {
	s.kimiTokens()
	s.kimiLogin.Cancel()
	writeJSON(w, 200, s.kimiLogin.Info())
}

func (s *Server) kimiOAuthLogout(w http.ResponseWriter, r *http.Request) {
	s.kimiTokens()
	if err := s.kimiLogin.Logout(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
