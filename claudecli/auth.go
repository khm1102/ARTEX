package claudecli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AuthStatus is the UI-safe subset of `claude auth status --json`. The CLI also
// reports email, org id/name and user id; they are intentionally not decoded so
// they can never leak through this package.
type AuthStatus struct {
	LoggedIn         bool   `json:"logged_in"`
	AuthMethod       string `json:"auth_method,omitempty"`
	APIProvider      string `json:"api_provider,omitempty"`
	SubscriptionType string `json:"subscription_type,omitempty"`
	PlanTier         string `json:"plan_tier,omitempty"`
	LoginExpiresAt   string `json:"login_expires_at,omitempty"`
	// Installed is false when the claude binary could not be started at all.
	Installed bool   `json:"installed"`
	Error     string `json:"error,omitempty"`
}

type rawAuthStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	APIProvider      string `json:"apiProvider"`
	SubscriptionType string `json:"subscriptionType"`
	PlanTier         string `json:"planTier"`
	LoginExpiresAt   string `json:"loginExpiresAt"`
}

// Status runs `claude auth status --json` through r (same identity and
// environment as real calls, so it reports the login those calls will use).
func Status(ctx context.Context, r Runner) AuthStatus {
	if r == nil {
		return AuthStatus{Error: "no CLI runner configured"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out strings.Builder
	stderr, err := r.Run(ctx, []string{"auth", "status", "--json"}, "", func(line []byte) bool {
		out.Write(line)
		out.WriteByte('\n')
		return true
	})
	if err != nil && out.Len() == 0 {
		return AuthStatus{Error: oneLine(fmt.Sprintf("%v: %s", err, stderr), 200)}
	}
	var raw rawAuthStatus
	if jerr := json.Unmarshal([]byte(out.String()), &raw); jerr != nil {
		return AuthStatus{Installed: true, Error: "unexpected output from `claude auth status`"}
	}
	return AuthStatus{
		Installed: true, LoggedIn: raw.LoggedIn, AuthMethod: raw.AuthMethod, APIProvider: raw.APIProvider,
		SubscriptionType: raw.SubscriptionType, PlanTier: raw.PlanTier, LoginExpiresAt: raw.LoginExpiresAt,
	}
}
