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
	"sync"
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

// IntelligenceProbeOptions controls the timeout model of one probe request.
//
// Two modes are supported:
//   - TotalTimeout > 0: the whole request is bounded by one deadline (used by
//     the reasoning/light probes: 120s total).
//   - TotalTimeout == 0: segmented timeouts (used by the animation probe):
//     FirstTokenTimeout bounds the wait for the first content token after the
//     request is sent, IdleTimeout bounds the gap between two consecutive SSE
//     data chunks once streaming started, and MaxDuration is a very loose
//     safety cap so a connection cannot hang forever. A response that keeps
//     streaming is never cut off by an overall time limit.
type IntelligenceProbeOptions struct {
	// MaxTokens is the request max_tokens. 0 means "do not send max_tokens"
	// for chat/completions; for /v1/messages (where the field is required) a
	// large default is used instead.
	MaxTokens int
	// MaxResponseBytes bounds the accumulated stream size.
	MaxResponseBytes int64

	TotalTimeout time.Duration

	FirstTokenTimeout time.Duration
	IdleTimeout       time.Duration
	MaxDuration       time.Duration
}

// intelligenceProbeTimeoutErrorKind is the error kind recorded for all three
// timeout causes (first token / idle / total safety cap).
const intelligenceProbeTimeoutErrorKind = "timeout"

// intelligenceProbeTimeoutErrorMessage is the shared timeout message.
const intelligenceProbeTimeoutErrorMessage = "探测请求超时"

// intelligenceProbeMessagesDefaultMaxTokens is the max_tokens sent to the
// Anthropic /v1/messages protocol when the caller does not specify one (the
// field is required there). It is deliberately large so long animation
// documents are not truncated.
const intelligenceProbeMessagesDefaultMaxTokens = 1 << 30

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
	return c.RunProbeWithOptions(ctx, apiKey, model, platform, prompt, IntelligenceProbeOptions{
		MaxTokens:        maxTokens,
		MaxResponseBytes: maxResponseBytes,
		TotalTimeout:     timeout,
	})
}

func (c *IntelligenceProbeHTTPClient) RunProbeWithOptions(
	ctx context.Context,
	apiKey string,
	model string,
	platform string,
	prompt string,
	opts IntelligenceProbeOptions,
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
		maxTokens := opts.MaxTokens
		if maxTokens <= 0 {
			maxTokens = intelligenceProbeMessagesDefaultMaxTokens
		}
		body["max_tokens"] = maxTokens
	} else if opts.MaxTokens > 0 {
		// 动画题 MaxTokens=0：chat/completions 请求体不包含 max_tokens 字段。
		body["max_tokens"] = opts.MaxTokens
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return IntelligenceProbeHTTPResult{ErrorKind: "internal", ErrorMessage: "无法构造探测请求"}
	}
	maxResponseBytes := opts.MaxResponseBytes
	if maxResponseBytes <= 0 {
		maxResponseBytes = intelligenceProbeMaxReasoningResponseBytes
	}
	segmented := opts.TotalTimeout <= 0 && (opts.FirstTokenTimeout > 0 || opts.IdleTimeout > 0 || opts.MaxDuration > 0)
	var (
		reqCtx      context.Context
		cancelCause context.CancelCauseFunc
	)
	if segmented {
		// 分段超时模型：请求 ctx 不设总 deadline，由 timer 在首 token 超时 /
		// chunk 间空闲超时 / 安全上限触发 cancelCause(DeadlineExceeded)。
		reqCtx, cancelCause = context.WithCancelCause(ctx)
		defer cancelCause(nil)
	} else {
		total := opts.TotalTimeout
		if total <= 0 {
			total = 90 * time.Second
		}
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, total)
		defer cancel()
	}

	// 分段模型的计时器在 Do（请求发出）之前就启动：首 token 超时覆盖
	// “等待响应头 + 等待首个内容 token”整段；MaxDuration 兜底同样从头生效，
	// 避免上游不返回响应头时永久挂起。
	var (
		firstTimer  *time.Timer
		firstMu     sync.Mutex
		firstDone   bool
		safetyTimer *time.Timer
	)
	stopFirst := func() {
		if opts.FirstTokenTimeout <= 0 {
			return
		}
		firstMu.Lock()
		defer firstMu.Unlock()
		if !firstDone {
			firstDone = true
			if firstTimer != nil {
				firstTimer.Stop()
			}
		}
	}
	if segmented {
		if opts.FirstTokenTimeout > 0 {
			firstTimer = time.AfterFunc(opts.FirstTokenTimeout, func() {
				firstMu.Lock()
				done := firstDone
				firstMu.Unlock()
				if !done {
					cancelCause(context.DeadlineExceeded)
				}
			})
			defer firstTimer.Stop()
		}
		if opts.MaxDuration > 0 {
			safetyTimer = time.AfterFunc(opts.MaxDuration, func() {
				cancelCause(context.DeadlineExceeded)
			})
			defer safetyTimer.Stop()
		}
	}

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
		if segmented {
			return intelligenceProbeSegmentedError(reqCtx, ctx, start, err)
		}
		return intelligenceProbeTransportError(reqCtx, start, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if !segmented {
		return c.finishProbe(reqCtx, start, resp, protocol, maxResponseBytes, opts)
	}
	// 分段超时：首 token 计时已从请求发出时生效（见上方），这里只负责流阶段的
	// 空闲计时与收尾。
	return c.finishProbeSegmented(ctx, reqCtx, cancelCause, start, resp, protocol, opts, stopFirst)
}

