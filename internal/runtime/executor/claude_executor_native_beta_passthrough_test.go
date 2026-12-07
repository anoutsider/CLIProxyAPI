package executor

import (
	"net/http"
	"strings"
	"testing"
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
