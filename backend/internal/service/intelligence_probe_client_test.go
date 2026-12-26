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
