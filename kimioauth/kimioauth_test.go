package kimioauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newServer(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{HTTP: srv.Client(), Host: srv.URL, DeviceID: "dev123"}
}

func TestDeviceFlowSendsClientIdentity(t *testing.T) {
	var polls atomic.Int32
	c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Msh-Platform") != "kimi_cli" || r.Header.Get("X-Msh-Device-Id") != "dev123" ||
			!strings.HasPrefix(r.Header.Get("User-Agent"), "KimiCLI/") {
			t.Errorf("missing client identity headers: %v", r.Header)
		}
		_ = r.ParseForm()
		if r.Form.Get("client_id") != ClientID {
			t.Errorf("client_id = %q", r.Form.Get("client_id"))
		}
		switch r.URL.Path {
		case "/api/oauth/device_authorization":
			_, _ = w.Write([]byte(`{"device_code":"dc","user_code":"AB-CD","verification_uri":"u","verification_uri_complete":"u?c=AB-CD","expires_in":1800,"interval":5}`))
		case "/api/oauth/token":
			if r.Form.Get("device_code") != "dc" || r.Form.Get("grant_type") != deviceGrant {
				t.Errorf("bad poll form: %v", r.Form)
			}
			if polls.Add(1) == 1 {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"A","refresh_token":"R","expires_in":3600,"scope":"s","token_type":"Bearer"}`))
		}
	})
	a, err := c.RequestDevice(context.Background())
	if err != nil || a.UserCode != "AB-CD" || a.VerificationURIComplete != "u?c=AB-CD" || a.Interval != 5*time.Second {
		t.Fatalf("device = %+v, %v", a, err)
	}
	if _, err := c.PollDevice(context.Background(), a); !errors.Is(err, ErrPending) {
		t.Fatalf("first poll err = %v, want pending", err)
	}
	tok, err := c.PollDevice(context.Background(), a)
	if err != nil || tok.AccessToken != "A" || tok.RefreshToken != "R" || time.Until(tok.ExpiresAt) < 50*time.Minute {
		t.Fatalf("token = %+v, %v", tok, err)
	}
}

func TestPollMapsExpiredAndRefreshUnauthorized(t *testing.T) {
	c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") == "refresh_token" {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"expired_token"}`))
	})
	if _, err := c.PollDevice(context.Background(), DeviceAuthorization{DeviceCode: "x"}); !errors.Is(err, ErrExpired) {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Refresh(context.Background(), "r"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
}

func TestStoreRefreshesNearExpiryAndPersists(t *testing.T) {
	var refreshes atomic.Int32
	c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != "R1" {
			t.Errorf("refresh token = %q", r.Form.Get("refresh_token"))
		}
		refreshes.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"A2","refresh_token":"R2","expires_in":3600,"scope":"s","token_type":"Bearer"}`))
	})
	dir := t.TempDir()
	s, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.DeviceID = s.Client.DeviceID
	s.Client = c
	if _, err := s.AccessToken(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("err = %v", err)
	}
	_ = s.Save(Token{AccessToken: "A1", RefreshToken: "R1", ExpiresAt: time.Now().Add(time.Minute)})
	got, err := s.AccessToken(context.Background())
	if err != nil || got != "A2" || refreshes.Load() != 1 {
		t.Fatalf("got %q err %v refreshes %d", got, err, refreshes.Load())
	}
	if _, err := s.AccessToken(context.Background()); err != nil || refreshes.Load() != 1 {
		t.Fatalf("fresh token refreshed again: %d", refreshes.Load())
	}
	fi, _ := os.Stat(s.path())
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v", fi.Mode().Perm())
	}
	s2, _ := Open(dir, nil)
	if !s2.SignedIn() {
		t.Fatal("token not persisted")
	}
	if err := s2.Clear(); err != nil || s2.SignedIn() {
		t.Fatal("clear failed")
	}
}

func TestTransportInjectsCredentialAndIdentity(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer A" || r.Header.Get("User-Agent") != UserAgent ||
			r.Header.Get("X-Msh-Platform") != "kimi_cli" || r.Header.Get("X-Stainless-Lang") != "" {
			t.Errorf("headers = %v", r.Header)
		}
	}))
	defer api.Close()
	s, _ := Open(t.TempDir(), nil)
	_ = s.Save(Token{AccessToken: "A", RefreshToken: "R", ExpiresAt: time.Now().Add(time.Hour)})
	req, _ := http.NewRequest("POST", api.URL, nil)
	req.Header.Set("Authorization", "Bearer sk-placeholder")
	req.Header.Set("X-Stainless-Lang", "go")
	resp, err := (&Transport{Store: s}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestLoginManagerCompletes(t *testing.T) {
	var polls atomic.Int32
	c := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/device_authorization" {
			_, _ = w.Write([]byte(`{"device_code":"dc","user_code":"U","verification_uri_complete":"v","expires_in":60,"interval":1}`))
			return
		}
		if polls.Add(1) < 2 {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"A","refresh_token":"R","expires_in":3600}`))
	})
	s, _ := Open(t.TempDir(), nil)
	s.Client = c
	m := &LoginManager{Store: s}
	st, err := m.Start(context.Background())
	if err != nil || st.Phase != "pending" || st.VerificationURL != "v" || st.UserCode != "U" {
		t.Fatalf("start = %+v, %v", st, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for m.Info().Phase == "pending" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if m.Info().Phase != "done" || !s.SignedIn() {
		t.Fatalf("info = %+v signedIn=%v", m.Info(), s.SignedIn())
	}
	if err := m.Logout(); err != nil || s.SignedIn() || m.Info().Phase != "idle" {
		t.Fatal("logout failed")
	}
}
