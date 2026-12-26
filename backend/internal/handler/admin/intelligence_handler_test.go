//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIntelligenceFrameOrigins(t *testing.T) {
	cfg := &config.Config{
		Server: config.ServerConfig{FrontendURL: "https://app.example.com/console"},
		CORS: config.CORSConfig{AllowedOrigins: []string{
			"https://app.example.com",
			"http://localhost:5173/",
			"*",
			"not-a-url",
		}},
	}
	require.Equal(t, []string{"https://app.example.com", "http://localhost:5173"}, intelligenceFrameOrigins(cfg))
	require.Nil(t, intelligenceFrameOrigins(nil))
	require.Empty(t, intelligenceFrameOrigins(&config.Config{}))
}

type intelligenceHandlerSettingRepo struct {
	values map[string]string
}

func (r *intelligenceHandlerSettingRepo) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}

func (r *intelligenceHandlerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *intelligenceHandlerSettingRepo) Set(_ context.Context, key, value string) error {
	r.values[key] = value
	return nil
}

func (r *intelligenceHandlerSettingRepo) GetMultiple(context.Context, []string) (map[string]string, error) {
	return r.values, nil
}

func (r *intelligenceHandlerSettingRepo) SetMultiple(_ context.Context, values map[string]string) error {
	for key, value := range values {
		r.values[key] = value
	}
	return nil
}

func (r *intelligenceHandlerSettingRepo) GetAll(context.Context) (map[string]string, error) {
	return r.values, nil
}

func (r *intelligenceHandlerSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestIntelligenceSettingsEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &intelligenceHandlerSettingRepo{values: map[string]string{
		service.SettingKeyFrontendURL: "https://site.example/",
	}}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	svc := service.NewIntelligenceService(nil, nil, nil, nil, settingSvc, "http://127.0.0.1:1")
	svc.SetAllowedAuditOrigins([]string{"https://site.example"})
	handler := NewIntelligenceHandler(svc, nil)

	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		if method == http.MethodGet {
			handler.Settings(c)
		} else {
			handler.UpdateSettings(c)
		}
		return w
	}

	getResp := call(http.MethodGet, "/api/v1/admin/intelligence/settings", "")
	require.Equal(t, http.StatusOK, getResp.Code)
	var getPayload struct {
		Code int `json:"code"`
		Data struct {
			AuditBaseURL          string `json:"audit_base_url"`
			EffectiveAuditBaseURL string `json:"effective_audit_base_url"`
			SiteURL               string `json:"site_url"`
			ChanshuiBaseURL       string `json:"chanshui_base_url"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(getResp.Body.Bytes(), &getPayload))
	require.Zero(t, getPayload.Code)
	require.Empty(t, getPayload.Data.AuditBaseURL)
	require.Equal(t, "https://site.example", getPayload.Data.EffectiveAuditBaseURL)
	require.Equal(t, "https://site.example", getPayload.Data.SiteURL)
	require.Equal(t, service.IntelligenceDefaultChanshuiBaseURL, getPayload.Data.ChanshuiBaseURL)

	putResp := call(http.MethodPut, "/api/v1/admin/intelligence/settings", `{"audit_base_url":"https://site.example/audit"}`)
	require.Equal(t, http.StatusOK, putResp.Code)
	require.Equal(t, "https://site.example/audit", repo.values[service.SettingKeyIntelligenceAuditBaseURL])

	badResp := call(http.MethodPut, "/api/v1/admin/intelligence/settings", `{"audit_base_url":"http://evil.example"}`)
	require.Equal(t, http.StatusBadRequest, badResp.Code)
	require.Equal(t, "https://site.example/audit", repo.values[service.SettingKeyIntelligenceAuditBaseURL])

	clearResp := call(http.MethodPut, "/api/v1/admin/intelligence/settings", `{"audit_base_url":""}`)
	require.Equal(t, http.StatusOK, clearResp.Code)
	require.Empty(t, repo.values[service.SettingKeyIntelligenceAuditBaseURL])
}
