// Package kimioauth signs ARTEX in to a Kimi Code subscription with the same
// OAuth device flow (RFC 8628) the official kimi-cli uses, then serves model
// requests to the Kimi Code API with the resulting access token.
//
// The Kimi endpoints identify the calling client through X-Msh-* headers and a
// KimiCLI User-Agent; requests from a generic SDK are rejected. Requests built
// here therefore present themselves as kimi-cli. That identification is the
// operator's choice to enable (the "kimi-oauth" profile format) and is the
// risk of using a subscription outside the vendor's own client.
package kimioauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"
)

const (
	// ClientID is the public OAuth client id of kimi-cli's device flow.
	ClientID = "17e5f671-d194-4dfb-9706-5516cb48c098"
	// DefaultOAuthHost serves the device and token endpoints.
	DefaultOAuthHost = "https://auth.kimi.com"
	// BaseURL is the OpenAI-compatible Kimi Code API root.
	BaseURL = "https://api.kimi.com/coding/v1"
	// ClientVersion is the kimi-cli version this client reports.
	ClientVersion = "1.12.0"
	// UserAgent is what the Kimi Code API expects from a client.
	UserAgent = "KimiCLI/" + ClientVersion

	deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"
	maxBody     = 1 << 20
)

// OAuthHost returns the auth host, overridable for tests and mirrors.
func OAuthHost() string {
	if h := strings.TrimSpace(os.Getenv("KIMI_CODE_OAUTH_HOST")); h != "" {
		return strings.TrimRight(h, "/")
	}
	return DefaultOAuthHost
}

// Headers returns the kimi-cli client identification headers. deviceID is a
// stable per-installation id.
func Headers(deviceID string) http.Header {
	h := http.Header{}
	host, _ := os.Hostname()
	set := func(k, v string) { h.Set(k, asciiOnly(v)) }
	set("X-Msh-Platform", "kimi_cli")
	set("X-Msh-Version", ClientVersion)
	set("X-Msh-Device-Name", orDefault(host, "artex"))
	set("X-Msh-Device-Model", runtime.GOOS+" "+runtime.GOARCH)
	set("X-Msh-Os-Version", runtime.GOOS)
	set("X-Msh-Device-Id", deviceID)
	return h
}

func asciiOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// DeviceAuthorization is the device-code grant the user approves in a browser.
type DeviceAuthorization struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               time.Duration
	Interval                time.Duration
}

// Token is a stored OAuth credential.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Scope        string    `json:"scope,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
}

// Valid reports whether the token can be used or refreshed at all.
func (t Token) Valid() bool { return t.AccessToken != "" && t.RefreshToken != "" }

// Unauthorized is returned when the refresh token is rejected: the user must
// sign in again.
var ErrUnauthorized = errors.New("kimi sign-in expired; sign in again")

// ErrPending / ErrSlowDown / ErrExpired are the device-flow poll outcomes.
var (
	ErrPending  = errors.New("authorization pending")
	ErrSlowDown = errors.New("slow down")
	ErrExpired  = errors.New("device code expired")
)

// Client talks to the OAuth endpoints.
type Client struct {
	HTTP     *http.Client
	Host     string // "" = OAuthHost()
	DeviceID string
}

func (c *Client) host() string {
	if c.Host != "" {
		return strings.TrimRight(c.Host, "/")
	}
	return OAuthHost()
}

func (c *Client) post(ctx context.Context, path string, form url.Values) (int, map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.host()+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range Headers(c.DeviceID) {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", UserAgent)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	if data == nil {
		data = map[string]any{}
	}
	return resp.StatusCode, data, nil
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) float64 {
	f, _ := m[k].(float64)
	return f
}

// RequestDevice starts a device authorization.
func (c *Client) RequestDevice(ctx context.Context) (DeviceAuthorization, error) {
	status, d, err := c.post(ctx, "/api/oauth/device_authorization", url.Values{"client_id": {ClientID}})
	if err != nil {
		return DeviceAuthorization{}, err
	}
	if status != http.StatusOK || str(d, "device_code") == "" {
		return DeviceAuthorization{}, fmt.Errorf("kimi device authorization failed: status %d", status)
	}
	iv := time.Duration(num(d, "interval")) * time.Second
	if iv < time.Second {
		iv = 5 * time.Second
	}
	return DeviceAuthorization{
		DeviceCode:              str(d, "device_code"),
		UserCode:                str(d, "user_code"),
		VerificationURI:         str(d, "verification_uri"),
		VerificationURIComplete: str(d, "verification_uri_complete"),
		ExpiresIn:               time.Duration(num(d, "expires_in")) * time.Second,
		Interval:                iv,
	}, nil
}

func tokenFrom(d map[string]any, now time.Time) (Token, error) {
	t := Token{
		AccessToken:  str(d, "access_token"),
		RefreshToken: str(d, "refresh_token"),
		Scope:        str(d, "scope"),
		TokenType:    str(d, "token_type"),
		ExpiresAt:    now.Add(time.Duration(num(d, "expires_in")) * time.Second),
	}
	if !t.Valid() {
		return Token{}, errors.New("kimi token response is missing fields")
	}
	return t, nil
}

// PollDevice exchanges the device code once. It returns ErrPending while the
// user has not approved, ErrSlowDown to back off, ErrExpired when the code died.
func (c *Client) PollDevice(ctx context.Context, a DeviceAuthorization) (Token, error) {
	status, d, err := c.post(ctx, "/api/oauth/token", url.Values{
		"client_id": {ClientID}, "device_code": {a.DeviceCode}, "grant_type": {deviceGrant},
	})
	if err != nil {
		return Token{}, err
	}
	if status == http.StatusOK && str(d, "access_token") != "" {
		return tokenFrom(d, time.Now())
	}
	if status >= 500 {
		return Token{}, fmt.Errorf("kimi token endpoint: status %d", status)
	}
	switch str(d, "error") {
	case "authorization_pending":
		return Token{}, ErrPending
	case "slow_down":
		return Token{}, ErrSlowDown
	case "expired_token":
		return Token{}, ErrExpired
	}
	return Token{}, fmt.Errorf("kimi sign-in refused: %s", orDefault(str(d, "error"), fmt.Sprintf("status %d", status)))
}

// Refresh exchanges a refresh token for a new access token.
func (c *Client) Refresh(ctx context.Context, refresh string) (Token, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return Token{}, ctx.Err()
			case <-time.After(time.Duration(1<<attempt) * 500 * time.Millisecond):
			}
		}
		status, d, err := c.post(ctx, "/api/oauth/token", url.Values{
			"client_id": {ClientID}, "grant_type": {"refresh_token"}, "refresh_token": {refresh},
		})
		switch {
		case err != nil:
			last = err
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return Token{}, ErrUnauthorized
		case status == http.StatusOK:
			return tokenFrom(d, time.Now())
		case status == 429 || status >= 500:
			last = fmt.Errorf("kimi token refresh: status %d", status)
		default:
			return Token{}, fmt.Errorf("kimi token refresh: status %d", status)
		}
	}
	return Token{}, last
}
