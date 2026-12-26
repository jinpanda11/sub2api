package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	intelligenceProbeProtocolMessages = "messages"
	intelligenceProbeProtocolChat     = "chat"

	intelligenceProbeMaxReasoningResponseBytes = 2 << 20
	intelligenceProbeMaxAnimationResponseBytes = 16 << 20
	intelligenceProbeRawResponseLimit          = 4096
	intelligenceProbeErrorMessageLimit         = 600
)

// IntelligenceProbeHTTPClient executes probe requests through the local
// Sub2API gateway using an internal probe key.
type IntelligenceProbeHTTPClient struct {
	baseURL string
	client  *http.Client
}

func NewIntelligenceProbeHTTPClient(baseURL string) *IntelligenceProbeHTTPClient {
	return &IntelligenceProbeHTTPClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client: &http.Client{Transport: &http.Transport{
			Proxy:                 nil,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 0,
		}},
	}
}

// IntelligenceProbeHTTPResult is the raw outcome of one gateway request.
type IntelligenceProbeHTTPResult struct {
	Text         string
	RawResponse  string
	FirstTokenMs *int
	DurationMs   int
	ErrorKind    string
	ErrorMessage string
	HTTPStatus   int
	completed    bool
}

func (r IntelligenceProbeHTTPResult) failed() bool {
	return r.ErrorKind != ""
}

// probeProtocolForPlatform chooses the gateway endpoint family for a group
// platform. Anthropic-family groups use /v1/messages; all other gateways are
// reachable through /v1/chat/completions (including Gemini and CN providers).
func probeProtocolForPlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "anthropic", "antigravity":
		return intelligenceProbeProtocolMessages
	default:
		return intelligenceProbeProtocolChat
	}
}

// auditProtocolForPlatform chooses the chanshui protocol for a group platform
// when the target uses "auto".
func auditProtocolForPlatform(platform string) string {
	if probeProtocolForPlatform(platform) == intelligenceProbeProtocolMessages {
		return "anthropic"
	}
	return "chat"
}

func (c *IntelligenceProbeHTTPClient) RunProbe(
	ctx context.Context,
	apiKey string,
	model string,
	platform string,
	prompt string,
	timeout time.Duration,
	maxTokens int,
	maxResponseBytes int64,
) IntelligenceProbeHTTPResult {
	protocol := probeProtocolForPlatform(platform)
	path := "/v1/chat/completions"
	body := map[string]any{
		"model":  model,
		"stream": true,
		"messages": []map[string]any{
			{"role": "user", "content": prompt},
		},
	}
	if protocol == intelligenceProbeProtocolMessages {
		path = "/v1/messages"
		if maxTokens <= 0 {
			maxTokens = 2048
		}
		body["max_tokens"] = maxTokens
	} else if maxTokens > 0 {
		body["max_tokens"] = maxTokens
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return IntelligenceProbeHTTPResult{ErrorKind: "internal", ErrorMessage: "无法构造探测请求"}
	}
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+path, bytes.NewReader(rawBody))
	if err != nil {
		return IntelligenceProbeHTTPResult{ErrorKind: "internal", ErrorMessage: "无法构造探测请求"}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "Sub2API-Intelligence-Probe/1.0")

	resp, err := c.client.Do(req)
	if err != nil {
		return intelligenceProbeTransportError(reqCtx, start, err)
	}
	defer func() { _ = resp.Body.Close() }()

	result := IntelligenceProbeHTTPResult{HTTPStatus: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		result.ErrorKind = "http"
		result.ErrorMessage = intelligenceProbeHTTPErrorMessage(resp.StatusCode, errBody)
		result.DurationMs = int(time.Since(start).Milliseconds())
		return result
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(contentType, "text/event-stream") {
		// Non-stream JSON fallback for gateways that ignored stream:true.
		payload, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		result.DurationMs = int(time.Since(start).Milliseconds())
		if readErr != nil {
			return intelligenceProbeStreamReadError(reqCtx, result, readErr)
		}
		if int64(len(payload)) > maxResponseBytes {
			result.ErrorKind = "response_too_large"
			result.ErrorMessage = "模型响应超过大小限制"
			return result
		}
		result.RawResponse = tailRunes(string(payload), intelligenceProbeRawResponseLimit)
		text, parseErr := parseIntelligenceNonStreamResponse(protocol, payload)
		if parseErr != nil {
			result.ErrorKind = "invalid_response"
			result.ErrorMessage = truncateRunes(parseErr.Error(), intelligenceProbeErrorMessageLimit)
			return result
		}
		result.Text = text
		result.completed = true
		if text == "" {
			result.ErrorKind = "empty"
			result.ErrorMessage = "模型未返回文本内容"
			return result
		}
		ttft := result.DurationMs
		result.FirstTokenMs = &ttft
		return result
	}

	return c.consumeSSE(reqCtx, start, resp.Body, protocol, maxResponseBytes, result)
}

