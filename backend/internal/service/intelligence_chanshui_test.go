package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChanshuiAuditClientSubmit(t *testing.T) {
	var received map[string]any
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		require.NoError(t, json.NewDecoder(r.Body).Decode(&received))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprint(w, `{"id":"audit-1","poll_url":"/api/v1/audits/audit-1","status":"queued","expires_at":1999999999,"sections":["iq","fingerprint"]}`)
	}))
	defer srv.Close()

	client := &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	resp, err := client.Submit(context.Background(), chanshuiSubmitRequest{
		BaseURL:  "https://sub2api.example",
		APIKey:   "sk-intel-key",
		Model:    "gpt-6.3-astra",
		Protocol: "chat",
		Sections: []string{"iq", "fingerprint"},
		Timeout:  360,
	})
	require.NoError(t, err)
	require.Equal(t, "audit-1", resp.ID)
	require.Equal(t, "queued", resp.Status)
	require.Equal(t, int64(1999999999), resp.ExpiresAt)
	require.Equal(t, http.MethodPost, method)
	require.Equal(t, "/api/v1/audits", path)
	require.Equal(t, "https://sub2api.example", received["base_url"])
	require.Equal(t, "sk-intel-key", received["api_key"])
	require.Equal(t, "gpt-6.3-astra", received["model"])
	require.Equal(t, "chat", received["protocol"])
	require.Equal(t, float64(360), received["timeout"])
	require.Equal(t, []any{"iq", "fingerprint"}, received["sections"])
}

func TestChanshuiAuditClientSubmitRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"error":"too many audits"}`)
	}))
	defer srv.Close()
	client := &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	_, err := client.Submit(context.Background(), chanshuiSubmitRequest{BaseURL: "https://x.example", APIKey: "k", Model: "m"})
	require.Error(t, err)
	var httpErr *chanshuiHTTPError
	require.ErrorAs(t, err, &httpErr)
	require.Equal(t, http.StatusTooManyRequests, httpErr.Status)
	require.Equal(t, 75*time.Second, httpErr.RetryAfter)
	require.Contains(t, httpErr.Error(), "too many audits")
}

func TestChanshuiAuditClientPoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v1/audits/audit-2", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{
			"id":"audit-2",
			"status":"done",
			"verdict":{
				"scoring_version":"2026-12-13-v11-channel-split",
				"iq":{"score":92,"complete":true,"paper_max":68},
				"fingerprint":{"top_model":"claude-opus-4-6","top_prob":0.99,"confidence_reached":true,"low_confidence":false},
				"total":{"score":88,"mode":"channel"},
				"integrity":{"score":95,"coverage":100}
			},
			"probes":[
				{"id":"iq","name":"IQ","status":"done","ms":1200},
				{"id":"fingerprint","name":"模型指纹","status":"done","ms":1400}
			]
		}`)
	}))
	defer srv.Close()
	client := &chanshuiAuditClient{baseURL: srv.URL, client: srv.Client()}
	report, err := client.Poll(context.Background(), srv.URL, "audit-2")
	require.NoError(t, err)
	require.Equal(t, "audit-2", report.ID)
	require.Equal(t, "done", report.Status)
	require.Len(t, report.Probes, 2)
	require.Equal(t, "iq", report.Probes[0].ID)
	require.Equal(t, int64(1200), report.Probes[0].Ms)
}

func TestChanshuiAuditClientPollRejectsUnsafeID(t *testing.T) {
	client := &chanshuiAuditClient{baseURL: "https://chanshui.example"}
	_, err := client.Poll(context.Background(), "https://chanshui.example", "../other")
	require.Error(t, err)
}