// finishProbeSegmented finishes the response phase under the segmented model.
// The first-token and safety timers were already started before the request
// was sent (see RunProbeWithOptions); here only the inter-chunk idle monitor
// and stream parsing remain. stopFirst halts the first-token timer on the
// first content token.
func (c *IntelligenceProbeHTTPClient) finishProbeSegmented(
	parentCtx context.Context,
	reqCtx context.Context,
	cancelCause context.CancelCauseFunc,
	start time.Time,
	resp *http.Response,
	protocol string,
	opts IntelligenceProbeOptions,
	stopFirst func(),
) IntelligenceProbeHTTPResult {
	// 空闲超时用一个监控 goroutine：每次收到数据块重置时间戳，
	// 避免 time.AfterFunc.Stop() 与回调竞争导致误取消。
	var idleMu sync.Mutex
	var idleLast time.Time
	resetIdle := func() {
		if opts.IdleTimeout <= 0 {
			return
		}
		idleMu.Lock()
		idleLast = time.Now()
		idleMu.Unlock()
	}
	idleDone := make(chan struct{})
	if opts.IdleTimeout > 0 {
		go func() {
			interval := opts.IdleTimeout / 4
			if interval < 5*time.Millisecond {
				interval = 5 * time.Millisecond
			}
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-idleDone:
					return
				case <-parentCtx.Done():
					return
				case <-ticker.C:
					idleMu.Lock()
					last := idleLast
					idleMu.Unlock()
					if !last.IsZero() && time.Since(last) > opts.IdleTimeout {
						cancelCause(context.DeadlineExceeded)
						return
					}
				}
			}
		}()
	}
	defer close(idleDone)
	resetIdle()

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
		payload, readErr := io.ReadAll(io.LimitReader(resp.Body, opts.MaxResponseBytes+1))
		result.DurationMs = int(time.Since(start).Milliseconds())
		if readErr != nil {
			return intelligenceProbeSegmentedError(reqCtx, parentCtx, start, readErr)
		}
		if int64(len(payload)) > opts.MaxResponseBytes {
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
	return c.consumeSSESegmented(reqCtx, parentCtx, start, resp.Body, protocol, opts.MaxResponseBytes, result, stopFirst, resetIdle)
}

func intelligenceProbeSegmentedError(reqCtx, parentCtx context.Context, start time.Time, err error) IntelligenceProbeHTTPResult {
	result := IntelligenceProbeHTTPResult{DurationMs: int(time.Since(start).Milliseconds())}
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(context.Cause(reqCtx), context.DeadlineExceeded):
		result.ErrorKind = intelligenceProbeTimeoutErrorKind
		result.ErrorMessage = intelligenceProbeTimeoutErrorMessage
	case errors.Is(parentCtx.Err(), context.Canceled):
		result.ErrorKind = "disconnect"
		result.ErrorMessage = "探测请求已取消"
	case reqCtx.Err() != nil && errors.Is(context.Cause(reqCtx), context.Canceled):
		result.ErrorKind = "disconnect"
		result.ErrorMessage = "探测请求已取消"
	default:
		result.ErrorKind = "network"
		result.ErrorMessage = truncateRunes(err.Error(), intelligenceProbeErrorMessageLimit)
	}
	return result
}