func (c *IntelligenceProbeHTTPClient) consumeSSE(
	ctx context.Context,
	start time.Time,
	body io.Reader,
	protocol string,
	maxResponseBytes int64,
	result IntelligenceProbeHTTPResult,
) IntelligenceProbeHTTPResult {
	limited := &io.LimitedReader{R: body, N: maxResponseBytes + 1}
	scanner := bufio.NewScanner(limited)
	maxToken := int(maxResponseBytes + 1)
	if maxToken < 64<<10 {
		maxToken = 64 << 10
	}
	scanner.Buffer(make([]byte, 64<<10), maxToken)

	var text strings.Builder
	var raw strings.Builder
	completed := false
	sawFinish := false
	totalBytes := int64(0)

	appendText := func(chunk string) {
		if chunk == "" {
			return
		}
		if result.FirstTokenMs == nil {
			ms := int(time.Since(start).Milliseconds())
			result.FirstTokenMs = &ms
		}
		_, _ = text.WriteString(chunk)
	}

	for scanner.Scan() {
		line := scanner.Text()
		totalBytes += int64(len(line) + 1)
		if totalBytes > maxResponseBytes {
			result.ErrorKind = "response_too_large"
			result.ErrorMessage = "模型响应超过大小限制"
			result.DurationMs = int(time.Since(start).Milliseconds())
			return result
		}
		if raw.Len() < intelligenceProbeRawResponseLimit*2 {
			if raw.Len() > 0 {
				_ = raw.WriteByte('\n')
			}
			_, _ = raw.WriteString(truncateRunes(line, intelligenceProbeRawResponseLimit))
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			completed = true
			sawFinish = true
			break
		}

		var obj map[string]any
		if err := json.Unmarshal([]byte(data), &obj); err != nil {
			continue
		}
		var streamErr string
		switch protocol {
		case intelligenceProbeProtocolMessages:
			completed, sawFinish, streamErr = parseIntelligenceMessagesEvent(obj, appendText)
		default:
			completed, sawFinish, streamErr = parseIntelligenceChatEvent(obj, appendText)
		}
		if streamErr != "" {
			result.Text = text.String()
			result.ErrorKind = "upstream"
			result.ErrorMessage = truncateRunes(streamErr, intelligenceProbeErrorMessageLimit)
			result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
			result.DurationMs = int(time.Since(start).Milliseconds())
			return result
		}
		if completed {
			break
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		result.Text = text.String()
		result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
		return intelligenceProbeStreamReadError(ctx, result, scanErr)
	}
	if !completed && !sawFinish {
		result.Text = text.String()
		result.ErrorKind = "disconnect"
		result.ErrorMessage = "模型响应中途断开"
		result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
		result.DurationMs = int(time.Since(start).Milliseconds())
		return result
	}

	result.Text = text.String()
	result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
	result.DurationMs = int(time.Since(start).Milliseconds())
	result.completed = true
	if result.Text == "" {
		result.ErrorKind = "empty"
		result.ErrorMessage = "模型未返回文本内容"
	}
	return result
}

func parseIntelligenceMessagesEvent(obj map[string]any, appendText func(string)) (completed, sawFinish bool, streamErr string) {
	eventType, _ := obj["type"].(string)
	switch eventType {
	case "content_block_delta":
		if delta, ok := obj["delta"].(map[string]any); ok {
			if text, ok := delta["text"].(string); ok {
				appendText(text)
			}
		}
	case "content_block_start":
		if block, ok := obj["content_block"].(map[string]any); ok {
			if text, ok := block["text"].(string); ok && text != "" {
				appendText(text)
			}
		}
	case "message_stop":
		return true, true, ""
	case "message_delta":
		if delta, ok := obj["delta"].(map[string]any); ok {
			if stop, ok := delta["stop_reason"].(string); ok && stop != "" {
				sawFinish = true
			}
		}
	case "error":
		return false, false, extractIntelligenceStreamError(obj["error"])
	}
	return false, sawFinish, ""
}

func parseIntelligenceChatEvent(obj map[string]any, appendText func(string)) (completed, sawFinish bool, streamErr string) {
	if errVal, ok := obj["error"]; ok && errVal != nil {
		return false, false, extractIntelligenceStreamError(errVal)
	}
	choices, _ := obj["choices"].([]any)
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		if delta, ok := choice["delta"].(map[string]any); ok {
			if text, ok := delta["content"].(string); ok {
				appendText(text)
			}
		}
		if message, ok := choice["message"].(map[string]any); ok {
			if text, ok := message["content"].(string); ok {
				appendText(text)
			}
		}
		if finish, ok := choice["finish_reason"].(string); ok && finish != "" {
			sawFinish = true
		}
	}
	return false, sawFinish, ""
}

