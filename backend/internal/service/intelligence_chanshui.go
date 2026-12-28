package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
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

// IntelligenceChanshuiAllowPrivateEnv is the explicit debug switch that
// allows INTELLIGENCE_CHANSHUI_URL to point at a loopback/private address
// (for local development or tests). Production must leave it unset.
const IntelligenceChanshuiAllowPrivateEnv = "INTELLIGENCE_CHANSHUI_ALLOW_PRIVATE"

// chanshuiAllowPrivate reports whether the explicit local-debug switch is on.
func chanshuiAllowPrivate() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(IntelligenceChanshuiAllowPrivateEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// validateChanshuiBaseURL validates an explicitly configured chanshui base
// URL: https only (http allowed only for loopback with the debug switch), no
// userinfo/query/fragment, and no private/loopback/link-local literal IPs
// unless the debug switch is on. The default base URL is always allowed.
func validateChanshuiBaseURL(raw string) error {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil
	}
	if trimmed == IntelligenceDefaultChanshuiBaseURL {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return errors.New("chanshui 服务地址需为完整的 http(s) URL")
	}
	if u.User != nil {
		return errors.New("chanshui 服务地址不能包含用户信息")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("chanshui 服务地址不能包含查询参数或片段")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return errors.New("chanshui 服务地址仅支持 http(s)")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return errors.New("chanshui 服务地址缺少主机名")
	}
	if strings.Contains(host, "%") {
		return errors.New("chanshui 服务地址不能包含 IPv6 zone")
	}
	allowPrivate := chanshuiAllowPrivate()
	isLoopbackHost := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			isLoopbackHost = true
		} else if isDisallowedAuditIP(ip) && !allowPrivate {
			return errors.New("chanshui 服务地址不能使用内网或保留地址")
		}
	}
	if !(scheme == "https" || (isLoopbackHost && allowPrivate)) {
		return errors.New("chanshui 服务地址需使用 HTTPS")
	}
	return nil
}

func newChanshuiAuditClient() *chanshuiAuditClient {
	baseURL := strings.TrimSpace(os.Getenv(IntelligenceChanshuiBaseURLEnv))
	if baseURL == "" {
		baseURL = IntelligenceDefaultChanshuiBaseURL
	}
	if err := validateChanshuiBaseURL(baseURL); err != nil {
		// 无效配置：记录告警并回退默认地址，避免误配内网/明文地址生效。
		logger.LegacyPrintf("service.intelligence", "[Intelligence] invalid %s=%q rejected (%v); using default %s",
			IntelligenceChanshuiBaseURLEnv, baseURL, err, IntelligenceDefaultChanshuiBaseURL)
		baseURL = IntelligenceDefaultChanshuiBaseURL
	}
	return &chanshuiAuditClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout:       30 * time.Second,
			Transport:     intelligenceGuardedTransport(),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// intelligenceGuardedTransport returns an http.RoundTripper whose dialer
// re-checks every resolved IP address before connecting, so DNS names
// cannot resolve to private/loopback/link-local addresses (DNS rebinding).
func intelligenceGuardedTransport() *http.Transport {
	var base *http.Transport
	if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
		base = defaultTransport.Clone()
	} else {
		base = &http.Transport{}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	// 解析一次并校验全部候选 IP，然后直接拨号到已验证的 IP（不再二次解析），
	// 避免 DNS rebinding 的 TOCTOU；TLS 握手的 ServerName 仍由 http.Transport 按
	// 原始 URL hostname 设置（base.DialContext 返回已建立的 TCP 连接，TLS 在之上
	// 由 Transport 自己的 TLSClientConfig 用请求 hostname 完成）。
	base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		allowLoopback := chanshuiAllowPrivate()
		if ip := net.ParseIP(host); ip != nil {
			if err := validateResolvedAuditIP(ip, allowLoopback && ip.IsLoopback()); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, errors.New("无法解析 chanshui 服务地址")
		}
		var firstErr error
		for _, ip := range ips {
			loopback := ip.IP.IsLoopback() && (host == "localhost" || allowLoopback)
			if err := validateResolvedAuditIP(ip.IP, loopback); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			if firstErr == nil {
				firstErr = dialErr
			}
		}
		if firstErr == nil {
			firstErr = errors.New("无法连接 chanshui 服务地址")
		}
		return nil, firstErr
	}
	return base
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
			if v, valid := intelligenceClampScore(score); valid {
				result.IQScore = &v
			}
		}
		result.IQComplete = asBool(iq["complete"]) && result.IQScore != nil
	}
	if fingerprint, ok := verdict["fingerprint"].(map[string]any); ok {
		topModel := intelligenceString(fingerprint["top_model"])
		result.FingerprintTopModel = topModel
		if prob, exists := fingerprint["top_prob"]; exists && prob != nil {
			if v, valid := intelligenceClampRatio(prob); valid {
				probPtr := v
				result.FingerprintProb = &probPtr
			}
		}
		result.FingerprintState = classifyIntelligenceFingerprint(target.Model, topModel, fingerprint, report.Probes)
	}
	if total, ok := verdict["total"].(map[string]any); ok {
		if score, exists := total["score"]; exists && score != nil {
			if v, valid := intelligenceClampScore(score); valid {
				result.TotalScore = &v
			}
		}
	}
	if integrity, ok := verdict["integrity"].(map[string]any); ok {
		if score, exists := integrity["score"]; exists && score != nil {
			if v, valid := intelligenceClampScore(score); valid {
				result.IntegrityScore = &v
			}
		}
		if coverage, exists := integrity["coverage"]; exists && coverage != nil {
			if v, valid := intelligenceClampPercent(coverage); valid {
				result.IntegrityCoverage = &v
			}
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
	topProb, probValid := intelligenceClampRatio(fingerprint["top_prob"])
	if !probValid {
		// 缺失/非法/越界 top_prob：无法按概率判定置信度。若显式 confidence_reached
		// 已给出则沿用其值；否则归类为 inconclusive（与落库值一致）。
		if !hasConfidenceReached {
			return IntelligenceFingerprintInconclusive
		}
	}
	confident := confidenceReached
	if !hasConfidenceReached {
		confident = topProb >= 0.90
	}
	// 越界的 top_prob（如 5.0）即便 confidence_reached=true 也不可信 -> inconclusive。
	if rawTop, ok := fingerprint["top_prob"]; ok && rawTop != nil {
		if _, valid := intelligenceClampRatio(rawTop); !valid {
			return IntelligenceFingerprintInconclusive
		}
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

// intelligenceClampScore validates a 0-100 audit score. Non-finite or
// out-of-range values are rejected (valid=false) rather than silently clamped
// to a misleading number; callers leave the field nil / incomplete.
func intelligenceClampScore(v any) (int, bool) {
	f, ok := asFiniteFloat(v)
	if !ok || f < 0 || f > 100 {
		return 0, false
	}
	return int(f), true
}

// intelligenceClampRatio validates a 0..1 ratio (probability/coverage).
func intelligenceClampRatio(v any) (float64, bool) {
	f, ok := asFiniteFloat(v)
	if !ok || f < 0 || f > 1 {
		return 0, false
	}
	return f, true
}

// intelligenceClampPercent validates a 0..100 percentage (integrity coverage
// comes from chanshui as a percentage, e.g. 100 meaning full coverage).
func intelligenceClampPercent(v any) (float64, bool) {
	f, ok := asFiniteFloat(v)
	if !ok || f < 0 || f > 100 {
		return 0, false
	}
	return f, true
}

func asFiniteFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}
