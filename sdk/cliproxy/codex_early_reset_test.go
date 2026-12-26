package cliproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	codexUsageFree = `{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":0,"limit_window_seconds":604800,"reset_after_seconds":604800,"reset_at":1798900800},"secondary_window":null}}`
	codexUsageFull = `{"plan_type":"pro","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":100,"limit_window_seconds":604800,"reset_after_seconds":3600,"reset_at":1798900800},"secondary_window":null}}`
)

func pausedCodexManager(t *testing.T, usage http.HandlerFunc, auth *coreauth.Auth) *coreauth.Manager {
	t.Helper()
	server := httptest.NewServer(usage)
	t.Cleanup(server.Close)
	previous := codexUsageURL
	codexUsageURL = server.URL
	t.Cleanup(func() { codexUsageURL = previous })

	manager := coreauth.NewManager(nil, nil, nil)
	manager.RegisterExecutor(executor.NewCodexExecutor(&config.Config{}))
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	reportCodexUsageLimit(manager, auth.ID, 5*24*time.Hour)
	return manager
}

func reportCodexUsageLimit(manager *coreauth.Manager, authID string, resetIn time.Duration) {
	manager.MarkResult(context.Background(), coreauth.Result{
		AuthID: authID, Provider: "codex", Model: "gpt-6-astra",
		Error:      &coreauth.Error{HTTPStatus: http.StatusTooManyRequests, Code: "usage_limit_reached", Message: "The usage limit has been reached"},
		RetryAfter: &resetIn, CredentialScope: true,
	})
}

func codexOAuth(id string) *coreauth.Auth {
	return &coreauth.Auth{ID: id, Provider: "codex", Status: coreauth.StatusActive, Metadata: map[string]any{"access_token": "fixture-token", "account_id": "fixture-account"}}
}

func codexPaused(t *testing.T, manager *coreauth.Manager, authID string) bool {
	t.Helper()
	auth, ok := manager.GetByID(authID)
	if !ok {
		t.Fatalf("account %s is gone", authID)
	}
	_, paused := codexQuotaCooldown(auth, time.Now())
	return paused
}

func TestCodexEarlyResetReturnsAnAccountToRotation(t *testing.T) {
	calls := 0
	body := codexUsageFull
	manager := pausedCodexManager(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Authorization"); got != "Bearer fixture-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("Chatgpt-Account-Id"); got != "fixture-account" {
			t.Errorf("Chatgpt-Account-Id = %q", got)
		}
		_, _ = w.Write([]byte(body))
	}, codexOAuth("early-reset"))
	p := newCodexEarlyResetPoller(&Service{coreManager: manager})
	ctx, now := context.Background(), time.Now()

	p.tick(ctx, now)
	p.tick(ctx, now.Add(9*time.Minute))
	if calls != 0 {
		t.Fatalf("usage read %d times within 10 minutes of the limit, want none", calls)
	}
	p.tick(ctx, now.Add(10*time.Minute))
	if calls != 1 || !codexPaused(t, manager, "early-reset") {
		t.Fatalf("calls = %d, paused = %v; want 1 read and an account still at its limit kept in cooldown", calls, codexPaused(t, manager, "early-reset"))
	}

	body = codexUsageFree
	p.tick(ctx, now.Add(19*time.Minute))
	p.tick(ctx, now.Add(20*time.Minute))
	auth, _ := manager.GetByID("early-reset")
	if calls != 2 || auth.Unavailable || auth.Quota.Exceeded || auth.Status != coreauth.StatusActive {
		t.Fatalf("calls = %d, account = unavailable %v, exceeded %v, status %s; want it active after the second read", calls, auth.Unavailable, auth.Quota.Exceeded, auth.Status)
	}
	for model, state := range auth.ModelStates {
		if state.Unavailable || state.Quota.Exceeded || state.NextRetryAfter.After(time.Now()) {
			t.Fatalf("model %s is still in cooldown: %+v", model, state)
		}
	}

	p.tick(ctx, now.Add(40*time.Minute))
	if calls != 2 {
		t.Fatalf("usage read %d times, want no reads for an account in rotation", calls)
	}
}

func TestCodexEarlyResetReadsASignInWithChatGPTAccountWithItsOAuthToken(t *testing.T) {
	auth := codexOAuth("siwc")
	auth.Metadata["use_siwc"] = true
	auth.Metadata["siwc"] = map[string]any{"access_token": "nested-token"}
	manager := pausedCodexManager(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer fixture-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(codexUsageFree))
	}, auth)
	p := newCodexEarlyResetPoller(&Service{coreManager: manager})
	now := time.Now()
	p.tick(context.Background(), now)
	p.tick(context.Background(), now.Add(10*time.Minute))
	if codexPaused(t, manager, "siwc") {
		t.Fatal("cooldown was kept although the account has usage again")
	}
}

