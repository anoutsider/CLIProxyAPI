package executor

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

// Beta lists Claude Code 2.1.319 sent through T3 on 2026-11-07, captured with
// request-log. A confirmed native client's own betas reach upstream in the same
// order, including effort on Haiku and on helper requests.
func TestApplyClaudeHeaders_ConfirmedClientBetasForwardedUnchanged(t *testing.T) {
	for _, tt := range []struct {
		name   string
		betas  string
		body   string
		helper bool
	}{
		{
			name:   "haiku helper",
			betas:  "oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,effort-2025-11-24,structured-outputs-2025-12-15",
			body:   `{"model":"claude-haiku-5-5","output_config":{"format":{"type":"json_schema"}}}`,
			helper: true,
		},
		{
			name:  "haiku main",
			betas: "oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,claude-code-20250219,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-haiku-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"medium"}}`,
		},
		{
			name:   "opus helper",
			betas:  "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,effort-2025-11-24,structured-outputs-2025-12-15",
			body:   `{"model":"claude-opus-5-5","output_config":{"format":{"type":"json_schema"}}}`,
			helper: true,
		},
		{
			name:  "opus main",
			betas: "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-opus-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`,
		},
		{
			name:  "opus main thread continuation",
			betas: "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-opus-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"low"},"thread":{"type":"continue","previous_message_id":"msg_01"}}`,
		},
		{
			name:  "opus thinking disabled with display updates",
			betas: "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,thinking-display-updates-2026-08-18,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-opus-5-5","thinking":{"type":"disabled"}}`,
		},
		{
			name:  "haiku main with server-side fallback",
			betas: "oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,claude-code-20250219,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24,server-side-fallback-2026-06-01,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-haiku-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"medium"}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			incoming := http.Header{}
			incoming.Set("Anthropic-Beta", tt.betas)
			req := newClaudeHeaderTestRequest(t, nil)
			if err := applyClaudeHeadersWithNativeProfile(req, claudeOAuthAuthForBetaPolicy(), claudeRaceProbeOAuthKey, true, nil,
				[]byte(tt.body), nil, incoming, true, tt.helper); err != nil {
				t.Fatalf("applyClaudeHeadersWithNativeProfile() error = %v", err)
			}
			assertCallerBetasKept(t, req.Header.Get("Anthropic-Beta"), tt.betas)
		})
	}
}

// Regression guard, true before and after #2824: a confirmed client that omits a
// beta its request needs still gets it added, and a gated beta the proxy would
// add itself stays gated.
func TestApplyClaudeHeaders_ConfirmedClientStillGetsProxyBetasGated(t *testing.T) {
	incoming := http.Header{}
	incoming.Set("Anthropic-Beta", claudeCodeBeta+",interleaved-thinking-2025-05-14")
	req := newClaudeHeaderTestRequest(t, nil)
	if err := applyClaudeHeaders(req, claudeOAuthAuthForBetaPolicy(), claudeRaceProbeOAuthKey, false, nil,
		[]byte(`{"model":"claude-haiku-5-5","tools":[{"type":"advisor_20260301","name":"advisor"}]}`), nil, incoming, true); err != nil {
		t.Fatalf("applyClaudeHeaders() error = %v", err)
	}
	got := req.Header.Get("Anthropic-Beta")
	for _, want := range []string{claudeOAuthBeta, claudeAdvisorToolBeta} {
		if !strings.Contains(got, want) {
			t.Fatalf("Anthropic-Beta = %q, want proxy-added %s", got, want)
		}
	}
	if strings.Contains(got, claudeEffortBeta) {
		t.Fatalf("Anthropic-Beta = %q, want no effort beta the caller did not send", got)
	}
}

// A confirmed native client keeps its own betas on requests where the proxy
// gates the same beta off for its own credential: effort on a model or probe
// without effort support, and fallback, display-updates and extended-cache-ttl
// on a quota probe.
func TestApplyClaudeHeaders_ConfirmedClientBetasSurviveProxyGating(t *testing.T) {
	for _, tt := range []struct {
		name  string
		betas string
		body  string
	}{
		{
			name:  "haiku 4.5 main with effort",
			betas: "oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,claude-code-20250219,per-turn-control-2026-07-01,advisor-tool-2026-03-01,effort-2025-11-24,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-haiku-4-5","thinking":{"type":"adaptive"}}`,
		},
		{
			name:  "opus quota probe",
			betas: "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,effort-2025-11-24,server-side-fallback-2026-06-01,thinking-display-updates-2026-08-18,extended-cache-ttl-2025-04-11",
			body:  `{"model":"claude-opus-5-5","max_tokens":1}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			incoming := http.Header{}
			incoming.Set("Anthropic-Beta", tt.betas)
			req := newClaudeHeaderTestRequest(t, nil)
			if err := applyClaudeHeadersWithNativeProfile(req, claudeOAuthAuthForBetaPolicy(), claudeRaceProbeOAuthKey, true, nil,
				[]byte(tt.body), nil, incoming, true, false); err != nil {
				t.Fatalf("applyClaudeHeadersWithNativeProfile() error = %v", err)
			}
			assertCallerBetasKept(t, req.Header.Get("Anthropic-Beta"), tt.betas)
		})
	}
}

// assertCallerBetasKept fails unless every caller beta is in got, in the caller's
// order. The only other betas allowed are the proxy's own credential betas and the
// first-party betas Claude Code drops when ANTHROPIC_BASE_URL is not
// api.anthropic.com, which the proxy restores.
func assertCallerBetasKept(t *testing.T, got, caller string) {
	t.Helper()
	added := func(beta string) bool {
		return claudePassthroughFirstPartyBetas[beta] || beta == claudeOAuthBeta || beta == claudeExtendedCacheTTLBeta
	}
	gotParts := strings.Split(got, ",")
	next := 0
	for _, beta := range strings.Split(caller, ",") {
		for next < len(gotParts) && gotParts[next] != beta {
			if !added(gotParts[next]) {
				t.Fatalf("Anthropic-Beta = %q, want the caller's list %q in order with only proxy or restored first-party betas added; %q is neither", got, caller, gotParts[next])
			}
			next++
		}
		if next == len(gotParts) {
			t.Fatalf("Anthropic-Beta = %q, want the caller's beta %q kept in the caller's order %q", got, beta, caller)
		}
		next++
	}
	for _, beta := range gotParts[next:] {
		if !added(beta) {
			t.Fatalf("Anthropic-Beta = %q, want only proxy or restored first-party betas after the caller's list; %q is not one", got, beta)
		}
	}
}

// The live hub runs with disable-claude-cloak-mode: true and native-entrypoints:
// ["t3-code"], which turns off the first-party additions. Claude Code 2.1.334 as
// T3 sends it must then reach upstream with its own beta list unchanged (plus the
// proxy's extended-cache-ttl on a request that lacks it) and without the
// first-party request headers.
func TestApplyClaudeHeaders_LiveConfigKeepsCallerBetasExactly(t *testing.T) {
	const main334 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,advanced-tool-use-2025-11-20,effort-2025-11-24,dangerous-tool-use-2026-09-03,afk-mode-2026-01-31,extended-cache-ttl-2025-04-11"
	const small334 = "claude-code-20250219,oauth-2025-04-20,interleaved-thinking-2025-05-14,context-management-2025-06-27,per-turn-control-2026-07-01,mid-conversation-tool-changes-2026-07-01,inline-tools-2026-09-15,advisor-tool-2026-03-01,thinking-token-count-2026-05-13,effort-2025-11-24,structured-outputs-2025-12-15"
	const threads = ",message-threads-2026-08-01"
	cfg := &config.Config{}
	cfg.DisableClaudeCloakMode = true
	cfg.ClaudeHeaderDefaults.NativeEntrypoints = []string{"t3-code"}
	for _, tt := range []struct {
		name, betas, body, path, want, agentID string
	}{
		{name: "opus main with tools", betas: main334, body: `{"model":"claude-opus-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"tools":[{"name":"Bash"}]}`, want: main334},
		{name: "haiku main with tools", betas: main334, body: `{"model":"claude-haiku-5-5","thinking":{"type":"adaptive"},"output_config":{"effort":"high"},"tools":[{"name":"Bash"}]}`, want: main334},
		{name: "haiku 4.5 main without effort support", betas: main334, body: `{"model":"claude-haiku-4-5","tools":[{"name":"Bash"}]}`, want: main334},
		{name: "advisor tool in body", betas: main334, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"},{"type":"advisor_20260301","name":"advisor"}]}`, want: main334},
		{name: "thinking disabled", betas: main334, body: `{"model":"claude-opus-5-5","thinking":{"type":"disabled"},"tools":[{"name":"Bash"}]}`, want: main334},
		{name: "small request without tools", betas: small334, body: `{"model":"claude-haiku-5-5","thinking":{"type":"disabled"},"output_config":{"effort":"low","format":{"type":"json_schema"}}}`, want: small334 + ",extended-cache-ttl-2025-04-11"},
		{name: "quota probe", betas: small334, body: `{"model":"claude-opus-5-5","max_tokens":1,"messages":[{"role":"user","content":"quota"}]}`, want: small334},
		{name: "quota probe with main list", betas: main334, body: `{"model":"claude-opus-5-5","max_tokens":1,"messages":[{"role":"user","content":"quota"}]}`, want: main334},
		{name: "subagent", betas: main334, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"}]}`, agentID: "a1b2c3", want: main334},
		{name: "subagent without ttl beta", betas: small334, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"}]}`, agentID: "a1b2c3", want: small334},
		{name: "count_tokens", betas: main334, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"}]}`, path: "/v1/messages/count_tokens", want: main334},
		{name: "new thread", betas: main334 + threads, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"},{"type":"advisor_20260301","name":"advisor"}],"thread":{"type":"new"}}`, want: main334 + threads},
		{name: "continued thread", betas: main334 + threads, body: `{"model":"claude-opus-5-5","tools":[{"name":"Bash"},{"type":"advisor_20260301","name":"advisor"}],"thread":{"type":"continue","previous_message_id":"msg_01"}}`, want: main334 + threads},
		{name: "continued thread on haiku 4.5 with thinking disabled", betas: main334 + threads, body: `{"model":"claude-haiku-4-5","thinking":{"type":"disabled"},"thread":{"type":"continue","previous_message_id":"msg_01"}}`, want: main334 + threads},
	} {
		t.Run(tt.name, func(t *testing.T) {
			incoming := http.Header{}
			incoming.Set("Anthropic-Beta", tt.betas)
			incoming.Set("User-Agent", "claude-cli/2.1.334 (external, t3-code, agent-sdk/0.3.321)")
			if tt.agentID != "" {
				incoming.Set("X-Claude-Code-Agent-Id", tt.agentID)
			}
			req := newClaudeHeaderTestRequest(t, nil)
			if tt.path != "" {
				req = httptest.NewRequest(http.MethodPost, "https://api.anthropic.com"+tt.path, nil).WithContext(req.Context())
			}
			if err := applyClaudeHeadersWithNativeProfile(req, claudeOAuthAuthForBetaPolicy(), claudeRaceProbeOAuthKey, true, nil,
				[]byte(tt.body), cfg, incoming, true, false); err != nil {
				t.Fatalf("applyClaudeHeadersWithNativeProfile() error = %v", err)
			}
			if got := req.Header.Get("Anthropic-Beta"); got != tt.want {
				t.Fatalf("Anthropic-Beta\n got %q\nwant %q", got, tt.want)
			}
			for _, name := range []string{"X-Claude-Code-Request-Class", "X-Claude-Code-Prompt-Id", "X-Claude-Code-Sandy-Plover"} {
				if got := req.Header.Get(name); got != "" {
					t.Fatalf("%s = %q, want it absent with disable-claude-cloak-mode: true", name, got)
				}
			}
		})
	}
}
