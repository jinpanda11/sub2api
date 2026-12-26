package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	intelligenceChanshuiMaxBodyBytes = 2 << 20
	intelligenceChanshuiPollInterval = time.Minute
)

// chanshuiHTTPError carries the HTTP status and Retry-After hint from chanshui.
type chanshuiHTTPError struct {
	Status     int
	RetryAfter time.Duration
	Message    string
}

func (e *chanshuiHTTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("chanshui HTTP %d", e.Status)
}

type chanshuiAuditClient struct {
	baseURL string
	client  *http.Client
}

func newChanshuiAuditClient() *chanshuiAuditClient {
	baseURL := strings.TrimSpace(os.Getenv(IntelligenceChanshuiBaseURLEnv))
	if baseURL == "" {
		baseURL = IntelligenceDefaultChanshuiBaseURL
	}
	return &chanshuiAuditClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *chanshuiAuditClient) serviceURL() string {
	if c == nil {
		return IntelligenceDefaultChanshuiBaseURL
	}
	return c.baseURL
}

type chanshuiSubmitRequest struct {
	BaseURL  string   `json:"base_url"`
	APIKey   string   `json:"api_key"`
	Model    string   `json:"model"`
	Protocol string   `json:"protocol,omitempty"`
	Sections []string `json:"sections,omitempty"`
	Timeout  int      `json:"timeout,omitempty"`
}

type chanshuiSubmitResponse struct {
	ID        string   `json:"id"`
	PollURL   string   `json:"poll_url"`
	ExpiresAt int64    `json:"expires_at"`
	Sections  []string `json:"sections"`
	Status    string   `json:"status"`
}

type chanshuiAuditReport struct {
	ID      string
	Status  string
	Verdict map[string]any
	Probes  []IntelligenceAuditProbe
}

func (c *chanshuiAuditClient) Submit(ctx context.Context, req chanshuiSubmitRequest) (*chanshuiSubmitResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, errors.New("无法构造审计请求")
	}
	endpoint := c.serviceURL() + "/api/v1/audits"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("无法构造审计请求")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(httpReq)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &chanshuiHTTPError{Status: http.StatusGatewayTimeout, Message: "审计服务请求超时"}
		}
		return nil, &chanshuiHTTPError{Status: 0, Message: "审计服务连接失败"}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, intelligenceChanshuiMaxBodyBytes+1))
	if readErr != nil || len(raw) > intelligenceChanshuiMaxBodyBytes {
		return nil, &chanshuiHTTPError{Status: resp.StatusCode, Message: "审计服务响应不可用或超出大小限制"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, chanshuiErrorFromResponse(resp.StatusCode, resp.Header.Get("Retry-After"), raw)
	}
	var out chanshuiSubmitResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, &chanshuiHTTPError{Status: resp.StatusCode, Message: "审计服务返回了无法解析的 JSON"}
	}
	if strings.TrimSpace(out.ID) == "" {
		return nil, &chanshuiHTTPError{Status: resp.StatusCode, Message: "审计服务未返回检测编号"}
	}
	return &out, nil
}

