package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProbeProtocolForPlatform(t *testing.T) {
	require.Equal(t, intelligenceProbeProtocolMessages, probeProtocolForPlatform("anthropic"))
	require.Equal(t, intelligenceProbeProtocolMessages, probeProtocolForPlatform("antigravity"))
	require.Equal(t, intelligenceProbeProtocolChat, probeProtocolForPlatform("openai"))
	require.Equal(t, intelligenceProbeProtocolChat, probeProtocolForPlatform("gemini"))
	require.Equal(t, intelligenceProbeProtocolChat, probeProtocolForPlatform("kimi"))
	require.Equal(t, "anthropic", auditProtocolForPlatform("anthropic"))
	require.Equal(t, "chat", auditProtocolForPlatform("openai"))
	require.Equal(t, "chat", auditProtocolForPlatform("gemini"))
}

func TestIntelligenceProbeHTTPClientMessagesSSE(t *testing.T) {
	var captured map[string]any
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/messages", r.URL.Path)
		authHeader = r.Header.Get("Authorization")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&captured))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"思考\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"\\n最终答案：17\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbe(context.Background(), "sk-intel-test", "claude-opus-4-6", "anthropic", "题目", 5*time.Second, 2048, intelligenceProbeMaxReasoningResponseBytes)
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	require.Contains(t, result.Text, "最终答案：17")
	require.NotNil(t, result.FirstTokenMs)
	require.GreaterOrEqual(t, result.DurationMs, 0)
	require.Equal(t, "Bearer sk-intel-test", authHeader)
	require.Equal(t, "claude-opus-4-6", captured["model"])
	require.Equal(t, true, captured["stream"])
	require.Equal(t, float64(2048), captured["max_tokens"])
}

func TestIntelligenceProbeHTTPClientChatSSE(t *testing.T) {
	var path string
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		require.NoError(t, json.NewDecoder(r.Body).Decode(&captured))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"17\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 2048, intelligenceProbeMaxReasoningResponseBytes)
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	require.Equal(t, "/v1/chat/completions", path)
	require.Equal(t, float64(2048), captured["max_tokens"])
	require.Equal(t, "17", result.Text)
	require.NotNil(t, result.FirstTokenMs)
}

func TestIntelligenceProbeHTTPClientNonStreamJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"42"}}]}`)
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 0, intelligenceProbeMaxReasoningResponseBytes)
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	require.Equal(t, "42", result.Text)
	require.NotNil(t, result.FirstTokenMs)
}

func TestIntelligenceProbeHTTPClientErrors(t *testing.T) {
	t.Run("http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"error":{"message":"upstream exploded"}}`)
		}))
		defer srv.Close()
		result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 0, intelligenceProbeMaxReasoningResponseBytes)
		require.Equal(t, "http", result.ErrorKind)
		require.Contains(t, result.ErrorMessage, "upstream exploded")
		require.Equal(t, http.StatusInternalServerError, result.HTTPStatus)
	})

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(250 * time.Millisecond)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()
		result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 60*time.Millisecond, 0, intelligenceProbeMaxReasoningResponseBytes)
		require.Equal(t, "timeout", result.ErrorKind)
	})

	t.Run("disconnect before completion", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"部分\"}}]}\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}))
		defer srv.Close()
		result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 0, intelligenceProbeMaxReasoningResponseBytes)
		require.Equal(t, "disconnect", result.ErrorKind)
		require.Equal(t, "部分", result.Text)
	})

	t.Run("stream error event", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"message\":\"rate limited\"}}\n\n")
		}))
		defer srv.Close()
		result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "claude-opus-4-6", "anthropic", "题目", 5*time.Second, 1024, intelligenceProbeMaxReasoningResponseBytes)
		require.Equal(t, "upstream", result.ErrorKind)
		require.Contains(t, result.ErrorMessage, "rate limited")
	})

	t.Run("empty completion", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}))
		defer srv.Close()
		result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 0, intelligenceProbeMaxReasoningResponseBytes)
		require.Equal(t, "empty", result.ErrorKind)
	})
}

func TestIntelligenceProbeHTTPClientResponseSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		big := make([]byte, 2048)
		for i := range big {
			big[i] = 'a'
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"}}]}\n\n", string(big))
	}))
	defer srv.Close()
	result := NewIntelligenceProbeHTTPClient(srv.URL).RunProbe(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", 5*time.Second, 0, 512)
	require.Equal(t, "response_too_large", result.ErrorKind)
}

