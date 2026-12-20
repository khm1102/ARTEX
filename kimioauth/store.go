package kimioauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// refreshAhead is how long before expiry a token is renewed.
const refreshAhead = 5 * time.Minute

// Store persists the credential under dir (0600) and renews it on demand. One
// Store serves the whole server; it is safe for concurrent use.
type Store struct {
	Dir    string
	Client *Client // device id is filled in by Open

	mu  sync.Mutex
	tok Token
	ok  bool
}

// Open prepares a Store rooted at dir, creating it and a stable device id.
func Open(dir string, hc *http.Client) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	id, err := deviceID(filepath.Join(dir, "device_id"))
	if err != nil {
		return nil, err
	}
	return &Store{Dir: dir, Client: &Client{HTTP: hc, DeviceID: id}}, nil
}

func deviceID(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		return string(b), nil
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	id := hex.EncodeToString(buf)
	return id, os.WriteFile(path, []byte(id), 0o600)
}

func (s *Store) path() string { return filepath.Join(s.Dir, "kimi_oauth.json") }

func (s *Store) loadLocked() {
	if s.ok {
		return
	}
	b, err := os.ReadFile(s.path())
	if err != nil {
		return
	}
	var t Token
	if json.Unmarshal(b, &t) == nil && t.Valid() {
		s.tok, s.ok = t, true
	}
}

// Save stores a freshly obtained token.
func (s *Store) Save(t Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(t)
}

func (s *Store) saveLocked(t Token) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path()); err != nil {
		return err
	}
	s.tok, s.ok = t, true
	return nil
}

// Clear signs out.
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tok, s.ok = Token{}, false
	if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SignedIn reports whether a credential is on file (it may still need a refresh).
func (s *Store) SignedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.ok
}

// AccessToken returns a usable access token, refreshing it when near expiry.
func (s *Store) AccessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if !s.ok {
		return "", ErrNotSignedIn
	}
	if time.Until(s.tok.ExpiresAt) > refreshAhead {
		return s.tok.AccessToken, nil
	}
	nt, err := s.Client.Refresh(ctx, s.tok.RefreshToken)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) {
			s.tok, s.ok = Token{}, false
			_ = os.Remove(s.path())
		}
		if time.Now().Before(s.tok.ExpiresAt) && s.ok {
			return s.tok.AccessToken, nil // refresh hiccup, current token still good
		}
		return "", err
	}
	if err := s.saveLocked(nt); err != nil {
		return "", err
	}
	return nt.AccessToken, nil
}

// ErrNotSignedIn means no Kimi credential is stored.
var ErrNotSignedIn = errors.New("kimi is not signed in; sign in from the LLM settings")

// Expiry returns when the stored access token expires (zero when signed out).
func (s *Store) Expiry() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.tok.ExpiresAt
}

// Transport adds the credential and the client identification to every request
// that reaches the Kimi Code API.
type Transport struct {
	Base  http.RoundTripper
	Store *Store
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := t.Store.AccessToken(req.Context())
	if err != nil {
		return nil, err
	}
	r := req.Clone(req.Context())
	for k := range r.Header {
		// The OpenAI SDK's own fingerprint and key are replaced, not merged.
		if len(k) > 11 && k[:11] == "X-Stainless" {
			delete(r.Header, k)
		}
	}
	for k, v := range Headers(t.Store.Client.DeviceID) {
		r.Header[k] = v
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("User-Agent", UserAgent)
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(r)
}

// ListModels asks the Kimi Code API which model ids the subscription can use.
func (s *Store) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Transport: &Transport{Store: s}, Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kimi models: status %d", resp.StatusCode)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}