func (c *IntelligenceProbeHTTPClient) finishProbe(
	reqCtx context.Context,
	start time.Time,
	resp *http.Response,
	protocol string,
	maxResponseBytes int64,
	_ IntelligenceProbeOptions,
) IntelligenceProbeHTTPResult {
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

// consumeSSESegmented is consumeSSE under the segmented timeout model. It
// notifies stopFirst on the first content token and resets the idle timer on
// every SSE data chunk; when a timer fires, the request context is cancelled
// with DeadlineExceeded and the scanner read aborts with that error, which is
// classified as kind=timeout.
func (c *IntelligenceProbeHTTPClient) consumeSSESegmented(
	reqCtx, parentCtx context.Context,
	start time.Time,
	body io.Reader,
	protocol string,
	maxResponseBytes int64,
	result IntelligenceProbeHTTPResult,
	stopFirst func(),
	resetIdle func(),
) IntelligenceProbeHTTPResult {
	res, timedOut := c.consumeSSEWithHooks(reqCtx, start, body, protocol, maxResponseBytes, result, stopFirst, resetIdle)
	if timedOut {
		res.ErrorKind = intelligenceProbeTimeoutErrorKind
		res.ErrorMessage = intelligenceProbeTimeoutErrorMessage
		return res
	}
	if res.ErrorKind == "disconnect" && errors.Is(context.Cause(reqCtx), context.DeadlineExceeded) {
		res.ErrorKind = intelligenceProbeTimeoutErrorKind
		res.ErrorMessage = intelligenceProbeTimeoutErrorMessage
		return res
	}
	if res.ErrorKind == "disconnect" && errors.Is(parentCtx.Err(), context.Canceled) {
		res.ErrorMessage = "探测请求已取消"
	}
	return res
}

// consumeSSEWithHooks shares the SSE parsing logic; the returned timedOut
// flag reports that a segmented timer fired (DeadlineExceeded cause).
func (c *IntelligenceProbeHTTPClient) consumeSSEWithHooks(
	ctx context.Context,
	start time.Time,
	body io.Reader,
	protocol string,
	maxResponseBytes int64,
	result IntelligenceProbeHTTPResult,
	stopFirst func(),
	resetIdle func(),
) (IntelligenceProbeHTTPResult, bool) {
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
			if stopFirst != nil {
				stopFirst()
			}
		}
		_, _ = text.WriteString(chunk)
	}

	for scanner.Scan() {
		if resetIdle != nil {
			resetIdle()
		}
		line := scanner.Text()
		totalBytes += int64(len(line) + 1)
		if totalBytes > maxResponseBytes {
			result.ErrorKind = "response_too_large"
			result.ErrorMessage = "模型响应超过大小限制"
			result.DurationMs = int(time.Since(start).Milliseconds())
			return result, false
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
			return result, false
		}
		if completed {
			break
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		result.Text = text.String()
		result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
		result.DurationMs = int(time.Since(start).Milliseconds())
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result, true
		}
		return intelligenceProbeStreamReadError(ctx, result, scanErr), false
	}
	if !completed && !sawFinish {
		result.Text = text.String()
		result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
		result.DurationMs = int(time.Since(start).Milliseconds())
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result, true
		}
		result.ErrorKind = "disconnect"
		result.ErrorMessage = "模型响应中途断开"
		return result, false
	}

	result.Text = text.String()
	result.RawResponse = truncateRunes(raw.String(), intelligenceProbeRawResponseLimit)
	result.DurationMs = int(time.Since(start).Milliseconds())
	result.completed = true
	if result.Text == "" {
		result.ErrorKind = "empty"
		result.ErrorMessage = "模型未返回文本内容"
	}
	return result, false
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
