package cliproxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// codexUsageURL is replaced in tests.
var codexUsageURL = "https://chatgpt.com/backend-api/wham/usage"

const (
	codexEarlyResetInterval   = 10 * time.Minute
	codexEarlyResetTick       = time.Minute
	codexEarlyResetTimeout    = 20 * time.Second
	codexUsageMaxBodyBytes    = 1 << 20
	codexEarlyResetMaxBackoff = 2 * time.Hour
)

// codexEarlyResetPoller releases a Codex account from its usage-limit cooldown
// when OpenAI restores the allowance before the reset time of the 429. An account
// in cooldown gets no traffic, so no response header can report the reset.
type codexEarlyResetPoller struct {
	service *Service
	fetch   func(ctx context.Context, manager *coreauth.Manager, auth *coreauth.Auth) (codexUsageResult, error)

	mu      sync.Mutex
	next    map[string]time.Time
	backoff map[string]time.Duration
}

type codexUsageResult struct {
	status     int
	retryAfter time.Duration
	available  bool
}

func newCodexEarlyResetPoller(service *Service) *codexEarlyResetPoller {
	return &codexEarlyResetPoller{
		service: service,
		fetch:   fetchCodexUsage,
		next:    make(map[string]time.Time),
		backoff: make(map[string]time.Duration),
	}
}

func (p *codexEarlyResetPoller) run(ctx context.Context) {
	ticker := time.NewTicker(codexEarlyResetTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.tick(ctx, now)
		}
	}
}

func (p *codexEarlyResetPoller) tick(ctx context.Context, now time.Time) {
	if p.service == nil || p.service.coreManager == nil {
		return
	}
	manager := p.service.coreManager
	paused := make(map[string]struct{})
	for _, auth := range manager.List() {
		if ctx.Err() != nil {
			return
		}
		recoverAt, ok := codexQuotaCooldown(auth, now)
		if !ok {
			continue
		}
		paused[auth.ID] = struct{}{}
		if !p.due(auth.ID, now) {
			continue
		}
		result, errFetch := p.fetch(ctx, manager, auth)
		p.record(auth.ID, result, errFetch, now)
		if errFetch != nil || !result.available {
			continue
		}
		// A 429 that arrived during the poll is newer than the usage reading.
		current, found := manager.GetByID(auth.ID)
		if !found {
			continue
		}
		if currentRecoverAt, still := codexQuotaCooldown(current, now); !still || !currentRecoverAt.Equal(recoverAt) {
			continue
		}
		if _, _, errReset := manager.ResetQuota(ctx, auth.ID); errReset != nil {
			log.Warnf("codex early reset: account %s has usage again but its cooldown was not cleared: %v", auth.ID, errReset)
			continue
		}
		log.Infof("codex early reset: account %s has usage again, cooldown until %s cleared", auth.ID, recoverAt.UTC().Format(time.RFC3339))
	}
	p.retain(paused)
}

// codexQuotaCooldown returns the recovery time of an enabled Codex OAuth account
// that a usage limit keeps out of rotation.
func codexQuotaCooldown(auth *coreauth.Auth, now time.Time) (time.Time, bool) {
	if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled ||
		!strings.EqualFold(strings.TrimSpace(auth.Provider), "codex") || auth.AuthKind() == coreauth.AuthKindAPIKey {
		return time.Time{}, false
	}
	if !auth.Quota.Exceeded || auth.Quota.Reason != "credential_quota" || !auth.Quota.NextRecoverAt.After(now) {
		return time.Time{}, false
	}
	return auth.Quota.NextRecoverAt, true
}

// retain forgets poll state for accounts that are not in cooldown.
func (p *codexEarlyResetPoller) retain(paused map[string]struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for authID := range p.next {
		if _, ok := paused[authID]; !ok {
			delete(p.next, authID)
			delete(p.backoff, authID)
		}
	}
}

// due reports whether an account can be polled. The first poll waits one interval
// after the cooldown is first seen, so it never races the 429 that started it.
func (p *codexEarlyResetPoller) due(authID string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	next, ok := p.next[authID]
	if !ok {
		p.next[authID] = now.Add(codexEarlyResetInterval)
		return false
	}
	return !now.Before(next)
}

func (p *codexEarlyResetPoller) record(authID string, result codexUsageResult, err error, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		delete(p.backoff, authID)
		p.next[authID] = now.Add(codexEarlyResetInterval)
		return
	}
	wait := min(max(p.backoff[authID]*2, codexEarlyResetInterval), codexEarlyResetMaxBackoff)
	p.backoff[authID] = wait
	wait = max(wait, result.retryAfter)
	p.next[authID] = now.Add(wait)
	log.Warnf("codex early reset: account %s usage check failed (status %d), next check in %s: %v", authID, result.status, wait, err)
}

func fetchCodexUsage(ctx context.Context, manager *coreauth.Manager, auth *coreauth.Auth) (codexUsageResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, codexEarlyResetTimeout)
	defer cancel()
	// The endpoint needs the OAuth token. For a use_siwc account, only a known Codex
	// client User-Agent makes the executor send it instead of the nested token.
	headers := http.Header{"Accept": {"application/json"}, "User-Agent": {"codex_cli_rs"}}
	if accountID, ok := auth.Metadata["account_id"].(string); ok && strings.TrimSpace(accountID) != "" {
		headers.Set("Chatgpt-Account-Id", strings.TrimSpace(accountID))
	}
	req, errRequest := manager.NewHttpRequest(reqCtx, auth, http.MethodGet, codexUsageURL, nil, headers)
	if errRequest != nil {
		return codexUsageResult{}, errRequest
	}
	resp, errDo := manager.HttpRequest(reqCtx, auth, req)
	if errDo != nil {
		return codexUsageResult{}, errDo
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Debugf("codex early reset: close usage response: %v", errClose)
		}
	}()
	result := codexUsageResult{status: resp.StatusCode, retryAfter: parseRetryAfterSeconds(resp.Header.Get("Retry-After"))}
	body, errRead := io.ReadAll(io.LimitReader(resp.Body, codexUsageMaxBodyBytes))
	if errRead != nil {
		return result, errRead
	}
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("usage endpoint returned %d", resp.StatusCode)
	}
	result.available, errRead = codexUsageAvailable(body)
	return result, errRead
}

// codexUsageAvailable reports whether a usage response shows that the account can
// send requests: OpenAI allows it, no limit is reached and no window is full.
func codexUsageAvailable(body []byte) (bool, error) {
	type window struct {
		UsedPercent *float64 `json:"used_percent"`
	}
	var payload struct {
		RateLimit *struct {
			Allowed         *bool   `json:"allowed"`
			LimitReached    *bool   `json:"limit_reached"`
			PrimaryWindow   *window `json:"primary_window"`
			SecondaryWindow *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if errDecode := json.Unmarshal(body, &payload); errDecode != nil {
		return false, fmt.Errorf("decode usage response: %w", errDecode)
	}
	limit := payload.RateLimit
	if limit == nil || limit.Allowed == nil || limit.LimitReached == nil {
		return false, fmt.Errorf("usage response has no rate limit state")
	}
	if !*limit.Allowed || *limit.LimitReached {
		return false, nil
	}
	for _, w := range []*window{limit.PrimaryWindow, limit.SecondaryWindow} {
		if w != nil && w.UsedPercent != nil && *w.UsedPercent >= 100 {
			return false, nil
		}
	}
	return true, nil
}