func TestBuildIntelligenceAuditResultDecisions(t *testing.T) {
	target := &IntelligenceProbeTarget{ID: 7, GroupID: 3, Model: "claude-opus-4.6"}
	report := func(verdict map[string]any, probes []IntelligenceAuditProbe) *chanshuiAuditReport {
		return &chanshuiAuditReport{ID: "audit-x", Status: "done", Verdict: verdict, Probes: probes}
	}
	goodVerdict := func() map[string]any {
		return map[string]any{
			"scoring_version": "v11",
			"iq":              map[string]any{"score": float64(90), "complete": true},
			"fingerprint": map[string]any{
				"top_model": "claude-opus-4-6", "top_prob": 0.99, "confidence_reached": true, "low_confidence": false,
			},
			"total":     map[string]any{"score": float64(88)},
			"integrity": map[string]any{"score": float64(95), "coverage": 100.0},
		}
	}
	probes := []IntelligenceAuditProbe{{ID: "iq", Status: "done"}, {ID: "fingerprint", Status: "done"}}

	t.Run("normal with baseline", func(t *testing.T) {
		baseline := 95.0
		result := buildIntelligenceAuditResult(target, report(goodVerdict(), probes), &baseline)
		require.Equal(t, IntelligenceFingerprintMatch, result.FingerprintState)
		require.Equal(t, IntelligenceDecisionNormal, result.DecisionStatus)
		require.NotNil(t, result.IQScore)
		require.Equal(t, 90, *result.IQScore)
		require.True(t, result.IQComplete)
		require.NotNil(t, result.TotalScore)
		require.Equal(t, 88, *result.TotalScore)
		require.NotNil(t, result.IntegrityScore)
		require.Equal(t, 95, *result.IntegrityScore)
		require.Equal(t, "v11", result.ScoringVersion)
		require.Len(t, result.Probes, 2)
	})

	t.Run("observing without baseline", func(t *testing.T) {
		result := buildIntelligenceAuditResult(target, report(goodVerdict(), probes), nil)
		require.Equal(t, IntelligenceDecisionObserving, result.DecisionStatus)
	})

	t.Run("degraded when iq drops ten points", func(t *testing.T) {
		v := goodVerdict()
		v["iq"] = map[string]any{"score": float64(79), "complete": true}
		baseline := 90.0
		result := buildIntelligenceAuditResult(target, report(v, probes), &baseline)
		require.Equal(t, IntelligenceDecisionDegraded, result.DecisionStatus)
	})

	t.Run("watered on fingerprint mismatch", func(t *testing.T) {
		v := goodVerdict()
		v["fingerprint"] = map[string]any{"top_model": "gpt-6.3-astra", "top_prob": 0.99, "confidence_reached": true}
		baseline := 90.0
		result := buildIntelligenceAuditResult(target, report(v, probes), &baseline)
		require.Equal(t, IntelligenceFingerprintMismatch, result.FingerprintState)
		require.Equal(t, IntelligenceDecisionWatered, result.DecisionStatus)
	})

	t.Run("low confidence fingerprint is inconclusive not mismatch", func(t *testing.T) {
		v := goodVerdict()
		v["fingerprint"] = map[string]any{"top_model": "gpt-6.3-astra", "top_prob": 0.4, "confidence_reached": false, "low_confidence": true}
		result := buildIntelligenceAuditResult(target, report(v, probes), nil)
		require.Equal(t, IntelligenceFingerprintInconclusive, result.FingerprintState)
		require.NotEqual(t, IntelligenceDecisionWatered, result.DecisionStatus)
	})

	t.Run("failed fingerprint probe is inconclusive", func(t *testing.T) {
		v := goodVerdict()
		v["fingerprint"] = map[string]any{"top_model": "gpt-6.3-astra", "top_prob": 0.99, "confidence_reached": true}
		result := buildIntelligenceAuditResult(target, report(v, []IntelligenceAuditProbe{{ID: "fingerprint", Status: "error"}}), nil)
		require.Equal(t, IntelligenceFingerprintInconclusive, result.FingerprintState)
	})

	t.Run("incomplete iq", func(t *testing.T) {
		v := goodVerdict()
		v["iq"] = map[string]any{"score": float64(50), "complete": false}
		baseline := 90.0
		result := buildIntelligenceAuditResult(target, report(v, probes), &baseline)
		require.Equal(t, IntelligenceDecisionIncomplete, result.DecisionStatus)
	})

	t.Run("missing verdict", func(t *testing.T) {
		result := buildIntelligenceAuditResult(target, &chanshuiAuditReport{ID: "audit-empty", Status: "partial"}, nil)
		require.Equal(t, IntelligenceDecisionIncomplete, result.DecisionStatus)
		require.Equal(t, IntelligenceFingerprintUnknown, result.FingerprintState)
	})
}

func TestChanshuiErrorParsesNestedErrorMessage(t *testing.T) {
	err := chanshuiErrorFromResponse(http.StatusTooManyRequests, "", []byte(`{"error":{"message":"公共检测每分钟 1 次","type":"rate_limit"}}`))
	var httpErr *chanshuiHTTPError
	require.ErrorAs(t, err, &httpErr)
	require.Equal(t, "公共检测每分钟 1 次", httpErr.Message)
	require.Equal(t, http.StatusTooManyRequests, httpErr.Status)
}

func TestNormalizeIntelligenceModelStripsDateSuffix(t *testing.T) {
	require.Equal(t, normalizeIntelligenceModel("claude-3-5-sonnet"), normalizeIntelligenceModel("claude-3-5-sonnet-20241022"))
	require.Equal(t, normalizeIntelligenceModel("gpt-4o"), normalizeIntelligenceModel("gpt-4o-2024-08-06"))
	require.Equal(t, normalizeIntelligenceModel("claude-opus-4-6"), normalizeIntelligenceModel("anthropic/claude-opus-4.6"))
	require.Equal(t, "gpt-6.3-astra", normalizeIntelligenceModel("gpt-6.3-astra"))
}

func TestChanshuiAuditPollPendingIncludesSubmitting(t *testing.T) {
	require.True(t, chanshuiAuditPollPending(IntelligenceAuditStatusSubmitting))
	require.True(t, chanshuiAuditPollPending(IntelligenceAuditStatusQueued))
	require.True(t, chanshuiAuditPollPending(IntelligenceAuditStatusRunning))
	require.False(t, chanshuiAuditPollPending(IntelligenceAuditStatusDone))
}