func TestIntelligenceProbeStreamReadErrorTooLong(t *testing.T) {
	result := intelligenceProbeStreamReadError(context.Background(), IntelligenceProbeHTTPResult{}, bufio.ErrTooLong)
	require.Equal(t, "response_too_large", result.ErrorKind)
	require.Contains(t, result.ErrorMessage, "大小限制")
}

func TestIntelligenceProbeAnimationNoMaxTokensOnChatCompletion(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&captured))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"<svg></svg>\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbeWithOptions(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", IntelligenceProbeOptions{
		MaxTokens: 0, MaxResponseBytes: intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: time.Second, IdleTimeout: time.Second, MaxDuration: 10 * time.Second,
	})
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	_, hasMaxTokens := captured["max_tokens"]
	require.False(t, hasMaxTokens, "chat/completions animation request must not send max_tokens")
}

func TestIntelligenceProbeAnimationMessagesMaxTokensLargeDefault(t *testing.T) {
	var captured map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&captured))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"<svg></svg>\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbeWithOptions(context.Background(), "key", "claude-opus-4-6", "anthropic", "题目", IntelligenceProbeOptions{
		MaxTokens: 0, MaxResponseBytes: intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: time.Second, IdleTimeout: time.Second, MaxDuration: 10 * time.Second,
	})
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	// /v1/messages 必须带 max_tokens；动画题使用足够大的默认值避免截断。
	require.Equal(t, float64(intelligenceProbeMessagesDefaultMaxTokens), captured["max_tokens"])
}

func TestIntelligenceProbeSegmentedFirstTokenTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// 不发送任何内容 token，直到客户端放弃。
		<-r.Context().Done()
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	start := time.Now()
	result := client.RunProbeWithOptions(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", IntelligenceProbeOptions{
		MaxTokens: 0, MaxResponseBytes: intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: 150 * time.Millisecond, IdleTimeout: 5 * time.Second, MaxDuration: 10 * time.Second,
	})
	require.Equal(t, "timeout", result.ErrorKind)
	require.Equal(t, "探测请求超时", result.ErrorMessage)
	require.Nil(t, result.FirstTokenMs)
	require.Less(t, time.Since(start), 3*time.Second, "first-token timeout should fire quickly")
}

func TestIntelligenceProbeSegmentedIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"part1\"}}]}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// 之后长时间不发数据块 -> 空闲超时。
		<-r.Context().Done()
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbeWithOptions(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", IntelligenceProbeOptions{
		MaxTokens: 0, MaxResponseBytes: intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: 5 * time.Second, IdleTimeout: 150 * time.Millisecond, MaxDuration: 10 * time.Second,
	})
	require.Equal(t, "timeout", result.ErrorKind)
	require.Equal(t, "探测请求超时", result.ErrorMessage)
	require.NotNil(t, result.FirstTokenMs, "first token arrived before idle timeout")
	require.Equal(t, "part1", result.Text)
}

func TestIntelligenceProbeSegmentedLongStreamNotCutByTotalDuration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// 持续输出超过（很短的）安全上限时长，但每块间隔都小于空闲阈值。
		for i := 0; i < 8; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"chunk%d\"}}]}\n\n", i)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			time.Sleep(80 * time.Millisecond)
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	result := client.RunProbeWithOptions(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", IntelligenceProbeOptions{
		MaxTokens: 0, MaxResponseBytes: intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: 2 * time.Second, IdleTimeout: 1 * time.Second, MaxDuration: 30 * time.Second,
	})
	// 持续输出（总时长 ~0.64s）超过任何单块空闲阈值，不应被首 token 或空闲超时打断；
	// MaxDuration 只是 30 分钟的兜底上限，正常长流不会触碰。
	require.False(t, result.failed(), "error=%s %s", result.ErrorKind, result.ErrorMessage)
	require.Contains(t, result.Text, "chunk0")
	require.Contains(t, result.Text, "chunk7")
}