func extractIntelligenceStreamError(raw any) string {
	if m, ok := raw.(map[string]any); ok {
		if msg, ok := m["message"].(string); ok && strings.TrimSpace(msg) != "" {
			return msg
		}
		if typ, ok := m["type"].(string); ok && typ != "" {
			return typ
		}
	}
	if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return "上游返回流式错误"
}

func parseIntelligenceNonStreamResponse(protocol string, payload []byte) (string, error) {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return "", errors.New("响应不是有效的 JSON")
	}
	if errVal, ok := obj["error"]; ok && errVal != nil {
		return "", errors.New(extractIntelligenceStreamError(errVal))
	}
	var b strings.Builder
	switch protocol {
	case intelligenceProbeProtocolMessages:
		if content, ok := obj["content"].([]any); ok {
			for _, raw := range content {
				if block, ok := raw.(map[string]any); ok {
					if text, ok := block["text"].(string); ok {
						_, _ = b.WriteString(text)
					}
				}
			}
		}
	default:
		if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
			if choice, ok := choices[0].(map[string]any); ok {
				if msg, ok := choice["message"].(map[string]any); ok {
					if text, ok := msg["content"].(string); ok {
						_, _ = b.WriteString(text)
					}
				}
			}
		}
	}
	return b.String(), nil
}

func intelligenceProbeTransportError(ctx context.Context, start time.Time, err error) IntelligenceProbeHTTPResult {
	result := IntelligenceProbeHTTPResult{DurationMs: int(time.Since(start).Milliseconds())}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		result.ErrorKind = "timeout"
		result.ErrorMessage = "探测请求超时"
	case errors.Is(ctx.Err(), context.Canceled):
		result.ErrorKind = "disconnect"
		result.ErrorMessage = "探测请求已取消"
	default:
		result.ErrorKind = "network"
		result.ErrorMessage = truncateRunes(err.Error(), intelligenceProbeErrorMessageLimit)
	}
	return result
}

func intelligenceProbeStreamReadError(ctx context.Context, partial IntelligenceProbeHTTPResult, err error) IntelligenceProbeHTTPResult {
	result := partial
	if errors.Is(err, bufio.ErrTooLong) {
		result.ErrorKind = "response_too_large"
		result.ErrorMessage = "模型响应超过大小限制"
		return result
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		result.ErrorKind = "timeout"
		result.ErrorMessage = "探测请求超时"
		return result
	}
	result.ErrorKind = "disconnect"
	result.ErrorMessage = "模型响应中途断开"
	return result
}

func intelligenceProbeHTTPErrorMessage(status int, body []byte) string {
	var obj map[string]any
	if json.Unmarshal(body, &obj) == nil {
		if errVal, ok := obj["error"]; ok && errVal != nil {
			return fmt.Sprintf("HTTP %d: %s", status, truncateRunes(extractIntelligenceStreamError(errVal), intelligenceProbeErrorMessageLimit))
		}
		if msg, ok := obj["message"].(string); ok && strings.TrimSpace(msg) != "" {
			return fmt.Sprintf("HTTP %d: %s", status, truncateRunes(msg, intelligenceProbeErrorMessageLimit))
		}
	}
	snippet := strings.TrimSpace(string(body))
	if snippet == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("HTTP %d: %s", status, truncateRunes(snippet, intelligenceProbeErrorMessageLimit))
}
