package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/kimioauth"
)

// captureTripper stands in for the network: it records the request the Kimi
// transport produced and answers with a minimal Chat Completions stream.
type captureTripper struct {
	mu  sync.Mutex
	req *http.Request
}

func (c *captureTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	c.req = r
	c.mu.Unlock()
	body := "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"OK\"}}]}\n\n" +
		"data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestConfigFromKimiOAuth(t *testing.T) {
	c := ConfigFrom("kimi-oauth", "", "https://evil.invalid", "sk-leak", "")
	if c.Format != FormatKimiOAuth || c.Provider() != "kimi-oauth" {
		t.Fatalf("format = %q provider = %q", c.Format, c.Provider())
	}
	if c.BaseURL != kimioauth.BaseURL || c.APIKey != "" || c.Model == "" || c.NeedsAPIKey() {
		t.Fatalf("unexpected config: %+v", c)
	}
	if _, err := c.NewProvider(); err == nil {
		t.Fatal("expected an error without a sign-in store")
	}
}

func TestKimiOAuthRequestCarriesTokenAndIdentity(t *testing.T) {
	st, err := kimioauth.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(kimioauth.Token{AccessToken: "ACCESS", RefreshToken: "R", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	tr := &captureTripper{}
	c := ConfigFrom("kimi-oauth", "kimi-for-coding", "", "", "")
	c.KimiTokens, c.HTTPTransport = st, tr
	if _, _, err := TestConnection(context.Background(), c); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	r := tr.req
	if r == nil {
		t.Fatal("no request reached the network")
	}
	if r.URL.Host != "api.kimi.com" || !strings.HasPrefix(r.URL.Path, "/coding/v1/") {
		t.Errorf("url = %s", r.URL)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer ACCESS" {
		t.Errorf("Authorization = %q", got)
	}
	if r.Header.Get("User-Agent") != kimioauth.UserAgent || r.Header.Get("X-Msh-Platform") != "kimi_cli" {
		t.Errorf("identity headers missing: %v", r.Header)
	}
	a, b := c, c
	if a != b {
		t.Fatal("Config should stay comparable")
	}
}

func TestKimiOAuthSignedOutFailsBeforeNetwork(t *testing.T) {
	st, _ := kimioauth.Open(t.TempDir(), nil)
	tr := &captureTripper{}
	c := ConfigFrom("kimi-oauth", "", "", "", "")
	c.KimiTokens, c.HTTPTransport = st, tr
	if _, _, err := TestConnection(context.Background(), c); err == nil {
		t.Fatal("expected an error when signed out")
	}
	if tr.req != nil {
		t.Fatal("a signed-out profile must not send a request")
	}
}