// TestIntelligenceRunAnimationProbeTimeoutSchedulesShortRetry verifies the
// persistent short-retry state machine:
//   1. normal-interval run times out            -> next = started+retryDelay, flag set
//   2. the owed retry times out again           -> next = started+interval, flag cleared
//   3. a later normal-interval run times out    -> short retry scheduled again (not stuck)
//   4. non-timeout failures keep the normal interval
func TestIntelligenceRunAnimationProbeTimeoutSchedulesShortRetry(t *testing.T) {
	repo := newFakeIntelligenceRepo()
	repo.probeKeys[5] = "sk-intel-existing"
	repo.probeKeyExpiries[5] = time.Now().Add(24 * time.Hour)
	repo.targets = []IntelligenceProbeTarget{{
		ID: 1, GroupID: 5, GroupPlatform: PlatformOpenAI, Model: "gpt-6.3-astra",
		Enabled: true, AnimationEnabled: true, AnimationIntervalSeconds: 3600,
	}}
	svc := newTestIntelligenceService(repo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done() // 不发送任何 token：触发首 token 超时
	}))
	defer srv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(srv.URL)
	intelligenceAnimationFirstTokenTimeoutOverride = 120 * time.Millisecond
	intelligenceAnimationIdleTimeoutOverride = 5 * time.Second
	defer func() {
		intelligenceAnimationFirstTokenTimeoutOverride = 0
		intelligenceAnimationIdleTimeoutOverride = 0
	}()

	// 1) 普通 interval run timeout -> 短退避调度 + 标记置位。
	svc.RunAnimationProbe(context.Background(), repo.targets[0])
	require.Len(t, repo.runs[1], 1)
	require.Equal(t, intelligenceProbeTimeoutErrorKind, repo.runs[1][0].ErrorKind)
	require.Len(t, repo.markedAnimationNext, 1)
	require.Equal(t, svc.clock().Add(intelligenceProbeAnimationRetryDelay), repo.markedAnimationNext[0],
		"timeout must schedule a short retry instead of the full animation interval")
	require.True(t, repo.markedAnimationRetry[0], "short retry must be persisted on the target row")
	require.True(t, repo.targets[0].AnimationRetryPending)

	// 2) 欠着的短重试再次 timeout -> 正常 interval + 清除标记（只重试一次）。
	svc.RunAnimationProbe(context.Background(), repo.targets[0])
	require.Len(t, repo.runs[1], 2)
	require.Len(t, repo.markedAnimationNext, 2)
	require.Equal(t, svc.clock().Add(3600*time.Second), repo.markedAnimationNext[1],
		"a second timeout must fall back to the normal animation interval")
	require.False(t, repo.markedAnimationRetry[1])
	require.False(t, repo.targets[0].AnimationRetryPending)

	// 3) 之后又一次普通 interval timeout -> 仍应再获得一次短退避（问题 2 场景）。
	svc.RunAnimationProbe(context.Background(), repo.targets[0])
	require.Len(t, repo.markedAnimationNext, 3)
	require.Equal(t, svc.clock().Add(intelligenceProbeAnimationRetryDelay), repo.markedAnimationNext[2],
		"a fresh timeout after a completed cycle must earn another short retry")
	require.True(t, repo.markedAnimationRetry[2])

	// 4) 非 timeout 失败不触发短退避。
	repo.runs[1] = nil
	repo.markedAnimationNext = nil
	repo.markedAnimationRetry = nil
	repo.targets[0].AnimationRetryPending = false
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"error":{"message":"boom"}}`)
	}))
	defer httpSrv.Close()
	svc.probeClient = NewIntelligenceProbeHTTPClient(httpSrv.URL)
	svc.RunAnimationProbe(context.Background(), repo.targets[0])
	require.Len(t, repo.markedAnimationNext, 1)
	require.Equal(t, svc.clock().Add(3600*time.Second), repo.markedAnimationNext[0],
		"non-timeout failures keep the normal animation interval")
	require.False(t, repo.markedAnimationRetry[0])
}

// TestIntelligenceProbeSegmentedHeaderWaitTimeout covers issue 1: when the
// gateway accepts the connection but never sends response headers within the
// first-token window, RunProbeWithOptions must return kind=timeout around
// FirstTokenTimeout instead of hanging forever (no response-phase timers were
// running during the connect/header phase).
func TestIntelligenceProbeSegmentedHeaderWaitTimeout(t *testing.T) {
	headerSent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		close(headerSent)
	}))
	defer srv.Close()
	client := NewIntelligenceProbeHTTPClient(srv.URL)
	start := time.Now()
	result := client.RunProbeWithOptions(context.Background(), "key", "gpt-6.3-astra", "openai", "题目", IntelligenceProbeOptions{
		MaxTokens:         0,
		MaxResponseBytes:  intelligenceProbeMaxAnimationResponseBytes,
		FirstTokenTimeout: 150 * time.Millisecond,
		IdleTimeout:       5 * time.Second,
		MaxDuration:       10 * time.Second,
	})
	elapsed := time.Since(start)
	require.Equal(t, "timeout", result.ErrorKind, "header-wait phase must be covered by the first-token timeout")
	require.Equal(t, "探测请求超时", result.ErrorMessage)
	require.Less(t, elapsed, 2*time.Second, "must fail around FirstTokenTimeout, not hang")
}