func (c *chanshuiAuditClient) Poll(ctx context.Context, serviceURL, auditID string) (*chanshuiAuditReport, error) {
	base := strings.TrimRight(strings.TrimSpace(serviceURL), "/")
	if base == "" {
		base = c.serviceURL()
	}
	if strings.ContainsAny(auditID, "/?#\\\r\n") || auditID == "" {
		return nil, &chanshuiHTTPError{Status: http.StatusBadRequest, Message: "无效的审计编号"}
	}
	endpoint := base + "/api/v1/audits/" + url.PathEscape(auditID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &chanshuiHTTPError{Status: 0, Message: "无法构造轮询请求"}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &chanshuiHTTPError{Status: http.StatusGatewayTimeout, Message: "审计服务请求超时"}
		}
		return nil, &chanshuiHTTPError{Status: 0, Message: "审计服务连接失败"}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, intelligenceChanshuiMaxBodyBytes+1))
	if readErr != nil || len(raw) > intelligenceChanshuiMaxBodyBytes {
		return nil, &chanshuiHTTPError{Status: resp.StatusCode, Message: "审计服务响应不可用或超出大小限制"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, chanshuiErrorFromResponse(resp.StatusCode, resp.Header.Get("Retry-After"), raw)
	}
	var payload struct {
		ID      string           `json:"id"`
		Status  string           `json:"status"`
		Verdict map[string]any   `json:"verdict"`
		Probes  []map[string]any `json:"probes"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, &chanshuiHTTPError{Status: resp.StatusCode, Message: "审计服务返回了无法解析的 JSON"}
	}
	probes := make([]IntelligenceAuditProbe, 0, len(payload.Probes))
	for _, item := range payload.Probes {
		probe := IntelligenceAuditProbe{
			ID:     intelligenceString(item["id"]),
			Name:   intelligenceString(item["name"]),
			Status: intelligenceString(item["status"]),
			Ms:     int64(asFloat(item["ms"])),
			Error:  intelligenceString(item["error"]),
		}
		probes = append(probes, probe)
	}
	return &chanshuiAuditReport{
		ID:      payload.ID,
		Status:  payload.Status,
		Verdict: payload.Verdict,
		Probes:  probes,
	}, nil
}

func chanshuiErrorFromResponse(status int, retryAfterHeader string, raw []byte) error {
	err := &chanshuiHTTPError{
		Status:     status,
		RetryAfter: parseRetryAfter(retryAfterHeader),
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) == nil {
		if errVal, ok := payload["error"]; ok && errVal != nil {
			switch v := errVal.(type) {
			case string:
				err.Message = strings.TrimSpace(v)
			case map[string]any:
				if msg := intelligenceString(v["message"]); msg != "" {
					err.Message = msg
				} else if msg := intelligenceString(v["type"]); msg != "" {
					err.Message = msg
				}
			}
		}
		if err.Message == "" {
			if msg := intelligenceString(payload["message"]); msg != "" {
				err.Message = msg
			}
		}
	}
	if err.Message == "" {
		err.Message = fmt.Sprintf("chanshui HTTP %d", status)
	}
	return err
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 1 {
			seconds = 1
		}
		if seconds > 3600 {
			seconds = 3600
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		wait := time.Until(at)
		if wait < time.Second {
			wait = time.Second
		}
		if wait > time.Hour {
			wait = time.Hour
		}
		return wait
	}
	return 0
}

// chanshuiAuditPollPending reports whether a chanshui status is non-terminal.
func chanshuiAuditPollPending(status string) bool {
	return status == IntelligenceAuditStatusSubmitting || status == IntelligenceAuditStatusQueued || status == IntelligenceAuditStatusRunning
}

func chanshuiAuditStatusKnown(status string) bool {
	switch status {
	case IntelligenceAuditStatusSubmitting, IntelligenceAuditStatusQueued, IntelligenceAuditStatusRunning,
		IntelligenceAuditStatusDone, IntelligenceAuditStatusPartial, IntelligenceAuditStatusUnknown,
		IntelligenceAuditStatusError:
		return true
	default:
		return false
	}
}

// buildIntelligenceAuditResult extracts the fields we score from a chanshui
// report. baseline is the target's current baseline (may be nil).
func buildIntelligenceAuditResult(
	target *IntelligenceProbeTarget,
	report *chanshuiAuditReport,
	baseline *float64,
) *IntelligenceAuditResult {
	result := &IntelligenceAuditResult{
		TargetID:         target.ID,
		GroupID:          target.GroupID,
		Model:            target.Model,
		AuditID:          report.ID,
		Status:           report.Status,
		FingerprintState: IntelligenceFingerprintUnknown,
		Probes:           report.Probes,
		DecisionStatus:   IntelligenceDecisionIncomplete,
	}
	if result.Probes == nil {
		result.Probes = []IntelligenceAuditProbe{}
	}
	verdict := report.Verdict
	if verdict == nil {
		verdict = map[string]any{}
	}
	result.ScoringVersion = intelligenceString(verdict["scoring_version"])

	if iq, ok := verdict["iq"].(map[string]any); ok {
		if score, exists := iq["score"]; exists && score != nil {
			v := int(asFloat(score))
			result.IQScore = &v
		}
		result.IQComplete = asBool(iq["complete"])
	}
	if fingerprint, ok := verdict["fingerprint"].(map[string]any); ok {
		topModel := intelligenceString(fingerprint["top_model"])
		result.FingerprintTopModel = topModel
		prob := asFloat(fingerprint["top_prob"])
		probPtr := prob
		result.FingerprintProb = &probPtr
		result.FingerprintState = classifyIntelligenceFingerprint(target.Model, topModel, fingerprint, report.Probes)
	}
	if total, ok := verdict["total"].(map[string]any); ok {
		if score, exists := total["score"]; exists && score != nil {
			v := int(asFloat(score))
			result.TotalScore = &v
		}
	}
	if integrity, ok := verdict["integrity"].(map[string]any); ok {
		if score, exists := integrity["score"]; exists && score != nil {
			v := int(asFloat(score))
			result.IntegrityScore = &v
		}
		if coverage, exists := integrity["coverage"]; exists && coverage != nil {
			v := asFloat(coverage)
			result.IntegrityCoverage = &v
		}
	}

	result.DecisionStatus, result.DecisionReason = decideIntelligenceAudit(result, baseline)
	return result
}

func decideIntelligenceAudit(result *IntelligenceAuditResult, baseline *float64) (string, string) {
	if result.FingerprintState == IntelligenceFingerprintMismatch {
		return IntelligenceDecisionWatered, fmt.Sprintf("模型指纹指向 %s，与期望模型不一致", result.FingerprintTopModel)
	}
	if !result.IQComplete || result.IQScore == nil {
		return IntelligenceDecisionIncomplete, "IQ 证据不完整，等待下一次完整审计"
	}
	if baseline == nil || *baseline <= 0 {
		return IntelligenceDecisionObserving, "标准审计基线建立中"
	}
	score := float64(*result.IQScore)
	base := *baseline
	if base-score >= IntelligenceBaselineDropPoints || score < base*IntelligenceBaselineDropRatio {
		return IntelligenceDecisionDegraded, fmt.Sprintf("IQ %d 低于基线 %.1f", *result.IQScore, base)
	}
	return IntelligenceDecisionNormal, fmt.Sprintf("IQ %d，基线 %.1f", *result.IQScore, base)
}

func classifyIntelligenceFingerprint(expectedModel, topModel string, fingerprint map[string]any, probes []IntelligenceAuditProbe) string {
	if strings.TrimSpace(topModel) == "" {
		return IntelligenceFingerprintUnknown
	}
	// If the fingerprint probe explicitly failed, top_model cannot be trusted.
	for _, probe := range probes {
		if probe.ID != "fingerprint" {
			continue
		}
		if probe.Status == "error" || probe.Status == "failed" || probe.Status == "queued" || probe.Status == "running" {
			return IntelligenceFingerprintInconclusive
		}
	}
	confidenceReached, hasConfidenceReached := fingerprint["confidence_reached"].(bool)
	lowConfidence := asBool(fingerprint["low_confidence"])
	topProb := asFloat(fingerprint["top_prob"])
	confident := confidenceReached
	if !hasConfidenceReached {
		confident = topProb >= 0.90
	}
	if lowConfidence || !confident {
		return IntelligenceFingerprintInconclusive
	}
	if normalizeIntelligenceModel(expectedModel) == normalizeIntelligenceModel(topModel) {
		return IntelligenceFingerprintMatch
	}
	return IntelligenceFingerprintMismatch
}

var intelligenceModelVersionSuffixRe = regexp.MustCompile(`-(?:\d{4}-\d{2}-\d{2}|\d{8})$`)

func normalizeIntelligenceModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(m, "/"); idx >= 0 {
		m = m[idx+1:]
	}
	m = intelligenceModelVersionSuffixRe.ReplaceAllString(m, "")
	if strings.HasPrefix(m, "claude-") {
		m = strings.ReplaceAll(m, ".", "-")
	}
	return m
}

func intelligenceString(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func asFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}
