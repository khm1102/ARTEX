package kimioauth

import (
	"context"
	"errors"
	"sync"
	"time"
)

// LoginState is the UI-safe view of a sign-in attempt.
type LoginState struct {
	Phase           string `json:"phase"` // idle | pending | done | error
	VerificationURL string `json:"verification_url,omitempty"`
	UserCode        string `json:"user_code,omitempty"`
	ExpiresAt       int64  `json:"expires_at,omitempty"` // unix seconds
	Error           string `json:"error,omitempty"`
}

// LoginManager runs one device-flow sign-in at a time in the background.
type LoginManager struct {
	Store *Store

	mu     sync.Mutex
	st     LoginState
	cancel context.CancelFunc
}

// Info returns the current sign-in state.
func (m *LoginManager) Info() LoginState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.Phase == "" {
		return LoginState{Phase: "idle"}
	}
	return m.st
}

func (m *LoginManager) set(s LoginState) {
	m.mu.Lock()
	m.st = s
	m.mu.Unlock()
}

// Start begins a sign-in (replacing any pending one) and returns the URL the
// user must open. Polling continues in the background until approval, expiry
// or Cancel.
func (m *LoginManager) Start(parent context.Context) (LoginState, error) {
	if m.Store == nil {
		return LoginState{}, errors.New("kimi sign-in is not available")
	}
	m.Cancel()
	auth, err := m.Store.Client.RequestDevice(parent)
	if err != nil {
		return LoginState{}, err
	}
	// The sign-in outlives the HTTP request that started it.
	ctx, cancel := context.WithTimeout(context.Background(), auth.ExpiresIn+time.Minute)
	st := LoginState{Phase: "pending", VerificationURL: auth.VerificationURIComplete, UserCode: auth.UserCode,
		ExpiresAt: time.Now().Add(auth.ExpiresIn).Unix()}
	m.mu.Lock()
	m.cancel = cancel
	m.st = st
	m.mu.Unlock()
	go m.poll(ctx, cancel, auth)
	return st, nil
}

func (m *LoginManager) poll(ctx context.Context, cancel context.CancelFunc, a DeviceAuthorization) {
	defer cancel()
	wait := a.Interval
	for {
		select {
		case <-ctx.Done():
			m.finish(ctx, LoginState{Phase: "error", Error: "sign-in timed out"})
			return
		case <-time.After(wait):
		}
		tok, err := m.Store.Client.PollDevice(ctx, a)
		switch {
		case err == nil:
			if serr := m.Store.Save(tok); serr != nil {
				m.finish(ctx, LoginState{Phase: "error", Error: serr.Error()})
				return
			}
			m.finish(ctx, LoginState{Phase: "done"})
			return
		case errors.Is(err, ErrPending):
		case errors.Is(err, ErrSlowDown):
			wait += 5 * time.Second
		case errors.Is(err, ErrExpired):
			m.finish(ctx, LoginState{Phase: "error", Error: "the sign-in code expired; start again"})
			return
		default:
			m.finish(ctx, LoginState{Phase: "error", Error: err.Error()})
			return
		}
	}
}

// finish records the outcome unless the attempt was cancelled or replaced.
func (m *LoginManager) finish(ctx context.Context, s LoginState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if errors.Is(context.Cause(ctx), context.Canceled) {
		return
	}
	m.st = s
}

// Cancel abandons a pending sign-in.
func (m *LoginManager) Cancel() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	if m.st.Phase == "pending" {
		m.st = LoginState{Phase: "idle"}
	}
	m.mu.Unlock()
}

// Logout cancels any attempt and deletes the stored credential.
func (m *LoginManager) Logout() error {
	m.Cancel()
	m.set(LoginState{Phase: "idle"})
	return m.Store.Clear()
}