func TestCodexEarlyResetKeepsTheCooldownWithoutProofOfUsage(t *testing.T) {
	for name, reply := range map[string]struct {
		status int
		body   string
	}{
		"not allowed":         {http.StatusOK, `{"rate_limit":{"allowed":false,"limit_reached":false,"primary_window":{"used_percent":60}}}`},
		"limit reached":       {http.StatusOK, `{"rate_limit":{"allowed":true,"limit_reached":true,"primary_window":{"used_percent":60}}}`},
		"full weekly window":  {http.StatusOK, `{"rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":3},"secondary_window":{"used_percent":100}}}`},
		"no rate limit state": {http.StatusOK, `{"plan_type":"pro","rate_limit":null}`},
		"not json":            {http.StatusOK, `<html></html>`},
		"server error":        {http.StatusBadGateway, codexUsageFree},
	} {
		t.Run(name, func(t *testing.T) {
			manager := pausedCodexManager(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(reply.status)
				_, _ = w.Write([]byte(reply.body))
			}, codexOAuth("kept"))
			p := newCodexEarlyResetPoller(&Service{coreManager: manager})
			now := time.Now()
			p.tick(context.Background(), now)
			p.tick(context.Background(), now.Add(10*time.Minute))
			if !codexPaused(t, manager, "kept") {
				t.Fatal("cooldown was cleared")
			}
		})
	}
}

func TestCodexEarlyResetKeepsALimitReportedDuringTheRead(t *testing.T) {
	var manager *coreauth.Manager
	manager = pausedCodexManager(t, func(w http.ResponseWriter, _ *http.Request) {
		reportCodexUsageLimit(manager, "raced", 6*24*time.Hour)
		_, _ = w.Write([]byte(codexUsageFree))
	}, codexOAuth("raced"))
	p := newCodexEarlyResetPoller(&Service{coreManager: manager})
	now := time.Now()
	p.tick(context.Background(), now)
	p.tick(context.Background(), now.Add(10*time.Minute))
	if !codexPaused(t, manager, "raced") {
		t.Fatal("a limit newer than the usage reading was cleared")
	}
}

func TestCodexEarlyResetWaitsLongerAfterFailedReads(t *testing.T) {
	calls := 0
	manager := pausedCodexManager(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 3 {
			w.Header().Set("Retry-After", "10800")
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}, codexOAuth("limited-reads"))
	p := newCodexEarlyResetPoller(&Service{coreManager: manager})
	now := time.Now()
	p.tick(context.Background(), now)
	for _, step := range []struct {
		at   time.Duration
		want int
	}{{10 * time.Minute, 1}, {19 * time.Minute, 1}, {20 * time.Minute, 2}, {39 * time.Minute, 2}, {40 * time.Minute, 3}, {219 * time.Minute, 3}, {220 * time.Minute, 4}} {
		p.tick(context.Background(), now.Add(step.at))
		if calls != step.want {
			t.Fatalf("after %s: %d reads, want %d", step.at, calls, step.want)
		}
	}
}

func TestCodexQuotaCooldownSelectsOnlyPausedOAuthAccounts(t *testing.T) {
	now := time.Now()
	limited := coreauth.QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: now.Add(time.Hour)}
	if _, ok := codexQuotaCooldown(&coreauth.Auth{Provider: "codex", Quota: limited}, now); !ok {
		t.Fatal("a Codex account at its usage limit should be read")
	}
	for name, auth := range map[string]*coreauth.Auth{
		"claude":         {Provider: "claude", Quota: limited},
		"api key":        {Provider: "codex", Attributes: map[string]string{"api_key": "fixture"}, Quota: limited},
		"disabled":       {Provider: "codex", Disabled: true, Quota: limited},
		"in rotation":    {Provider: "codex"},
		"other cooldown": {Provider: "codex", Quota: coreauth.QuotaState{Exceeded: true, Reason: "cloudflare challenge", NextRecoverAt: now.Add(time.Hour)}},
		"past reset":     {Provider: "codex", Quota: coreauth.QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: now.Add(-time.Minute)}},
	} {
		if _, ok := codexQuotaCooldown(auth, now); ok {
			t.Fatalf("%s account should not be read", name)
		}
	}
}
